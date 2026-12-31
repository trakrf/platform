package readerd

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// Daemon.RotateCredential: move the reader onto a new broker login without
// ever leaving it on one that does not work. The new login is proven on a
// separate connection, saved with the old one kept aside, and the daemon
// restarts onto it. The restarted daemon confirms it by answering an rpc, or
// puts the old login back (credprobation.go). See CREDENTIALS.md.

// rotationClaim owns the going-down claim from the moment a rotation commits
// until its restart, so no reboot, shutdown or update starts in between.
const rotationClaim = "credential-rotation"

// rotateTestTimeout bounds the test connection: connect, subscribe, and a
// message there and back.
const rotateTestTimeout = 15 * time.Second

// CredentialWriter saves the reader's broker login where both the reader's own
// app and the daemon read it. It must replace the login atomically: after an
// error, the old one is still in place. The one exception is an error wrapping
// ErrLoginInDoubt. Its errors must never contain the password; they are
// logged, never replied.
type CredentialWriter interface {
	// CurrentCredential is the saved login, which the daemon may not be on yet.
	CurrentCredential() (credential.Login, error)
	WriteCredential(credential.Login) error
	// RestoreCredential puts the kept-aside login back after the new one failed.
	// It never leaves the failed login behind on purpose; an error means try again.
	RestoreCredential(credential.Login) error
}

// ErrLoginInDoubt marks a failed write that may have left the new login in
// place: it was sent, could not be counted, and could not be undone.
var ErrLoginInDoubt = errors.New("the new login may be in place")

// CredentialTester proves a login on a connection of its own, without touching
// the daemon's live session. Its errors must never contain the password.
type CredentialTester interface {
	TestCredential(ctx context.Context, l credential.Login) error
}

// credentialStore is credential.Store; an interface so tests can fail it.
type credentialStore interface {
	Pending() (*credential.Pending, error)
	SetPending(credential.Pending) error
	ClearPending() error
	Last() (*readerrpc.CredentialInfo, error)
	SetLast(readerrpc.CredentialInfo) error
}

type rotation struct {
	writer  CredentialWriter
	tester  CredentialTester
	store   credentialStore
	restart func()
	busy    atomic.Bool
}

// SetCredentialRotation enables Daemon.RotateCredential. restart must make the
// daemon exit so systemd starts it again on the saved login. Call before Start.
func (d *Daemon) SetCredentialRotation(w CredentialWriter, t CredentialTester, s credential.Store, restart func()) {
	d.rot = &rotation{writer: w, tester: t, store: s, restart: restart}
}

func (d *Daemon) canRotate() bool { return d.rot != nil && d.credKey != nil }

// rotateAsync runs a rotation off the message handler and publishes its reply
// when it finishes. A second request while one runs is refused at once.
func (d *Daemon) rotateAsync(req readerrpc.Request) (replyTopic string, reply []byte) {
	if !d.canRotate() {
		return req.Src, d.marshal(req, readerrpc.NewError(req, readerrpc.CodeMethodNotFound, "unsupported method: "+req.Method))
	}
	if !d.rot.busy.CompareAndSwap(false, true) {
		return req.Src, d.marshal(req, refuseRotation(req, "a credential rotation is already running"))
	}
	go func() {
		defer d.rot.busy.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), rotateTestTimeout+5*time.Second)
		defer cancel()
		out := d.marshal(req, d.rotateCredential(ctx, req))
		if req.Src == "" || d.publish == nil {
			return
		}
		if err := d.publish(req.Src, out); err != nil {
			d.log.Error().Err(err).Str("reply_topic", req.Src).Msg("publish rotate-credential reply failed")
		}
	}()
	return "", nil
}

