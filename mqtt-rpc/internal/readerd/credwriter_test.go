package readerd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
)

const writerServerID = "TrakRF mqtt-rpc MQTT Server"

func cloudServerJSON(user, pass, certFile string) string {
	return `[{"serverId":"other","type":"HTTP","username":"x","password":"y"},
{"serverId":"` + writerServerID + `","type":"MQTT","path":"broker.example","port":8883,"clientId":"csl-000001",
"username":"` + user + `","password":"` + pass + `","enableSSL":true,"serverCertFile":"` + certFile + `","topic":"acme/dock-1/reads"}]`
}

// writerRig is a CloudServer file and a stand-in for the reader's app: each
// Set call is recorded and then handled by app.
type writerRig struct {
	w    CloudServerWriter
	sets []string
	app  func(path, user, pass string) error
}

func newWriterRig(t *testing.T) *writerRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "CloudServer")
	if err := os.WriteFile(path, []byte(cloudServerJSON("old-user", "old-secret", "ca.pem")), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &writerRig{app: func(path, user, pass string) error {
		return os.WriteFile(path, []byte(cloudServerJSON(user, pass, "ca.pem")), 0o600)
	}}
	r.w = CloudServerWriter{
		Source: CloudServerSource{File: path, ServerID: writerServerID},
		settle: 300 * time.Millisecond,
		Set: func(_ context.Context, id, user, pass string) error {
			if id != writerServerID {
				t.Errorf("Set on %q", id)
			}
			r.sets = append(r.sets, user)
			return r.app(path, user, pass)
		},
	}
	return r
}

func TestCloudServerWriter_SavesTheNewLogin(t *testing.T) {
	r := newWriterRig(t)
	if err := r.w.WriteCredential(credential.Login{Username: "new-user", Password: "new-secret"}); err != nil {
		t.Fatalf("WriteCredential: %v", err)
	}
	data, _ := os.ReadFile(r.w.Source.File)
	bc, err := parseCloudServer(data, writerServerID, "")
	if err != nil || !strings.Contains(bc.URL, "new-user:new-secret@") {
		t.Errorf("the daemon would not start on the new login: %v", err)
	}
}

func TestCloudServerWriter_FailuresLeaveTheOldLogin(t *testing.T) {
	cases := []struct {
		name     string
		app      func(path, user, pass string) error
		wantSets string
		wantErr  string
	}{
		{"the reader refuses and changes nothing",
			func(string, string, string) error { return errors.New("refused") },
			"new-user", "refused"},
		{"the write also changes another field",
			func(path, user, pass string) error {
				cert := "ca.pem"
				if user == "new-user" {
					cert = ""
				}
				return os.WriteFile(path, []byte(cloudServerJSON(user, pass, cert)), 0o600)
			},
			"new-user,old-user", `"serverCertFile" changed; the old login was put back`},
		{"the reader says yes but the file never shows it",
			func(string, string, string) error { return nil },
			"new-user,old-user", "does not show the new login; the old login was put back"},
		{"the put-back's reply is lost, but the file is as it was",
			func(path, user, pass string) error {
				if user == "new-user" {
					return os.WriteFile(path, []byte(cloudServerJSON(user, pass, "")), 0o600)
				}
				_ = os.WriteFile(path, []byte(cloudServerJSON(user, pass, "ca.pem")), 0o600)
				return errors.New("timed out")
			},
			"new-user,old-user", `"serverCertFile" changed; the old login was put back`},
		// The reader's form serves the damaged field, so the put-back sends
		// the damage back with the old login.
		{"the put-back does not repair the other field",
			func(path, user, pass string) error {
				return os.WriteFile(path, []byte(cloudServerJSON(user, pass, "")), 0o600)
			},
			"new-user,old-user", `the old login was put back, but the entry is not as it was: CloudServer entry 1: "serverCertFile" changed`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newWriterRig(t)
			r.app = tc.app
			err := r.w.WriteCredential(credential.Login{Username: "new-user", Password: "new-secret"})
			if err == nil || !strings.HasSuffix(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to end with %q", err, tc.wantErr)
			}
			if errors.Is(err, ErrLoginInDoubt) {
				t.Errorf("the old login is back, yet the error says it is in doubt: %v", err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("error carries a password: %v", err)
			}
			if got := strings.Join(r.sets, ","); got != tc.wantSets {
				t.Errorf("Set calls = %s, want %s", got, tc.wantSets)
			}
			data, _ := os.ReadFile(r.w.Source.File)
			if !strings.Contains(string(data), `"username":"old-user","password":"old-secret"`) {
				t.Errorf("the entry is not on the old login: %s", data)
			}
		})
	}
}

