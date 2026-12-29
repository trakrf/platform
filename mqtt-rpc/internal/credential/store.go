package credential

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// DefaultDir holds the key, the pending rotation and the last result.
const DefaultDir = "/opt/trakrf/credential"

const (
	pendingFile = "previous"
	lastFile    = "last.json"
)

// Login is a broker username and password.
type Login struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Pending is a rotation saved but not yet confirmed: the login to go back to,
// and the username it was rotated to.
type Pending struct {
	From Login     `json:"from"`
	To   string    `json:"to"`
	At   time.Time `json:"at"`
}

// Store keeps the rotation state on the reader's persistent filesystem, so a
// restart halfway through a rotation can still roll back.
type Store struct{ Dir string }

// Pending returns the unconfirmed rotation, or nil when there is none. A file
// that cannot be read is an error: it holds the only copy of the old login.
func (s Store) Pending() (*Pending, error) {
	var p Pending
	ok, err := s.read(pendingFile, &p)
	if !ok || err != nil {
		return nil, err
	}
	return &p, nil
}

// SetPending saves a rotation before the new login is written.
func (s Store) SetPending(p Pending) error { return s.write(pendingFile, p) }

// ErrUnanswered marks a save that was sent to the reader's app and got no usable
// answer: the app may still apply it later.
var ErrUnanswered = errors.New("the reader's app did not answer the save")

// ClearPending forgets the old login, once the new one is confirmed or the
// old one is back.
func (s Store) ClearPending() error {
	err := os.Remove(filepath.Join(s.Dir, pendingFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("credential: clear pending rotation: %w", err)
	}
	return nil
}

// Last returns the most recent rotation's outcome, or nil when there was none.
func (s Store) Last() (*readerrpc.CredentialInfo, error) {
	var info readerrpc.CredentialInfo
	ok, err := s.read(lastFile, &info)
	if !ok || err != nil {
		return nil, err
	}
	return &info, nil
}

// SetLast records a rotation's outcome for the status document.
func (s Store) SetLast(info readerrpc.CredentialInfo) error { return s.write(lastFile, info) }

func (s Store) read(name string, v any) (bool, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("credential: read %s: %w", name, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("credential: parse %s: %w", name, err)
	}
	return true, nil
}

func (s Store) write(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(s.Dir, name), b, 0o600)
}
