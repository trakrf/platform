package readerd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// probationRig is a daemon that has just restarted onto connectedAs, with a
// rotation from oldLogin to "cs463-212-b" saved before the restart. Delayed
// actions are held until fire.
type probationRig struct {
	d        *Daemon
	writer   *fakeWriter
	store    credential.Store
	restarts int
	timers   []func()
	waits    []time.Duration
	mu       sync.Mutex
}

var (
	oldLogin = credential.Login{Username: "cs463-212", Password: oldPass}
	newLogin = credential.Login{Username: "cs463-212-b", Password: newPass}
)

func newProbationRig(t *testing.T, connectedAs credential.Login, pending *credential.Pending) *probationRig {
	t.Helper()
	r := &probationRig{writer: &fakeWriter{}, store: credential.Store{Dir: t.TempDir()}}
	if pending != nil {
		require.NoError(t, r.store.SetPending(*pending))
	}
	key, err := credential.LoadOrCreate(filepath.Join(r.store.Dir, "key"))
	require.NoError(t, err)
	log := zerolog.Nop()
	r.d = New(Config{Broker: BrokerConfig{
		URL:       "mqtt://" + connectedAs.Username + ":" + connectedAs.Password + "@broker:1883",
		BaseTopic: "trakrf.id/cs463-212",
	}}, &fakeAdapter{}, &log)
	r.d.SetCredentialKey(&key)
	r.d.SetCredentialRotation(r.writer, &fakeTester{}, r.store, func() {
		r.mu.Lock()
		r.restarts++
		r.mu.Unlock()
	})
	r.d.after = func(wait time.Duration, f func()) {
		r.mu.Lock()
		r.waits = append(r.waits, wait)
		r.timers = append(r.timers, f)
		r.mu.Unlock()
	}
	return r
}

func savedRotation() *credential.Pending {
	return &credential.Pending{From: oldLogin, To: newLogin.Username, At: time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)}
}

// fire runs every held timer, and any timer those schedule, until none is left.
func (r *probationRig) fire() {
	for {
		r.mu.Lock()
		timers := r.timers
		r.timers = nil
		r.mu.Unlock()
		if len(timers) == 0 {
			return
		}
		for _, f := range timers {
			f()
		}
	}
}

func (r *probationRig) status(t *testing.T) *readerrpc.CredentialInfo {
	t.Helper()
	var doc readerrpc.StatusDoc
	require.NoError(t, json.Unmarshal(r.d.statusDoc(true), &doc))
	return doc.Credential
}

func (r *probationRig) pending(t *testing.T) *credential.Pending {
	t.Helper()
	p, err := r.store.Pending()
	require.NoError(t, err)
	return p
}

func TestCredentialProbation_AnRPCAnswerAndAReaderPublishConfirmTheNewLogin(t *testing.T) {
	r := newProbationRig(t, newLogin, savedRotation())

	r.d.startCredentialProbation()
	assert.True(t, r.d.onProbation(), "the self-test runs until the new login is confirmed")
	assert.Equal(t, []time.Duration{DefaultCredentialSwitchTimeout}, r.waits)

	r.d.answered()
	assert.True(t, r.d.onProbation(), "the daemon's own connection proves nothing about the reader's app")
	r.d.vendorPublished()

	assert.Nil(t, r.pending(t), "the old login is forgotten")
	require.NotNil(t, r.status(t))
	assert.Equal(t, readerrpc.CredentialStateConfirmed, r.status(t).State)
	assert.Equal(t, "cs463-212-b", r.status(t).Username)
	assert.False(t, r.d.onProbation())

	r.fire()
	assert.Empty(t, r.writer.written(), "a confirmed login is never rolled back")
	assert.Zero(t, r.restarts)
}

