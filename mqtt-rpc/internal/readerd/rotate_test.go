package readerd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

const (
	oldPass = "old-pass-1d9f"
	newPass = "new-pass-7c2e"
)

type fakeWriter struct {
	mu         sync.Mutex
	logins     []credential.Login
	err        error
	current    credential.Login
	currentErr error // fails CurrentCredential only
	writeErr   error // fails WriteCredential only, not a restore
}

func (f *fakeWriter) CurrentCredential() (credential.Login, error) {
	return f.current, f.currentErr
}

func (f *fakeWriter) RestoreCredential(l credential.Login) error {
	return f.save(l)
}

func (f *fakeWriter) WriteCredential(l credential.Login) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	return f.save(l)
}

func (f *fakeWriter) save(l credential.Login) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.logins = append(f.logins, l)
	return nil
}

func (f *fakeWriter) written() []credential.Login {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]credential.Login(nil), f.logins...)
}

type fakeTester struct {
	mu     sync.Mutex
	tested []credential.Login
	err    error
	block  chan struct{} // when set, TestCredential waits on it
	during func()        // when set, runs while the test connection is up
}

func (f *fakeTester) TestCredential(_ context.Context, l credential.Login) error {
	if f.block != nil {
		<-f.block
	}
	if f.during != nil {
		f.during()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tested = append(f.tested, l)
	return f.err
}

type rotationRig struct {
	d        *Daemon
	key      credential.Key
	writer   *fakeWriter
	tester   *fakeTester
	store    credential.Store
	restarts int
	delays   []time.Duration
	logs     *bytes.Buffer
	mu       sync.Mutex
}

// newRotationRig builds a daemon running on cs463-212 / oldPass, with every
// delayed action run at once and recorded.
func newRotationRig(t *testing.T) *rotationRig {
	t.Helper()
	r := &rotationRig{writer: &fakeWriter{current: credential.Login{Username: "cs463-212", Password: oldPass}}, tester: &fakeTester{}, store: credential.Store{Dir: t.TempDir()}, logs: &bytes.Buffer{}}
	key, err := credential.LoadOrCreate(r.store.Dir + "/key")
	require.NoError(t, err)
	r.key = key
	log := zerolog.New(r.logs)
	r.d = New(Config{Broker: BrokerConfig{
		URL:       "mqtt://cs463-212:" + oldPass + "@broker:1883",
		BaseTopic: "trakrf.id/cs463-212",
	}}, &fakeAdapter{}, &log)
	r.d.SetCredentialKey(&r.key)
	r.d.SetCredentialRotation(r.writer, r.tester, r.store, func() {
		r.mu.Lock()
		r.restarts++
		r.mu.Unlock()
	})
	r.d.after = func(wait time.Duration, f func()) {
		r.mu.Lock()
		r.delays = append(r.delays, wait)
		r.mu.Unlock()
		f()
	}
	return r
}

func (r *rotationRig) restarted() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.restarts
}

func (r *rotationRig) request(t *testing.T, username, password string) readerrpc.Request {
	t.Helper()
	sealed, err := credential.Seal(r.key.PublicKey(), []byte(password))
	require.NoError(t, err)
	return rotateRequest(t, readerrpc.RotateCredentialParams{Username: username, SealedPassword: sealed, RequestID: "r1"})
}

func rotateRequest(t *testing.T, params any) readerrpc.Request {
	t.Helper()
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	return readerrpc.Request{ID: 3, Src: "trakrf-cloud/x/reply/3", Method: readerrpc.MethodDaemonRotateCredential, Params: raw}
}

func (r *rotationRig) rotate(t *testing.T, req readerrpc.Request) readerrpc.Response {
	t.Helper()
	return r.d.rotateCredential(context.Background(), req)
}

func TestRotate_SuccessTestsSavesAndRestartsOntoTheNewLogin(t *testing.T) {
	r := newRotationRig(t)

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.Nil(t, resp.Error)
	var res readerrpc.RotateCredentialResult
	require.NoError(t, json.Unmarshal(resp.Result, &res))
	assert.True(t, res.Rotated)
	assert.Equal(t, "cs463-212-b", res.Username)

	assert.Equal(t, []credential.Login{{Username: "cs463-212-b", Password: newPass}}, r.tester.tested, "the sealed password is opened and tested")
	assert.Equal(t, []credential.Login{{Username: "cs463-212-b", Password: newPass}}, r.writer.written())

	p, err := r.store.Pending()
	require.NoError(t, err)
	require.NotNil(t, p, "the old login is kept until the new one is confirmed")
	assert.Equal(t, credential.Login{Username: "cs463-212", Password: oldPass}, p.From)
	assert.Equal(t, "cs463-212-b", p.To)

	assert.Equal(t, 1, r.restarted())
	assert.Equal(t, []time.Duration{DefaultPowerDelay}, r.delays, "the restart waits for the reply to go out")
}

