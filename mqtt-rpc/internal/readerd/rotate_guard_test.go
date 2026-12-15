package readerd

import (
	"encoding/json"
	"time"

	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// A reboot that starts while the new login is being tested wins: the rotation
// saves nothing and does not restart.
func TestRotate_RefusedWhenARebootStartsDuringTheTest(t *testing.T) {
	r := newRotationRig(t)
	r.tester.during = func() {
		_, ok := r.d.claimGoingDown(readerrpc.StatusReasonReboot)
		require.True(t, ok)
	}

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	assert.Contains(t, resp.Error.Message, "going down")
	assertNothingChanged(t, r)
	assert.Equal(t, readerrpc.StatusReasonReboot, r.d.goingDown(), "the reboot keeps its claim")
}

// An update that starts while the new login is being tested wins too.
func TestRotate_RefusedWhenAnUpdateStartsDuringTheTest(t *testing.T) {
	r := newRotationRig(t)
	up := &fakeUpdater{}
	r.d.SetUpdater(up)
	r.tester.during = func() {
		up.info.Update = &readerrpc.UpdateInfo{State: readerrpc.UpdateStateDownloading, Target: "v2"}
	}

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	assertNothingChanged(t, r)
	assert.Empty(t, r.d.goingDown(), "a refused rotation gives its claim back")
}

// From the moment the new login is saved until the restart, nothing else may
// take the reader down or replace the daemon.
func TestRotate_HoldsTheReaderUntilItRestarts(t *testing.T) {
	r := newRotationRig(t)
	r.d.SetUpdater(&fakeUpdater{})
	r.d.after = func(_ time.Duration, _ func()) {} // the restart has not happened yet

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))
	require.Nil(t, resp.Error)

	_, ok := r.d.claimGoingDown(readerrpc.StatusReasonReboot)
	assert.False(t, ok, "a reboot is refused while the restart is scheduled")
	_, out := r.d.handleRPC(updateRequest(t, readerrpc.DaemonUpdateParams{Version: "v2", URL: "https://x/y", SHA256: "00", Signature: "00"}))
	upd := decodeResponse(t, out)
	require.NotNil(t, upd.Error)
	assert.Equal(t, readerrpc.CodeUpdateRefused, upd.Error.Code)
}

func TestUpdate_RefusedWhileARotationRuns(t *testing.T) {
	r := newRotationRig(t)
	up := &fakeUpdater{}
	r.d.SetUpdater(up)
	r.d.rot.busy.Store(true)

	_, out := r.d.handleRPC(updateRequest(t, readerrpc.DaemonUpdateParams{Version: "v2", URL: "https://x/y", SHA256: "00", Signature: "00"}))

	resp := decodeResponse(t, out)
	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeUpdateRefused, resp.Error.Code)
	assert.Contains(t, resp.Error.Message, "credential rotation")
	assert.Empty(t, up.started)
}

// A retry after a lost reply, or a replay, asks for the login the reader is
// already on: answer at once, and change nothing.
func TestRotate_AlreadyOnTheLoginChangesNothing(t *testing.T) {
	r := newRotationRig(t)

	resp := r.rotate(t, r.request(t, "cs463-212", oldPass))

	require.Nil(t, resp.Error)
	var res readerrpc.RotateCredentialResult
	require.NoError(t, json.Unmarshal(resp.Result, &res))
	assert.False(t, res.Rotated)
	assert.Equal(t, "cs463-212", res.Username)
	assert.Empty(t, r.tester.tested, "no test connection")
	assertNothingChanged(t, r)
}

// The reader's own app reports its errors with part of what it was sent, so a
// writer error could carry the password: it stays out of the reply.
func TestRotate_WriterErrorIsNotReplied(t *testing.T) {
	r := newRotationRig(t)
	r.writer.err = errors.New("servlet said: password=" + newPass)

	resp := r.rotate(t, r.request(t, "cs463-212-b", newPass))

	require.NotNil(t, resp.Error)
	assert.NotContains(t, resp.Error.Message, newPass)
	assert.Contains(t, resp.Error.Message, "could not save the new login")
	assertNothingChanged(t, r)
	assert.Empty(t, r.d.goingDown())
}