func TestCredentialProbation_NoAnswerInTimeRollsBack(t *testing.T) {
	r := newProbationRig(t, newLogin, savedRotation())
	r.d.startCredentialProbation()

	r.fire()

	assert.Equal(t, []credential.Login{oldLogin}, r.writer.written(), "the old login is put back")
	assert.Nil(t, r.pending(t))
	require.NotNil(t, r.status(t))
	assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State)
	assert.Equal(t, "no rpc answered on the new login within 1m0s", r.status(t).Error)
	assert.Equal(t, 1, r.restarts, "restart onto the old login")

	r.d.answered()
	assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State, "a late answer does not undo the rollback")
}

// The old login cannot be saved while the reader's app is down. The daemon
// must stay up and try again: a restart would start the health monitor's
// wedge timer from zero each time, and the app would never be recovered.
func TestCredentialProbation_ARollbackThatCannotBeSavedIsTriedAgainWithoutARestart(t *testing.T) {
	r := newProbationRig(t, newLogin, savedRotation())
	fireOnce := func() {
		r.mu.Lock()
		timers := r.timers
		r.timers, r.waits = nil, nil
		r.mu.Unlock()
		for _, f := range timers {
			f()
		}
	}
	r.writer.err = errors.New("the reader's api is down")
	r.d.startCredentialProbation()

	fireOnce() // the probation's timeout
	first, err := r.store.Last()
	require.NoError(t, err)
	require.NotNil(t, first)
	marked := *first
	marked.At = "saved once"
	require.NoError(t, r.store.SetLast(marked))
	fireOnce() // the second try
	again, err := r.store.Last()
	require.NoError(t, err)
	assert.Equal(t, &marked, again, "the state is saved at the first failed try only, not every minute")
	assert.Zero(t, r.restarts, "no restart while the old login is not back")
	assert.Equal(t, []time.Duration{DefaultCredentialSwitchTimeout}, r.waits, "the next try is on a timer")
	assert.NotNil(t, r.pending(t), "the old login stays kept aside")
	require.NotNil(t, r.status(t))
	assert.Equal(t, readerrpc.CredentialStatePending, r.status(t).State)
	assert.Contains(t, r.status(t).Error, "the old login could not be put back yet")

	r.writer.mu.Lock()
	r.writer.err = nil
	r.writer.mu.Unlock()
	fireOnce()
	assert.Equal(t, []credential.Login{oldLogin}, r.writer.written(), "the old login is put back")
	assert.Nil(t, r.pending(t))
	assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State)
	fireOnce()
	assert.Equal(t, 1, r.restarts, "one restart, onto the old login")
}

// The login can do all the daemon needs, but may not write reads: the broker
// drops every read without an error, so only the missing publish shows it.
func TestCredentialProbation_NoReaderPublishInTimeRollsBack(t *testing.T) {
	r := newProbationRig(t, newLogin, savedRotation())
	r.d.startCredentialProbation()
	r.d.answered()

	r.fire()

	assert.Equal(t, []credential.Login{oldLogin}, r.writer.written(), "the old login is put back")
	require.NotNil(t, r.status(t))
	assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State)
	assert.Contains(t, r.status(t).Error, "the reader published nothing on the new login")
	assert.Equal(t, 1, r.restarts)
}

// After a power cut the daemon is up about a minute before the reader's app.
// The timeout must not judge a login the app has had no chance to publish on.
func TestCredentialProbation_WaitsForTheReadersAppAfterABoot(t *testing.T) {
	r := newProbationRig(t, newLogin, savedRotation())
	now := time.Date(2026, 12, 17, 16, 15, 0, 0, time.UTC)
	r.d.now = func() time.Time { return now }
	fireOnce := func() {
		r.mu.Lock()
		timers := r.timers
		r.timers, r.waits = nil, nil
		r.mu.Unlock()
		for _, f := range timers {
			f()
		}
	}
	r.d.SetHealth(readerrpc.Health{API: readerrpc.APIUnreachable})
	r.d.startCredentialProbation()
	r.d.answered()

	now = now.Add(time.Minute)
	fireOnce()
	assert.Empty(t, r.writer.written(), "the app is still booting: no rollback")
	assert.Equal(t, []time.Duration{DefaultCredentialSwitchTimeout}, r.waits)

	now = now.Add(50 * time.Second)
	r.d.SetHealth(readerrpc.Health{API: readerrpc.APIHealthy})
	// The reader's clock is stepped from its factory date: uptime must not follow it.
	r.d.SetHealth(readerrpc.Health{API: readerrpc.APIHealthy, Since: "2019-04-12T00:00:00Z"})
	now = now.Add(10 * time.Second)
	fireOnce()
	assert.Empty(t, r.writer.written(), "up for 10 s only")
	assert.Equal(t, []time.Duration{50 * time.Second}, r.waits)

	now = now.Add(50 * time.Second)
	fireOnce()
	assert.Equal(t, []credential.Login{oldLogin}, r.writer.written(), "up a full window and still silent: the old login goes back")
}