// rotateCredential is the rotation itself: open, test, save, schedule the
// restart. Every refusal leaves the reader on its old login.
func (d *Daemon) rotateCredential(ctx context.Context, req readerrpc.Request) readerrpc.Response {
	if !d.canRotate() {
		return readerrpc.NewError(req, readerrpc.CodeMethodNotFound, "unsupported method: "+req.Method)
	}
	var p readerrpc.RotateCredentialParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return readerrpc.NewError(req, readerrpc.CodeInvalidParams, "invalid Daemon.RotateCredential params: "+err.Error())
	}
	if p.Username == "" || p.SealedPassword == "" {
		return readerrpc.NewError(req, readerrpc.CodeInvalidParams, "username and sealed_password are required")
	}
	log := d.log.With().Str("username", p.Username).Str("request_id", p.RequestID).Logger()

	password, err := d.credKey.Open(p.SealedPassword)
	if err != nil || len(password) == 0 {
		log.Warn().Msg("credential rotation refused: the sealed password does not open with this reader's key")
		return refuseRotation(req, "the sealed password does not open with this reader's key; fetch daemon.credential_pubkey again")
	}
	next := credential.Login{Username: p.Username, Password: string(password)}
	if next == d.currentLogin() {
		// A retry after a lost reply, or a replay: the work is already done.
		log.Info().Msg("credential rotation: already on this login; nothing to do")
		return d.result(req, readerrpc.RotateCredentialResult{Rotated: false, Username: next.Username, At: d.now().UTC().Format(time.RFC3339)})
	}
	if reason := d.rotationBlocked(); reason != "" {
		log.Warn().Str("reason", reason).Msg("credential rotation refused")
		return refuseRotation(req, reason)
	}

	testCtx, cancel := context.WithTimeout(ctx, rotateTestTimeout)
	err = d.rot.tester.TestCredential(testCtx, next)
	cancel()
	if err != nil {
		log.Warn().Err(err).Msg("credential rotation refused: the new login failed its test")
		return refuseRotation(req, "test connection failed: "+err.Error())
	}

	// The test took a while: anything that started meanwhile wins. From here
	// to the restart the rotation holds the reader.
	if reason := d.commitRotation(); reason != "" {
		log.Warn().Str("reason", reason).Msg("credential rotation refused")
		return refuseRotation(req, reason)
	}

	from, err := d.rot.writer.CurrentCredential()
	if err != nil {
		d.AbortGoingDown(rotationClaim)
		log.Error().Err(err).Msg("credential rotation refused: could not read the saved login")
		return refuseRotation(req, "could not read the reader's saved login; see the reader's log")
	}
	at := d.now().UTC()
	pending := credential.Pending{From: from, To: next.Username, At: at}
	err = d.rot.store.SetPending(pending)
	if errors.Is(err, credential.ErrNotDurable) {
		// Saved; only a power cut in the next moments could lose it.
		log.Warn().Err(err).Msg("old login kept aside, but its directory sync failed")
		err = nil
	}
	if err != nil {
		d.AbortGoingDown(rotationClaim)
		log.Error().Err(err).Msg("credential rotation refused: could not keep the old login aside")
		return refuseRotation(req, "could not keep the old login aside: "+err.Error())
	}
	err = d.rot.writer.WriteCredential(next)
	if errors.Is(err, ErrLoginInDoubt) {
		// Stay connected on the old login: a restart needs a readable entry.
		// rollBack retries and restarts only once the old login is confirmed.
		// The kept-aside login refuses other rotations and updates meanwhile.
		d.AbortGoingDown(rotationClaim)
		log.Error().Err(err).Msg("credential rotation failed with the reader's login in doubt; putting the old one back")
		d.after(d.powerDelay, func() { d.rollBack(&pending, "the new login could not be saved cleanly", false) })
		return refuseRotation(req, "the new login could not be saved cleanly; the reader is putting the old one back, see its status")
	}
	if err != nil {
		if cerr := d.rot.store.ClearPending(); cerr != nil {
			log.Error().Err(cerr).Msg("clear pending rotation failed")
		}
		d.AbortGoingDown(rotationClaim)
		log.Error().Err(err).Msg("credential rotation refused: could not save the new login")
		return refuseRotation(req, "could not save the new login; see the reader's log")
	}

	stamp := at.Format(time.RFC3339)
	d.setCredentialInfo(readerrpc.CredentialInfo{Username: next.Username, State: readerrpc.CredentialStatePending, At: stamp})
	log.Warn().Dur("restart_in", d.powerDelay).Msg("new broker login tested and saved; restarting onto it")
	d.after(d.powerDelay, d.rot.restart)
	return d.result(req, readerrpc.RotateCredentialResult{Rotated: true, Username: next.Username, At: stamp})
}

