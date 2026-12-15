package readerd

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/nacl/box"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// knownKey saves a keypair made by box itself, so the expected public key is
// not computed by the code under test.
func knownKey(t *testing.T) (credential.Key, string) {
	t.Helper()
	pub, priv, err := box.GenerateKey(rand.Reader)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(path, priv[:], 0o600))
	k, err := credential.LoadOrCreate(path)
	require.NoError(t, err)
	return k, base64.StdEncoding.EncodeToString(pub[:])
}

func capabilities(t *testing.T, d *Daemon) (readerrpc.Capabilities, map[string]json.RawMessage) {
	t.Helper()
	req, _ := json.Marshal(readerrpc.Request{ID: 1, Src: "s", Method: readerrpc.MethodGetCapabilities})
	_, reply := d.handleRPC(req)
	resp := decodeResponse(t, reply)
	require.Nil(t, resp.Error)
	var caps readerrpc.Capabilities
	require.NoError(t, json.Unmarshal(resp.Result, &caps))
	var raw struct {
		Daemon map[string]json.RawMessage `json:"daemon"`
	}
	require.NoError(t, json.Unmarshal(resp.Result, &raw))
	return caps, raw.Daemon
}

func TestGetCapabilitiesReportsTheCredentialPublicKey(t *testing.T) {
	k, want := knownKey(t)

	t.Run("without an updater", func(t *testing.T) {
		d := newTestDaemon(&fakeAdapter{})
		d.SetCredentialKey(&k)
		_, daemon := capabilities(t, d)
		assert.JSONEq(t, `"`+want+`"`, string(daemon["credential_pubkey"]))
	})

	t.Run("with an updater", func(t *testing.T) {
		d := newTestDaemon(&fakeAdapter{})
		d.SetUpdater(&fakeUpdater{info: readerrpc.DaemonInfo{Version: "v2"}})
		d.SetCredentialKey(&k)
		_, daemon := capabilities(t, d)
		assert.JSONEq(t, `"`+want+`"`, string(daemon["credential_pubkey"]))
	})
}

// A daemon whose key could not be loaded must not advertise one: the cloud
// would seal to nothing the daemon can open.
func TestGetCapabilitiesOmitsTheKeyWhenThereIsNone(t *testing.T) {
	d := newTestDaemon(&fakeAdapter{})
	_, daemon := capabilities(t, d)
	_, present := daemon["credential_pubkey"]
	assert.False(t, present)
}