// An API that never stays healthy must not keep a login that does not work.
func TestCredentialProbation_AFlappingReaderIsJudgedInTheEnd(t *testing.T) {
	r := newProbationRig(t, newLogin, savedRotation())
	r.d.SetHealth(readerrpc.Health{API: readerrpc.APIDegraded})
	r.d.startCredentialProbation()

	r.fire() // every re-armed timer, until none is left

	assert.Equal(t, []credential.Login{oldLogin}, r.writer.written())
	assert.Len(t, r.waits, 1+maxStartWaits+1, "the timeout, each time it was put off, then the restart")
}

// The second proof lands in the instant the timer fires: proven, not rolled back.
func TestCredentialProbation_AProofRacingTheTimeoutConfirms(t *testing.T) {
	r := newProbationRig(t, newLogin, savedRotation())
	r.d.startCredentialProbation()
	r.d.answered()
	r.d.statusMu.Lock()
	r.d.credPublished = true // vendorPublished, stopped before its confirm
	r.d.statusMu.Unlock()

	r.fire()

	assert.Empty(t, r.writer.written())
	assert.Equal(t, readerrpc.CredentialStateConfirmed, r.status(t).State)
}

// A publish alone is not enough either: the daemon must still hear requests.
func TestCredentialProbation_AReaderPublishAloneDoesNotConfirm(t *testing.T) {
	r := newProbationRig(t, newLogin, savedRotation())
	r.d.startCredentialProbation()

	r.d.vendorPublished()
	assert.True(t, r.d.onProbation())
	r.fire()

	assert.Contains(t, r.status(t).Error, "no rpc answered on the new login")
}

// The daemon died after keeping the old login aside but before it saw the new
// one saved: it came back on the old login, so there is nothing to confirm.
// The reader's app may still complete that save, so the old login is saved
// again before it is forgotten.
func TestCredentialProbation_NewLoginNeverSaved(t *testing.T) {
	r := newProbationRig(t, oldLogin, savedRotation())

	r.d.startCredentialProbation()

	assert.False(t, r.d.onProbation())
	assert.NotNil(t, r.pending(t), "the old login stays kept aside until it is saved again")
	assert.Empty(t, r.writer.written(), "the save is not on the start path")
	assert.Equal(t, []time.Duration{DefaultPowerDelay}, r.waits)
	assert.True(t, r.d.rotationRunning(), "another rotation and an update are refused meanwhile")

	r.fire()

	assert.Equal(t, []credential.Login{oldLogin}, r.writer.written(), "the old login is saved again")
	assert.Nil(t, r.pending(t))
	require.NotNil(t, r.status(t))
	assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State)
	assert.Equal(t, "the new login was not saved before the daemon stopped", r.status(t).Error)
	assert.Zero(t, r.restarts, "already on the old login")
	assert.False(t, r.d.rotationRunning(), "a rotation and an update can start again")
	assert.Empty(t, r.d.goingDown(), "a reboot can still be asked for")
}

