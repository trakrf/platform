package readerd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
)

// credentialWriteTimeout bounds one change of the entry through the reader's
// own app, the form login and logout included.
const credentialWriteTimeout = 30 * time.Second

// credentialSettle is how long the CloudServer file may take to show a change
// the reader's app has acknowledged.
const credentialSettle = 5 * time.Second

// CloudServerWriter is the CredentialWriter for a reader whose broker login is
// its CloudServer entry: the reader's own app publishes reads with it, and the
// daemon reads it from the same file at start. Set changes the login through
// the reader's app (cs463.Client.SetCloudServerLogin); the file is then read
// back, and the write counts only if the entry carries the new login and
// nothing else in the file changed.
//
// No error from here carries a password.
type CloudServerWriter struct {
	Source CloudServerSource
	Set    func(ctx context.Context, serverID, username, password string) error

	settle time.Duration // zero means credentialSettle
}

// WriteCredential implements CredentialWriter. After an error the old login
// is in place, unless it could not be put back: that error wraps ErrLoginInDoubt.
func (w CloudServerWriter) WriteCredential(l credential.Login) error {
	ctx, cancel := context.WithTimeout(context.Background(), credentialWriteTimeout)
	defer cancel()

	before, err := os.ReadFile(w.Source.File)
	if err != nil {
		return fmt.Errorf("read the CloudServer config: %w", err)
	}
	old, err := loginChange(before, before, w.Source.ServerID)
	if err != nil {
		return err
	}

	setErr := w.Set(ctx, w.Source.ServerID, l.Username, l.Password)
	settle := w.settle
	if settle == 0 {
		settle = credentialSettle
	}
	var got credential.Login
	for end := time.Now().Add(settle); ; time.Sleep(100 * time.Millisecond) {
		var after []byte
		if after, err = os.ReadFile(w.Source.File); err == nil {
			got, err = loginChange(before, after, w.Source.ServerID)
		}
		if err == nil && got != l && setErr == nil {
			err = errors.New("the CloudServer config does not show the new login")
		}
		// A failed Set is watched for the whole window as well: its request
		// may have reached the reader, and the file can lag the reader's app.
		landed := setErr == nil && err == nil
		changed := setErr != nil && err == nil && got != old
		if landed || changed || time.Now().After(end) {
			break
		}
	}
	if setErr == nil && err == nil {
		return nil
	}
	if setErr != nil && err == nil && got == old {
		return setErr // refused, and the file shows it changed nothing
	}

	// The entry may have changed, yet the write cannot be counted. Put the old
	// login back, so the reader's app and the daemon stay on the same one.
	// It gets a deadline of its own: the failed write may have used up the first.
	err = errors.Join(setErr, err)
	ctx, cancel = context.WithTimeout(context.Background(), credentialWriteTimeout)
	defer cancel()
	if rerr := w.Set(ctx, w.Source.ServerID, old.Username, old.Password); rerr != nil {
		return fmt.Errorf("%w: %w; and the old login could not be put back: %w", ErrLoginInDoubt, err, rerr)
	}
	return fmt.Errorf("%w; the old login was put back", err)
}

// loginChange returns the login of entry serverID in after, and an error if
// anything but that login differs from before. It names what differs, never
// a value.
func loginChange(before, after []byte, serverID string) (credential.Login, error) {
	var was, now []map[string]json.RawMessage
	if err := json.Unmarshal(before, &was); err != nil {
		return credential.Login{}, fmt.Errorf("parse the CloudServer config: %w", err)
	}
	if err := json.Unmarshal(after, &now); err != nil {
		return credential.Login{}, fmt.Errorf("parse the CloudServer config after the write: %w", err)
	}
	if len(was) != len(now) {
		return credential.Login{}, fmt.Errorf("the CloudServer config went from %d entries to %d", len(was), len(now))
	}
	var l credential.Login
	found := false
	for i := range now {
		var id string
		_ = json.Unmarshal(now[i]["serverId"], &id)
		target := id == serverID && !found
		if target {
			found = true
			_ = json.Unmarshal(now[i]["username"], &l.Username)
			_ = json.Unmarshal(now[i]["password"], &l.Password)
		}
		if len(was[i]) != len(now[i]) {
			return credential.Login{}, fmt.Errorf("CloudServer entry %d gained or lost a field", i)
		}
		for k, v := range now[i] {
			if target && (k == "username" || k == "password") {
				continue
			}
			if old, ok := was[i][k]; !ok || !bytes.Equal(old, v) {
				return credential.Login{}, fmt.Errorf("CloudServer entry %d: %q changed", i, k)
			}
		}
	}
	if !found {
		return credential.Login{}, fmt.Errorf("no CloudServer entry %q", serverID)
	}
	return l, nil
}
