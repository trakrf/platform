package credential

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

func TestStore_NoPendingRotation(t *testing.T) {
	p, err := Store{Dir: t.TempDir()}.Pending()
	require.NoError(t, err)
	assert.Nil(t, p)
}

func TestStore_PendingSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)
	want := Pending{From: Login{Username: "cs463-212", Password: "old-pass"}, To: "cs463-212-b", At: at}
	require.NoError(t, Store{Dir: dir}.SetPending(want))

	got, err := Store{Dir: dir}.Pending()
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "cs463-212", got.From.Username)
	assert.Equal(t, "old-pass", got.From.Password)
	assert.Equal(t, "cs463-212-b", got.To)
	assert.True(t, at.Equal(got.At))
}

// The old password sits on disk until the new login is confirmed, so the file
// must be as private as the reader's own CloudServer entry.
func TestStore_PendingFileIsPrivate(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, Store{Dir: dir}.SetPending(Pending{From: Login{Username: "a", Password: "p"}, To: "b"}))

	info, err := os.Stat(filepath.Join(dir, "previous"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestStore_ClearPending(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	require.NoError(t, s.ClearPending(), "clearing when there is nothing to clear is not an error")
	require.NoError(t, s.SetPending(Pending{From: Login{Username: "a", Password: "p"}, To: "b"}))

	require.NoError(t, s.ClearPending())

	p, err := s.Pending()
	require.NoError(t, err)
	assert.Nil(t, p)
}

// A damaged file still holds the only copy of the old login. It must be
// reported, not read as "no rotation" and later overwritten.
func TestStore_DamagedPendingIsAnError(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "previous"), []byte("{not json"), 0o600))

	_, err := Store{Dir: dir}.Pending()
	assert.Error(t, err)
}

func TestStore_LastRotation(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	none, err := s.Last()
	require.NoError(t, err)
	assert.Nil(t, none)

	require.NoError(t, s.SetLast(readerrpc.CredentialInfo{Username: "b", State: readerrpc.CredentialStateRolledBack, At: "2026-12-15T14:00:00Z", Error: "no connection"}))

	got, err := Store{Dir: s.Dir}.Last()
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, readerrpc.CredentialInfo{Username: "b", State: "rolled_back", At: "2026-12-15T14:00:00Z", Error: "no connection"}, *got)
}

func TestStore_SetPendingKeepsTheFileWhenTheDirectorySyncFails(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	real := syncDir
	syncDir = func(string) error { return errors.New("input/output error") }
	t.Cleanup(func() { syncDir = real })

	p := Pending{From: Login{Username: "old", Password: "old-pass"}, To: "new", At: time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)}
	err := s.SetPending(p)
	require.ErrorIs(t, err, ErrNotDurable)
	assert.Contains(t, err.Error(), "previous")

	got, err := s.Pending()
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, p.From, got.From)
}