// While the reader's app is down the old login cannot be saved again. It
// stays kept aside, so a save of the new login that lands later can still be
// undone, and the daemon tries again without a restart.
func TestCredentialProbation_NewLoginNeverSaved_TheOldLoginStaysKeptAsideUntilItIsSavedAgain(t *testing.T) {
	r := newProbationRig(t, oldLogin, savedRotation())
	fireOnce := func() {
		r.mu.Lock()
		timers := r.timers
		r.timers, r.waits = nil, nil
		r.mu.Unlock()
		for _, f := range timers {
			f()
		}
	}
	r.writer.err = errors.New("the reader's api is down")
	r.d.startCredentialProbation()

	fireOnce() // the first try
	assert.NotNil(t, r.pending(t), "the old login stays kept aside")
	assert.Equal(t, []time.Duration{DefaultCredentialSwitchTimeout}, r.waits, "the next try is on a timer")
	require.NotNil(t, r.status(t))
	assert.Equal(t, readerrpc.CredentialStatePending, r.status(t).State)
	assert.Contains(t, r.status(t).Error, "the old login is not confirmed yet")
	assert.True(t, r.d.rotationRunning(), "another rotation and an update stay refused")

	r.writer.mu.Lock()
	r.writer.err = nil
	r.writer.mu.Unlock()
	r.fire()

	assert.Equal(t, []credential.Login{oldLogin}, r.writer.written())
	assert.Nil(t, r.pending(t))
	assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State)
	assert.Zero(t, r.restarts, "already on the old login")
}

// newFailedRestoreRig is a daemon that started on the old login with an open
// rotation, and whose first save of the old login failed. The reader's app is
// back up, and the next try is held until fire.
func newFailedRestoreRig(t *testing.T) *probationRig {
	t.Helper()
	r := newProbationRig(t, oldLogin, savedRotation())
	r.writer.err = errors.New("the reader's api is down")
	r.d.startCredentialProbation()
	require.Len(t, r.timers, 1)
	first := r.timers[0]
	r.timers = nil
	first()
	require.Len(t, r.timers, 1, "the next try is on a timer")
	r.writer.err = nil
	return r
}

// An operator set another login while the daemon waited for its next try. That
// try must not put the old login back over it.
func TestCredentialProbation_NewLoginNeverSaved_ALoginSetByHandMeanwhileStays(t *testing.T) {
	for name, byHand := range map[string]credential.Login{
		"another username":                   {Username: "rdr-c", Password: "by-hand"},
		"the old username, another password": {Username: oldLogin.Username, Password: "by-hand"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFailedRestoreRig(t)
			r.writer.current = byHand

			r.fire()

			assert.Empty(t, r.writer.written(), "the login set by hand is not replaced")
			assert.Nil(t, r.pending(t), "the rotation is over")
			require.NotNil(t, r.status(t))
			assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State)
			assert.Equal(t, newLogin.Username, r.status(t).Username)
			assert.Equal(t, "the reader's login was changed outside the rotation", r.status(t).Error)
			assert.Zero(t, r.restarts)
		})
	}
}

// The first try is checked too: the login can change right after the start.
func TestCredentialProbation_NewLoginNeverSaved_ALoginSetByHandBeforeTheFirstTryStays(t *testing.T) {
	r := newProbationRig(t, oldLogin, savedRotation())
	r.d.startCredentialProbation()
	r.writer.current = credential.Login{Username: "rdr-c", Password: "by-hand"}

	r.fire()

	assert.Empty(t, r.writer.written(), "the login set by hand is not replaced")
	assert.Nil(t, r.pending(t), "the rotation is over")
	assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State)
	assert.Equal(t, "the reader's login was changed outside the rotation", r.status(t).Error)
}

// Accepted limit: the new password is not kept, so in a rotation that keeps the
// username a password set by hand looks like the new login, and is replaced.
func TestCredentialProbation_NewLoginNeverSaved_SameUsernameByHandIsReplaced(t *testing.T) {
	r := newProbationRig(t, oldLogin, &credential.Pending{From: oldLogin, To: oldLogin.Username})
	r.d.startCredentialProbation()
	r.writer.current = credential.Login{Username: oldLogin.Username, Password: "by-hand"}
	r.fire()
	assert.Equal(t, []credential.Login{oldLogin}, r.writer.written())
	assert.Nil(t, r.pending(t))
}