// The write may have landed and could not be undone. Forgetting the old login
// here would leave a reader on the new one with nothing to go back to.
func TestRotate_ALoginInDoubtIsPutBackBeforeTheRestart(t *testing.T) {
	r := newRotationRig(t)
	r.writer.writeErr = fmt.Errorf("%w: timed out", ErrLoginInDoubt)

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	p, err := r.store.Pending()
	require.NoError(t, err)
	assert.Nil(t, p, "the old login is back")
	assert.Equal(t, []credential.Login{r.d.currentLogin()}, r.writer.written())
	assert.Equal(t, 1, r.restarted(), "restarts once the old login is in place")
	assert.True(t, r.d.goingDown() != "", "no update starts before the restart")
	// Nothing was waited for here, so neither text may name a time limit.
	var doc readerrpc.StatusDoc
	require.NoError(t, json.Unmarshal(r.d.statusDoc(true), &doc))
	require.NotNil(t, doc.Credential)
	assert.Equal(t, "the new login could not be saved cleanly", doc.Credential.Error)
	assert.NotContains(t, r.logs.String(), "not proven in time")
}

// notDurableStore saves the pending rotation, then reports that the directory
// sync failed, as a flaky flash can.
type notDurableStore struct{ credential.Store }

func (s notDurableStore) SetPending(p credential.Pending) error {
	if err := s.Store.SetPending(p); err != nil {
		return err
	}
	return fmt.Errorf("credential: sync previous dir: %w: input/output error", credential.ErrNotDurable)
}

// The old login is saved aside even when its directory sync fails, so the
// rotation goes on, with a warning, rather than leave it behind refused.
func TestRotate_GoesOnWhenOnlyTheDirectorySyncFails(t *testing.T) {
	r := newRotationRig(t)
	r.d.rot.store = notDurableStore{r.store}

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.Nil(t, resp.Error)
	assert.Equal(t, []credential.Login{{Username: "cs463-212-b", Password: newPass}}, r.writer.written())
	assert.Equal(t, 1, r.restarted())
	assert.Contains(t, r.logs.String(), "not yet durable")
}

func TestRotate_RefusedWhenTheTestFails(t *testing.T) {
	r := newRotationRig(t)
	r.tester.err = errors.New("not authorized")

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	assert.Contains(t, resp.Error.Message, "not authorized")
	assertNothingChanged(t, r)
}

func TestRotate_RefusedWhenTheSealDoesNotOpen(t *testing.T) {
	r := newRotationRig(t)
	other, err := credential.LoadOrCreate(t.TempDir() + "/other")
	require.NoError(t, err)
	sealed, err := credential.Seal(other.PublicKey(), []byte(newPass))
	require.NoError(t, err)

	resp := r.rotate(t, rotateRequest(t, readerrpc.RotateCredentialParams{Username: "cs463-212-b", SealedPassword: sealed}))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	assert.Empty(t, r.tester.tested, "nothing to test")
	assertNothingChanged(t, r)
}

func TestRotate_RefusedWhenSavingTheNewLoginFails(t *testing.T) {
	r := newRotationRig(t)
	r.writer.err = errors.New("disk full")

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	assertNothingChanged(t, r)
}

func TestRotate_RefusedWhileAnEarlierRotationIsUnconfirmed(t *testing.T) {
	r := newRotationRig(t)
	require.NoError(t, r.store.SetPending(credential.Pending{From: credential.Login{Username: "cs463-212", Password: "x"}, To: "cs463-212-a"}))

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	assert.Empty(t, r.tester.tested)
	assert.Empty(t, r.writer.written())
}

func TestRotate_RefusedWhileGoingDown(t *testing.T) {
	r := newRotationRig(t)
	_, ok := r.d.claimGoingDown(readerrpc.StatusReasonReboot)
	require.True(t, ok)

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	assertNothingChanged(t, r)
}

// A rotation restarts the daemon. During an update's probation that extra
// start counts towards the guard's crash-loop rollback.
func TestRotate_RefusedDuringAnUpdate(t *testing.T) {
	r := newRotationRig(t)
	r.d.SetUpdater(&fakeUpdater{probation: true})

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	assertNothingChanged(t, r)
}

