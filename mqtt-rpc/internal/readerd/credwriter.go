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
// nothing else in the file changed, but for an empty region that the reader's
// form filled in (see loginChange).
//
// No error from here carries a password.
type CloudServerWriter struct {
	Source CloudServerSource
	Set    func(ctx context.Context, serverID, username, password string) error

	settle time.Duration // zero means credentialSettle
}

// WriteCredential implements CredentialWriter. The file decides what happened,
// for the write and for the put-back, never the reply to Set. After an error
// the old login is in place, unless the file does not show it: that error
// wraps ErrLoginInDoubt.
func (w CloudServerWriter) WriteCredential(l credential.Login) error {
	ctx, cancel := context.WithTimeout(context.Background(), credentialWriteTimeout)
	defer cancel()

	before, err := os.ReadFile(w.Source.File)
	if err != nil {
		return fmt.Errorf("read the CloudServer config: %w", err)
	}
	old, _, err := loginChange(before, before, w.Source.ServerID)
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
			var differs error
			if got, differs, err = loginChange(before, after, w.Source.ServerID); err == nil {
				err = differs
			}
		}
		if err == nil && got != l && setErr == nil {
			err = errors.New("the CloudServer config does not show the new login")
		}
		// A failed Set is watched for the whole window as well: its request
		// may have reached the reader, and the file can lag the reader's app.
		landed := err == nil && got == l
		changed := setErr != nil && err == nil && got != old
		if landed || changed || time.Now().After(end) {
			break
		}
	}
	if err == nil && got == l {
		// The file is the proof, whatever the reply said. Writing old over a
		// login that landed would undo a rollback: there old is the login
		// that just failed.
		return nil
	}
	// Without an answer the app may still save the new login, after this window.
	unanswered := errors.Is(setErr, credential.ErrUnanswered)
	if setErr != nil && !unanswered && err == nil && got == old {
		return setErr // refused, and the file shows it changed nothing
	}

	// The entry may have changed, yet the write cannot be counted. Put the old
	// login back, so the reader's app and the daemon stay on the same one.
	// It gets a deadline of its own: the failed write may have used up the first.
	err = errors.Join(setErr, err)
	ctx, cancel = context.WithTimeout(context.Background(), credentialWriteTimeout)
	defer cancel()
	rerr := w.Set(ctx, w.Source.ServerID, old.Username, old.Password)
	// The reply proves no more here than it did for the write: read the file.
	var back credential.Login
	var differs, unread error
	for end := time.Now().Add(settle); ; time.Sleep(100 * time.Millisecond) {
		var after []byte
		if after, unread = os.ReadFile(w.Source.File); unread == nil {
			back, differs, unread = loginChange(before, after, w.Source.ServerID)
		}
		if (unread == nil && differs == nil && back == old) || time.Now().After(end) {
			break
		}
	}
	if unread == nil && back != old {
		unread = errors.New("the CloudServer config does not show the old login")
	}
	if unread == nil && unanswered && rerr != nil {
		unread = errors.New("the reader's app may still save the new login")
	}
	if unread != nil {
		return fmt.Errorf("%w: %w; and the old login could not be put back: %w", ErrLoginInDoubt, err, errors.Join(rerr, unread))
	}
	if differs != nil {
		// Set sends every other field as the reader's form serves it now, so
		// it cannot repair one that the failed write damaged.
		return fmt.Errorf("%w; the old login was put back, but the entry is not as it was: %w", err, differs)
	}
	return fmt.Errorf("%w; the old login was put back", err)
}

// CurrentCredential implements CredentialWriter.
func (w CloudServerWriter) CurrentCredential() (credential.Login, error) {
	data, err := os.ReadFile(w.Source.File)
	if err != nil {
		return credential.Login{}, fmt.Errorf("read the CloudServer config: %w", err)
	}
	l, _, err := loginChange(data, data, w.Source.ServerID)
	return l, err
}

// RestoreCredential implements CredentialWriter. Unlike WriteCredential it never
// writes back what it replaced, which is the login that failed, and another
// changed field does not undo the good login. It works on an unreadable file
// too: the reader's app saves the entry from its own copy.
func (w CloudServerWriter) RestoreCredential(l credential.Login) error {
	ctx, cancel := context.WithTimeout(context.Background(), credentialWriteTimeout)
	defer cancel()

	was, err := w.CurrentCredential()
	replaced := err == nil && was != l

	setErr := w.Set(ctx, w.Source.ServerID, l.Username, l.Password)
	settle := w.settle
	if settle == 0 {
		settle = credentialSettle
	}
	for end := time.Now().Add(settle); ; time.Sleep(100 * time.Millisecond) {
		got, err := w.CurrentCredential()
		// A file that showed l all along proves nothing unless the app
		// answered: it may still hold an unsaved write of the failed login.
		if err == nil && got == l && (setErr == nil || replaced) {
			return nil
		}
		if time.Now().After(end) {
			if err == nil && got != l {
				err = errors.New("the CloudServer config does not show the old login")
			}
			return fmt.Errorf("the old login is not confirmed in place: %w", errors.Join(setErr, err))
		}
	}
}

// loginChange returns the login of entry serverID in after. differs says what
// else is not as it is in before; it names the place, never a value. err means
// the two could not be compared entry by entry, and then there is no login:
// an empty one must not pass for a login that the file shows.
func loginChange(before, after []byte, serverID string) (l credential.Login, differs, err error) {
	var was, now []map[string]json.RawMessage
	if err := json.Unmarshal(before, &was); err != nil {
		return credential.Login{}, nil, fmt.Errorf("parse the CloudServer config: %w", err)
	}
	if err := json.Unmarshal(after, &now); err != nil {
		return credential.Login{}, nil, fmt.Errorf("parse the CloudServer config after the write: %w", err)
	}
	if len(was) != len(now) {
		return credential.Login{}, nil, fmt.Errorf("the CloudServer config went from %d entries to %d", len(was), len(now))
	}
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
		if differs != nil {
			continue
		}
		if len(was[i]) != len(now[i]) {
			differs = fmt.Errorf("CloudServer entry %d gained or lost a field", i)
			continue
		}
		for k, v := range now[i] {
			if target && (k == "username" || k == "password") {
				continue
			}
			old, ok := was[i][k]
			if target && k == "region" && string(old) == `""` {
				// The reader's Modify form has no empty region to send back,
				// so the first save of an entry made without one fills in
				// the form's first. A region that was set must not change.
				continue
			}
			if !ok || !bytes.Equal(old, v) {
				differs = fmt.Errorf("CloudServer entry %d: %q changed", i, k)
				break
			}
		}
	}
	if !found {
		return credential.Login{}, nil, fmt.Errorf("no CloudServer entry %q", serverID)
	}
	return l, differs, nil
}