// Only a login that is surely someone else's stops the save.
func TestCredentialProbation_NewLoginNeverSaved_TheNextTrySavesTheOldLogin(t *testing.T) {
	for name, entry := range map[string]struct {
		login credential.Login
		err   error
	}{
		"the entry cannot be read":         {err: errors.New("read the CloudServer config: no such file")},
		"the entry has an empty username":  {login: credential.Login{Password: "left-over"}},
		"the entry shows the new username": {login: newLogin},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFailedRestoreRig(t)
			r.writer.current, r.writer.currentErr = entry.login, entry.err

			r.fire()

			assert.Equal(t, []credential.Login{oldLogin}, r.writer.written(), "the old login is saved again")
			assert.Nil(t, r.pending(t))
			require.NotNil(t, r.status(t))
			assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State)
			assert.Equal(t, "the new login was not saved before the daemon stopped", r.status(t).Error)
		})
	}
}

// Another rotation is refused from the start on, so the status must show why
// from the start on, and not the result of an earlier rotation.
func TestCredentialProbation_NewLoginNeverSaved_TheStatusIsPendingFromTheStart(t *testing.T) {
	r := newProbationRig(t, oldLogin, savedRotation())
	require.NoError(t, r.store.SetLast(readerrpc.CredentialInfo{Username: oldLogin.Username, State: readerrpc.CredentialStateConfirmed, At: "2026-12-01T14:00:00Z"}))
	published := 0
	r.d.publishRetained = func(string, []byte) error { published++; return nil }
	r.writer.err = errors.New("the reader's api is down")

	r.d.startCredentialProbation()

	want := &readerrpc.CredentialInfo{Username: newLogin.Username, State: readerrpc.CredentialStatePending, At: "2026-12-15T14:00:00Z",
		Error: "the new login was not saved before the daemon stopped; the old login is not confirmed yet, the reader keeps trying"}
	assert.Equal(t, want, r.status(t))
	last, err := r.store.Last()
	require.NoError(t, err)
	assert.Equal(t, want, last, "saved as the other states are")
	assert.Equal(t, 1, published)

	require.Len(t, r.timers, 1)
	r.timers[0]() // the first try fails
	assert.Equal(t, want, r.status(t))
	assert.Equal(t, 1, published, "a failed save says nothing new")
}

// A rotation that keeps the username and changes only the password must
// still be told apart from one that never landed.
func TestCredentialProbation_SameUsernameNewPassword(t *testing.T) {
	samePerson := credential.Login{Username: oldLogin.Username, Password: newPass}
	r := newProbationRig(t, samePerson, &credential.Pending{From: oldLogin, To: oldLogin.Username})

	r.d.startCredentialProbation()

	assert.True(t, r.d.onProbation(), "the new password is on probation")
	require.NotNil(t, r.pending(t))
}

func TestCredentialProbation_ReportsTheLastRotationAfterARestart(t *testing.T) {
	r := newProbationRig(t, newLogin, nil)
	require.NoError(t, r.store.SetLast(readerrpc.CredentialInfo{Username: "cs463-212-b", State: readerrpc.CredentialStateConfirmed, At: "2026-12-15T14:00:00Z"}))

	r.d.startCredentialProbation()

	require.NotNil(t, r.status(t))
	assert.Equal(t, readerrpc.CredentialStateConfirmed, r.status(t).State)
	assert.False(t, r.d.onProbation())
}

// A damaged file may hold the only copy of the old login. Leave it for a
// person to look at; never roll back to, or forget, what cannot be read.
func TestCredentialProbation_DamagedStateIsLeftAlone(t *testing.T) {
	r := newProbationRig(t, newLogin, nil)
	require.NoError(t, os.WriteFile(filepath.Join(r.store.Dir, "previous"), []byte("{not json"), 0o600))

	r.d.startCredentialProbation()
	r.fire()

	b, err := os.ReadFile(filepath.Join(r.store.Dir, "previous"))
	require.NoError(t, err)
	assert.Equal(t, "{not json", string(b))
	assert.Empty(t, r.writer.written())
	assert.Zero(t, r.restarts)
}
