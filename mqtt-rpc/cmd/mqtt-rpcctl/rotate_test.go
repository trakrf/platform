package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

func readerCaps(t *testing.T, pubkey string, rotates bool) json.RawMessage {
	t.Helper()
	caps := readerrpc.Capabilities{Supports: []string{readerrpc.MethodGetCapabilities}}
	if rotates {
		caps.Supports = append(caps.Supports, readerrpc.MethodDaemonRotateCredential)
	}
	if pubkey != "" {
		caps.Daemon = &readerrpc.DaemonInfo{CredentialPubkey: pubkey}
	}
	b, err := json.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRotateRequest_SealsThePasswordToTheReader(t *testing.T) {
	key, err := credential.LoadOrCreate(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	params, err := rotateRequest(readerCaps(t, key.PublicKey(), true), "cs463-212", []byte("new-pass-7c2e"), "ops-1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(params), "new-pass-7c2e") {
		t.Fatal("the password went out in the clear")
	}
	var p readerrpc.RotateCredentialParams
	if err := json.Unmarshal(params, &p); err != nil {
		t.Fatal(err)
	}
	if p.Username != "cs463-212" || p.RequestID != "ops-1" {
		t.Errorf("params = %+v", p)
	}
	got, err := key.Open(p.SealedPassword)
	if err != nil || string(got) != "new-pass-7c2e" {
		t.Errorf("the reader opens %q, %v; want the new password", got, err)
	}
}

func TestRotateRequest_RefusesAReaderThatCannotRotate(t *testing.T) {
	key, err := credential.LoadOrCreate(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, pubkey string
		rotates      bool
		username     string
		password     string
		wantErr      string
	}{
		{"no method", key.PublicKey(), false, "cs463-212", "p", "cannot rotate"},
		{"no key", "", true, "cs463-212", "p", "no credential key"},
		{"no username", key.PublicKey(), true, "", "p", "-username"},
		{"no password", key.PublicKey(), true, "cs463-212", "", "password"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := rotateRequest(readerCaps(t, c.pubkey, c.rotates), c.username, []byte(c.password), "")
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err = %v, want one containing %q", err, c.wantErr)
			}
		})
	}
}

func TestReadPassword_TakesTheFirstLine(t *testing.T) {
	for in, want := range map[string]string{
		"s3cret\n":        "s3cret",
		"s3cret\r\n":      "s3cret",
		"s3cret":          "s3cret",
		"s3cret\nextra\n": "s3cret",
		" spaced pass \n": " spaced pass ",
	} {
		got, err := readPassword(strings.NewReader(in))
		if err != nil || string(got) != want {
			t.Errorf("readPassword(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := readPassword(strings.NewReader("\n")); err == nil {
		t.Error("an empty password was accepted")
	}
}
