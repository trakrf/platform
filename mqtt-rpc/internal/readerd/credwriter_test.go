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
		{"the reply is lost after the entry changed",
			func(path, user, pass string) error {
				_ = os.WriteFile(path, []byte(cloudServerJSON(user, pass, "ca.pem")), 0o600)
				if user == "new-user" {
					return errors.New("timed out")
				}
				return nil
			},
			"new-user,old-user", "timed out; the old login was put back"},
		{"the reply is lost and the entry changes a moment later",
			func(path, user, pass string) error {
				if user != "new-user" {
					return os.WriteFile(path, []byte(cloudServerJSON(user, pass, "ca.pem")), 0o600)
				}
				time.AfterFunc(100*time.Millisecond, func() {
					_ = os.WriteFile(path, []byte(cloudServerJSON(user, pass, "ca.pem")), 0o600)
				})
				return errors.New("timed out")
			},
			"new-user,old-user", "timed out; the old login was put back"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newWriterRig(t)
			r.app = tc.app
			err := r.w.WriteCredential(credential.Login{Username: "new-user", Password: "new-secret"})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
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

// The entry changed, the reply was lost, and the put-back fails too: the
// caller must be told the reader's login is in doubt.
func TestCloudServerWriter_AFailedPutBackIsInDoubt(t *testing.T) {
	r := newWriterRig(t)
	r.app = func(path, user, pass string) error {
		if user == "new-user" {
			_ = os.WriteFile(path, []byte(cloudServerJSON(user, pass, "ca.pem")), 0o600)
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
