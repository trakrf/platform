package credential

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/nacl/box"
)

func TestLoadOrCreate_MissingFileCreatesPrivateKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credential", "key")

	k, err := LoadOrCreate(path)
	require.NoError(t, err)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "only the daemon may read the private key")

	pub, err := base64.StdEncoding.DecodeString(k.PublicKey())
	require.NoError(t, err)
	assert.Len(t, pub, 32)
}

func TestLoadOrCreate_KeepsTheKeyAcrossRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")

	first, err := LoadOrCreate(path)
	require.NoError(t, err)
	second, err := LoadOrCreate(path)
	require.NoError(t, err)

	assert.Equal(t, first.PublicKey(), second.PublicKey(), "a restart must not change the key the cloud sealed to")
}

// Fresh tells the daemon to log that the key changed: until the cloud fetches
// the new public key, anything it sealed to the old one cannot be opened.
func TestLoadOrCreate_ReportsWhetherTheKeyIsNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")

	created, err := LoadOrCreate(path)
	require.NoError(t, err)
	loaded, err := LoadOrCreate(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("not a key"), 0o600))
	replaced, err := LoadOrCreate(path)
	require.NoError(t, err)

	assert.True(t, created.Fresh, "no file: a new key")
	assert.False(t, loaded.Fresh, "a saved key: not new")
	assert.True(t, replaced.Fresh, "an unusable file: a new key")
}

func TestLoadOrCreate_PublicKeyMatchesAnExistingPrivateKey(t *testing.T) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(path, priv[:], 0o600))

	k, err := LoadOrCreate(path)
	require.NoError(t, err)

	assert.Equal(t, base64.StdEncoding.EncodeToString(pub[:]), k.PublicKey())
}

func TestLoadOrCreate_ReplacesAnUnusableKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(path, []byte("not a key"), 0o600))

	k, err := LoadOrCreate(path)
	require.NoError(t, err)

	again, err := LoadOrCreate(path)
	require.NoError(t, err)
	assert.Equal(t, k.PublicKey(), again.PublicKey(), "the replacement must be saved, not regenerated on every start")
}

// The sealed form is the contract with the backend, which seals with its own
// NaCl implementation. Sealing here with box directly, not this package's
// Seal, proves Open accepts what any SealAnonymous produces.
func TestOpen_AcceptsAStandardSealedBox(t *testing.T) {
	k, err := LoadOrCreate(filepath.Join(t.TempDir(), "key"))
	require.NoError(t, err)
	pub := decodeKey(t, k.PublicKey())

	sealed, err := box.SealAnonymous(nil, []byte("s3cret-pass"), pub, rand.Reader)
	require.NoError(t, err)

	got, err := k.Open(base64.StdEncoding.EncodeToString(sealed))
	require.NoError(t, err)
	assert.Equal(t, "s3cret-pass", string(got))
}

func TestSeal_OpensWithAStandardSealedBox(t *testing.T) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	require.NoError(t, err)

	sealed, err := Seal(base64.StdEncoding.EncodeToString(pub[:]), []byte("s3cret-pass"))
	require.NoError(t, err)

	raw, err := base64.StdEncoding.DecodeString(sealed)
	require.NoError(t, err)
	got, ok := box.OpenAnonymous(nil, raw, pub, priv)
	require.True(t, ok)
	assert.Equal(t, "s3cret-pass", string(got))
}

func TestOpen_RefusesABoxSealedToAnotherKey(t *testing.T) {
	k, err := LoadOrCreate(filepath.Join(t.TempDir(), "key"))
	require.NoError(t, err)
	other, _, err := box.GenerateKey(rand.Reader)
	require.NoError(t, err)
	sealed, err := Seal(base64.StdEncoding.EncodeToString(other[:]), []byte("s3cret-pass"))
	require.NoError(t, err)

	_, err = k.Open(sealed)
	assert.Error(t, err)
}

func TestOpen_RefusesMalformedInput(t *testing.T) {
	k, err := LoadOrCreate(filepath.Join(t.TempDir(), "key"))
	require.NoError(t, err)

	for name, sealed := range map[string]string{
		"not base64": "%%%",
		"empty":      "",
		"too short":  base64.StdEncoding.EncodeToString([]byte("short")),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := k.Open(sealed)
			assert.Error(t, err)
		})
	}
}

func TestSeal_RefusesAPublicKeyOfTheWrongSize(t *testing.T) {
	for name, pub := range map[string]string{
		"not base64": "%%%",
		"31 bytes":   base64.StdEncoding.EncodeToString(make([]byte, 31)),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Seal(pub, []byte("s3cret-pass"))
			assert.Error(t, err)
		})
	}
}

func decodeKey(t *testing.T, b64 string) *[32]byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(b64)
	require.NoError(t, err)
	require.Len(t, raw, 32)
	var k [32]byte
	copy(k[:], raw)
	return &k
}

// After the rename the new key is in place: a failed directory sync must not
// throw it away, nor hide that it is new.
func TestLoadOrCreate_KeepsANewKeyWhenTheDirectorySyncFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credential", "key")
	real := syncDir
	syncDir = func(string) error { return errors.New("input/output error") }
	t.Cleanup(func() { syncDir = real })

	k, err := LoadOrCreate(path)
	require.ErrorIs(t, err, ErrNotDurable)
	assert.Contains(t, err.Error(), "credential:")
	assert.True(t, k.Fresh, "the key is new")
	require.Len(t, k.PublicKey(), base64.StdEncoding.EncodedLen(32))

	syncDir = real
	again, err := LoadOrCreate(path)
	require.NoError(t, err)
	assert.Equal(t, k.PublicKey(), again.PublicKey(), "the key returned is the one on disk")
}

// key.pub lets an operator read the public key over SSH, a path that is not
// the broker, without the private key leaving the reader.
func TestSavePublic_WritesTheBase64PublicKey(t *testing.T) {
	dir := t.TempDir()
	k, err := LoadOrCreate(filepath.Join(dir, "key"))
	require.NoError(t, err)

	pubPath := filepath.Join(dir, "key.pub")
	require.NoError(t, k.SavePublic(pubPath))

	b, err := os.ReadFile(pubPath)
	require.NoError(t, err)
	assert.Equal(t, k.PublicKey()+"\n", string(b))
	info, err := os.Stat(pubPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())
	priv, err := os.Stat(filepath.Join(dir, "key"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), priv.Mode().Perm(), "the private key stays private")
}
