package readerd

import (
	"encoding/json"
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

func TestCredentialProbation_AnsweringAnRPCConfirmsTheNewLogin(t *testing.T) {
	r := newProbationRig(t, newLogin, savedRotation())

	r.d.startCredentialProbation()
	assert.True(t, r.d.onProbation(), "the self-test runs until the new login is confirmed")
	assert.Equal(t, []time.Duration{DefaultCredentialSwitchTimeout}, r.waits)

	r.d.answered()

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
	assert.NotEmpty(t, r.status(t).Error)
	assert.Equal(t, 1, r.restarts, "restart onto the old login")

	r.d.answered()
	assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State, "a late answer does not undo the rollback")
}

// The daemon died after keeping the old login aside but before the new one
// was saved: it came back on the old login, so there is nothing to confirm.
func TestCredentialProbation_NewLoginNeverSaved(t *testing.T) {
	r := newProbationRig(t, oldLogin, savedRotation())

	r.d.startCredentialProbation()

	assert.Nil(t, r.pending(t))
	assert.False(t, r.d.onProbation())
	require.NotNil(t, r.status(t))
	assert.Equal(t, readerrpc.CredentialStateRolledBack, r.status(t).State)
	assert.Empty(t, r.writer.written())
	assert.Zero(t, r.restarts)
	assert.Empty(t, r.waits, "no rollback timer")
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
