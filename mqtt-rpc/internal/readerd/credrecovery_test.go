package readerd

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
)

var goodLogin = credential.Login{Username: "good", Password: "good-secret"}

func TestReadsTopicIsTheEntrysOwn(t *testing.T) {
	for _, topic := range []string{"acme/dock-door-3", "acme/dock-door-3/reads"} {
		bc, err := parseCloudServer([]byte(fmt.Sprintf(`[{"serverId":"s","type":"MQTT","topic":%q}]`, topic)), "s", "")
		require.NoError(t, err)
		assert.Equal(t, topic, bc.ReadsTopic)
		assert.Equal(t, "acme/dock-door-3", bc.BaseTopic)
	}
}

func TestRestore(t *testing.T) {
	save := func(cert string, reply error) func(string, string, string) error {
		return func(path, u, p string) error {
			_ = os.WriteFile(path, []byte(cloudServerJSON(u, p, cert)), 0o600)
			return reply
		}
	}
	lost := credential.ErrUnanswered
	for name, tc := range map[string]struct {
		file string
		app  func(string, string, string) error
		ok   bool
	}{
		"another field changes too":               {cloudServerJSON("bad", "x", "ca.pem"), save("", nil), true},
		"lost reply, file changes":                {cloudServerJSON("bad", "x", "ca.pem"), save("ca.pem", lost), true},
		"truncated file is rewritten":             {"[{", save("ca.pem", nil), true},
		"file already good but app never answers": {cloudServerJSON("good", "good-secret", "ca.pem"), func(string, string, string) error { return lost }, false},
		"refused": {cloudServerJSON("bad", "x", "ca.pem"), func(string, string, string) error { return errors.New("no") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newWriterRig(t)
			require.NoError(t, os.WriteFile(r.w.Source.File, []byte(tc.file), 0o600))
			r.app = tc.app
			err := r.w.RestoreCredential(goodLogin)
			assert.Equal(t, tc.ok, err == nil, "%v", err)
			assert.Equal(t, []string{"good"}, r.sets, "never writes the failed login")
		})
	}
}

func TestWrite_UnansweredAndUnchangedIsInDoubtUntilThePutBackIsAnswered(t *testing.T) {
	for _, answered := range []bool{true, false} {
		r := newWriterRig(t)
		r.app = func(_, u, _ string) error {
			if u == "good" || !answered {
				return credential.ErrUnanswered
			}
			return nil
		}
		err := r.w.WriteCredential(goodLogin)
		require.Error(t, err)
		assert.Equal(t, !answered, errors.Is(err, ErrLoginInDoubt), "%v", err)
	}
}

func TestRotationRunning_WhilePending(t *testing.T) {
	r := newRotationRig(t)
	assert.False(t, r.d.rotationRunning())
	require.NoError(t, r.store.SetPending(credential.Pending{From: goodLogin, To: "x"}))
	assert.True(t, r.d.rotationRunning())
}

func TestRotate_KeepsAsideTheSavedLoginNotTheConnectedOne(t *testing.T) {
	r := newRotationRig(t)
	r.writer.current = goodLogin // changed in the web UI since this daemon started
	resp := r.rotate(t, r.request(t, "cs463-212-c", newPass))
	require.Nil(t, resp.Error)
	p, err := r.store.Pending()
	require.NoError(t, err)
	assert.Equal(t, goodLogin, p.From)
}

func TestProbation_OnNeitherLoginProvesNothing(t *testing.T) {
	r := newProbationRig(t, credential.Login{Username: "third", Password: "x"},
		&credential.Pending{From: goodLogin, To: "cs463-212-c"})
	r.d.startCredentialProbation()
	assert.False(t, r.d.credentialOnProbation())
	assert.Nil(t, r.pending(t))
	assert.Equal(t, "rolled_back", string(r.d.credInfo.State))
}
