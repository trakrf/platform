// Package credential lets the cloud send a reader a new broker password that
// only that reader's daemon can read.
//
// Anyone holding the shared broker login can subscribe to every reader's rpc
// topic, so a password sent in the clear would leak to all of them. Instead the
// daemon keeps an X25519 keypair, publishes the public half in its
// capabilities, and the cloud seals the password to it with NaCl's anonymous
// sealed box (libsodium crypto_box_seal). Only the daemon's private key opens it.
package credential

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/nacl/box"
)

// DefaultKeyPath is on the reader's persistent root filesystem, next to the
// daemon's other state under /opt/trakrf.
const DefaultKeyPath = "/opt/trakrf/credential/key"

// DefaultPublicKeyPath holds the public half, base64, rewritten on every
// start, so an operator can read it over SSH rather than over the broker.
const DefaultPublicKeyPath = "/opt/trakrf/credential/key.pub"

const keySize = 32

// Key is the daemon's keypair for sealed credentials.
type Key struct {
	public  [keySize]byte
	private [keySize]byte
	// Fresh is true when LoadOrCreate generated this key, because the file was
	// missing or unusable. Anything sealed to an earlier key no longer opens.
	Fresh bool
}

// LoadOrCreate reads the private key at path, or generates one and saves it
// (0600, written atomically) when the file is missing or not a key. Replacing
// an unusable file costs nothing lasting: the cloud fetches the public key
// before every rotation, and it protects only passwords in flight.
func LoadOrCreate(path string) (Key, error) {
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Key{}, fmt.Errorf("credential: read key: %w", err)
	}
	if len(raw) == keySize {
		var k Key
		copy(k.private[:], raw)
		pub, err := curve25519.X25519(k.private[:], curve25519.Basepoint)
		if err == nil {
			copy(k.public[:], pub)
			return k, nil
		}
	}

	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return Key{}, fmt.Errorf("credential: generate key: %w", err)
	}
	k := Key{public: *pub, private: *priv, Fresh: true}
	if err := writeFile(path, priv[:], 0o600); err != nil {
		if errors.Is(err, ErrNotDurable) {
			return k, err // the key is in place; only its durability is in doubt
		}
		return Key{}, err
	}
	return k, nil
}

// PublicKey is the base64 public key the cloud seals to.
func (k Key) PublicKey() string { return base64.StdEncoding.EncodeToString(k.public[:]) }

// SavePublic writes the public key, base64 and a newline, to path (mode 0644),
// for an operator to read over SSH and record.
func (k Key) SavePublic(path string) error {
	return writeFile(path, []byte(k.PublicKey()+"\n"), 0o644)
}

// Open returns the plaintext of a base64 sealed box addressed to this key.
func (k Key) Open(sealed string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return nil, fmt.Errorf("credential: sealed value is not base64: %w", err)
	}
	out, ok := box.OpenAnonymous(nil, raw, &k.public, &k.private)
	if !ok {
		return nil, errors.New("credential: sealed value does not open with this reader's key")
	}
	return out, nil
}

// Seal seals plaintext to a base64 public key, as the cloud does before a
// rotation. The result is base64.
func Seal(publicKey string, plaintext []byte) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil {
		return "", fmt.Errorf("credential: public key is not base64: %w", err)
	}
	if len(raw) != keySize {
		return "", fmt.Errorf("credential: public key is %d bytes, want %d", len(raw), keySize)
	}
	var pub [keySize]byte
	copy(pub[:], raw)
	out, err := box.SealAnonymous(nil, plaintext, &pub, rand.Reader)
	if err != nil {
		return "", fmt.Errorf("credential: seal: %w", err)
	}
	return base64.StdEncoding.EncodeToString(out), nil
}

// writeFile replaces path atomically with data at mode: a temp file in the
// same directory, fsynced, renamed over, then the directory fsynced.
func writeFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	name := filepath.Base(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("credential: %s dir: %w", name, err)
	}
	tmp, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return fmt.Errorf("credential: write %s: %w", name, err)
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("credential: write %s: %w", name, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("credential: write %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("credential: sync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("credential: write %s: %w", name, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("credential: replace %s: %w", name, err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("credential: sync %s dir: %w: %w", name, ErrNotDurable, err)
	}
	return nil
}

// ErrNotDurable marks a write that is in place but whose directory sync
// failed: a power cut could still undo it. The caller keeps what it wrote and
// logs a warning.
var ErrNotDurable = errors.New("written, but not yet durable")

// syncDir fsyncs a directory, so a rename in it survives a power cut. A
// variable so tests can fail it.
var syncDir = func(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