func TestRotate_InvalidParams(t *testing.T) {
	r := newRotationRig(t)
	sealed, err := credential.Seal(r.key.PublicKey(), []byte(newPass))
	require.NoError(t, err)

	for name, params := range map[string]any{
		"no username":        readerrpc.RotateCredentialParams{SealedPassword: sealed},
		"no sealed password": readerrpc.RotateCredentialParams{Username: "cs463-212-b"},
		"not an object":      "x",
	} {
		t.Run(name, func(t *testing.T) {
			resp := r.rotate(t, rotateRequest(t, params))
			require.NotNil(t, resp.Error)
			assert.Equal(t, readerrpc.CodeInvalidParams, resp.Error.Code)
		})
	}
	assertNothingChanged(t, r)
}

func TestRotate_UnsupportedWithoutAWriter(t *testing.T) {
	d := newTestDaemon(&fakeAdapter{})
	key, err := credential.LoadOrCreate(t.TempDir() + "/key")
	require.NoError(t, err)
	d.SetCredentialKey(&key)

	resp := d.rotateCredential(context.Background(), rotateRequest(t, readerrpc.RotateCredentialParams{Username: "u", SealedPassword: "x"}))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeMethodNotFound, resp.Error.Code)
	caps, _ := capabilities(t, d)
	assert.NotContains(t, caps.Supports, readerrpc.MethodDaemonRotateCredential)
}

func TestRotate_AdvertisedWithAWriterAndAKey(t *testing.T) {
	r := newRotationRig(t)
	caps, _ := capabilities(t, r.d)
	assert.Contains(t, caps.Supports, readerrpc.MethodDaemonRotateCredential)
}

// The test connection can take seconds. It must not hold up the message
// handler, which also carries alarm output commands. The reply goes out on its
// own once the rotation finishes, and a second request meanwhile is refused.
func TestRotate_RunsOffTheMessageHandler(t *testing.T) {
	r := newRotationRig(t)
	r.tester.block = make(chan struct{})
	replies := make(chan []byte, 2)
	r.d.publish = func(topic string, b []byte) error {
		replies <- b
		return nil
	}
	first, _ := json.Marshal(r.request(t, "cs463-212-b", newPass))

	topic, reply := r.d.handleRPC(first)
	assert.Empty(t, topic, "no reply yet")
	assert.Nil(t, reply)

	second, _ := json.Marshal(r.request(t, "cs463-212-c", newPass))
	_, busy := r.d.handleRPC(second)
	require.NotNil(t, busy)
	assert.Equal(t, readerrpc.CodeCredentialRefused, decodeResponse(t, busy).Error.Code)

	close(r.tester.block)
	select {
	case b := <-replies:
		resp := decodeResponse(t, b)
		assert.Nil(t, resp.Error)
		assert.Equal(t, "trakrf-cloud/x/reply/3", resp.Dst)
	case <-time.After(5 * time.Second):
		t.Fatal("no reply once the rotation finished")
	}
}

// Anyone holding the shared login can read replies; the logs travel to
// support. Neither may carry a password or the sealed form of one.
func TestRotate_NoSecretInLogsOrReplies(t *testing.T) {
	r := newRotationRig(t)
	var replies [][]byte
	record := func(resp readerrpc.Response) {
		b, err := resp.Marshal()
		require.NoError(t, err)
		replies = append(replies, b)
	}
	ok := r.request(t, "cs463-212-b", newPass)
	record(r.rotate(t, ok))
	require.NoError(t, r.store.ClearPending())

	r.tester.err = errors.New("not authorized")
	refused := r.request(t, "cs463-212-c", newPass)
	record(r.rotate(t, refused))

	var sealedOK, sealedRefused readerrpc.RotateCredentialParams
	require.NoError(t, json.Unmarshal(ok.Params, &sealedOK))
	require.NoError(t, json.Unmarshal(refused.Params, &sealedRefused))
	for _, secret := range []string{newPass, oldPass, sealedOK.SealedPassword, sealedRefused.SealedPassword} {
		assert.NotContains(t, r.logs.String(), secret)
		for _, b := range replies {
			assert.NotContains(t, string(b), secret)
		}
	}
	assert.Contains(t, r.logs.String(), "cs463-212-b", "the username is logged")
}

func assertNothingChanged(t *testing.T, r *rotationRig) {
	t.Helper()
	assert.Empty(t, r.writer.written(), "the login was not replaced")
	p, err := r.store.Pending()
	require.NoError(t, err)
	assert.Nil(t, p, "no rotation left pending")
	assert.Zero(t, r.restarted(), "no restart")
}