// rotationBlocked names why a rotation cannot start now; "" when it can.
func (d *Daemon) rotationBlocked() string {
	if down := d.goingDown(); down != "" {
		return "the reader is going down: " + down
	}
	if d.updater != nil && (d.updater.OnProbation() || d.updateUnderWay() != "") {
		return "a daemon update has not settled yet"
	}
	p, err := d.rot.store.Pending()
	if err != nil {
		return "the last rotation's state cannot be read: " + err.Error()
	}
	if p != nil {
		return "the last rotation, to " + p.To + ", is not confirmed yet"
	}
	return ""
}

// commitRotation takes the going-down claim for the rotation, unless a reboot,
// shutdown or update got there first; it names why not, or returns "". It
// runs under changeMu, as Daemon.Update's own check does, so the two cannot
// both go ahead.
func (d *Daemon) commitRotation() string {
	d.changeMu.Lock()
	defer d.changeMu.Unlock()
	if held, ok := d.claimGoingDown(rotationClaim); !ok {
		return "the reader is going down: " + held
	}
	if d.updater != nil && (d.updater.OnProbation() || d.updateUnderWay() != "") {
		d.AbortGoingDown(rotationClaim)
		return "a daemon update has not settled yet"
	}
	return ""
}

// rotationRunning reports a rotation testing a login, waiting for its restart,
// on probation or rolling back.
func (d *Daemon) rotationRunning() bool {
	if d.rot == nil {
		return false
	}
	p, _ := d.rot.store.Pending() // unreadable: no rollback runs, so no restart to fear
	return p != nil || d.rot.busy.Load()
}

// currentLogin is the login the daemon connected with.
func (d *Daemon) currentLogin() credential.Login {
	u, err := url.Parse(d.cfg.Broker.URL)
	if err != nil || u.User == nil {
		return credential.Login{}
	}
	pass, _ := u.User.Password()
	return credential.Login{Username: u.User.Username(), Password: pass}
}

func refuseRotation(req readerrpc.Request, reason string) readerrpc.Response {
	return readerrpc.NewError(req, readerrpc.CodeCredentialRefused, "credential rotation refused: "+reason)
}

func (d *Daemon) marshal(req readerrpc.Request, resp readerrpc.Response) []byte {
	out, err := resp.Marshal()
	if err != nil {
		out, _ = readerrpc.NewError(req, readerrpc.CodeInternal, "internal marshal error").Marshal()
	}
	return out
}

// withRotateMethod advertises Daemon.RotateCredential when it can run.
func (d *Daemon) withRotateMethod(caps readerrpc.Capabilities) readerrpc.Capabilities {
	if d.canRotate() {
		caps.Supports = append(append([]string(nil), caps.Supports...), readerrpc.MethodDaemonRotateCredential)
	}
	return caps
}

// setCredentialInfo records a rotation's state for the status document and
// republishes it.
func (d *Daemon) setCredentialInfo(info readerrpc.CredentialInfo) {
	if err := d.rot.store.SetLast(info); err != nil {
		d.log.Error().Err(err).Msg("save credential rotation state failed")
	}
	d.statusMu.Lock()
	d.credInfo = &info
	goingDown := d.reason != ""
	d.statusMu.Unlock()
	if goingDown {
		return
	}
	d.publishStatus(d.onlinePayload())
}