// An entry made through the reader's API has an empty region, and the Modify
// form has no empty choice to send back: the first save fills in the form's
// first region. That is the form's doing on the daemon's own entry, and the
// only change besides the login that counts as none.
func TestCloudServerWriter_OnlyAnEmptyRegionOnItsOwnEntryMayBeFilledIn(t *testing.T) {
	// withRegion gives the entry of that type a region.
	withRegion := func(config, entryType, region string) string {
		return strings.Replace(config, `"type":"`+entryType+`"`, `"type":"`+entryType+`","region":"`+region+`"`, 1)
	}
	cases := []struct {
		name          string
		entryType     string // whose region the save changes
		before, after string
		wantErr       string // "" when the write counts
	}{
		{"empty to the form's first region", "MQTT", "", "af-south-1", ""},
		{"one region to another", "MQTT", "us-east-1", "af-south-1", `CloudServer entry 1: "region" changed`},
		{"an empty region on another entry", "HTTP", "", "af-south-1", `CloudServer entry 0: "region" changed`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newWriterRig(t)
			if err := os.WriteFile(r.w.Source.File, []byte(withRegion(cloudServerJSON("old-user", "old-secret", "ca.pem"), tc.entryType, tc.before)), 0o600); err != nil {
				t.Fatal(err)
			}
			r.app = func(path, user, pass string) error {
				return os.WriteFile(path, []byte(withRegion(cloudServerJSON(user, pass, "ca.pem"), tc.entryType, tc.after)), 0o600)
			}

			err := r.w.WriteCredential(credential.Login{Username: "new-user", Password: "new-secret"})

			wantSets, wantUser := "new-user", "new-user"
			if tc.wantErr != "" {
				wantSets, wantUser = "new-user,old-user", "old-user"
				if err == nil || !strings.HasSuffix(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to end with %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("WriteCredential: %v", err)
			}
			if got := strings.Join(r.sets, ","); got != wantSets {
				t.Errorf("Set calls = %s, want %s", got, wantSets)
			}
			if got, err := r.w.CurrentCredential(); err != nil || got.Username != wantUser {
				t.Errorf("the entry is on %q (%v), want %q", got.Username, err, wantUser)
			}
		})
	}
}

// The reader saved the login but its reply was lost. The file is the proof:
// the write counts, and nothing is written over it. A rollback depends on
// this, because there the login it would "put back" is the one that failed.
func TestCloudServerWriter_ALostReplyCountsOnceTheFileShowsTheLogin(t *testing.T) {
	cases := []struct {
		name string
		app  func(path, user, pass string) error
	}{
		{"the entry changed before the reply was lost",
			func(path, user, pass string) error {
				_ = os.WriteFile(path, []byte(cloudServerJSON(user, pass, "ca.pem")), 0o600)
				return errors.New("timed out")
			}},
		{"the entry changes a moment later",
			func(path, user, pass string) error {
				time.AfterFunc(100*time.Millisecond, func() {
					_ = os.WriteFile(path, []byte(cloudServerJSON(user, pass, "ca.pem")), 0o600)
				})
				return errors.New("timed out")
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newWriterRig(t)
			r.app = tc.app
			if err := r.w.WriteCredential(credential.Login{Username: "new-user", Password: "new-secret"}); err != nil {
				t.Fatalf("WriteCredential: %v", err)
			}
			if got := strings.Join(r.sets, ","); got != "new-user" {
				t.Errorf("Set calls = %s, want only new-user", got)
			}
			data, _ := os.ReadFile(r.w.Source.File)
			if !strings.Contains(string(data), `"username":"new-user","password":"new-secret"`) {
				t.Errorf("the entry is not on the new login: %s", data)
			}
		})
	}
}

// The write damaged another field, the reply was lost, and the put-back fails
// too: the caller must be told the reader's login is in doubt.
func TestCloudServerWriter_AFailedPutBackIsInDoubt(t *testing.T) {
	r := newWriterRig(t)
	r.app = func(path, user, pass string) error {
		if user == "new-user" {
			_ = os.WriteFile(path, []byte(cloudServerJSON(user, pass, "")), 0o600)
		}
		return errors.New("timed out")
	}
	err := r.w.WriteCredential(credential.Login{Username: "new-user", Password: "new-secret"})
	if !errors.Is(err, ErrLoginInDoubt) {
		t.Fatalf("err = %v, want ErrLoginInDoubt", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error carries a password: %v", err)
	}
}

// The reader acknowledges the put-back but never saves it: the entry is still
// on the new login, so the reply must not count.
func TestCloudServerWriter_APutBackTheFileDoesNotShowIsInDoubt(t *testing.T) {
	r := newWriterRig(t)
	r.app = func(path, user, pass string) error {
		if user == "new-user" {
			return os.WriteFile(path, []byte(cloudServerJSON(user, pass, "")), 0o600)
		}
		return nil
	}
	err := r.w.WriteCredential(credential.Login{Username: "new-user", Password: "new-secret"})
	if !errors.Is(err, ErrLoginInDoubt) {
		t.Fatalf("err = %v, want ErrLoginInDoubt", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error carries a password: %v", err)
	}
}

// The entry had no login, and after a failed write the file cannot be read:
// an empty login read from nothing must not pass for the old one.
func TestCloudServerWriter_AnUnreadableFileIsInDoubtEvenWithNoOldLogin(t *testing.T) {
	r := newWriterRig(t)
	if err := os.WriteFile(r.w.Source.File, []byte(cloudServerJSON("", "", "ca.pem")), 0o600); err != nil {
		t.Fatal(err)
	}
	r.app = func(path, _, _ string) error {
		_ = os.WriteFile(path, []byte("not json"), 0o600)
		return errors.New("timed out")
	}
	err := r.w.WriteCredential(credential.Login{Username: "new-user", Password: "new-secret"})
	if !errors.Is(err, ErrLoginInDoubt) {
		t.Fatalf("err = %v, want ErrLoginInDoubt", err)
	}
}
