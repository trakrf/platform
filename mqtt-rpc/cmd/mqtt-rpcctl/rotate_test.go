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
	params, err := rotateRequest(readerCaps(t, key.PublicKey(), true), key.PublicKey(), "cs463-212", []byte("new-pass-7c2e"), "ops-1")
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
			_, err := rotateRequest(readerCaps(t, c.pubkey, c.rotates), key.PublicKey(), c.username, []byte(c.password), "")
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

func TestRotateRequest_RefusesAKeyOtherThanTheRecordedOne(t *testing.T) {
	dir := t.TempDir()
	reader, err := credential.LoadOrCreate(filepath.Join(dir, "reader"))
	if err != nil {
		t.Fatal(err)
	}
	impostor, err := credential.LoadOrCreate(filepath.Join(dir, "impostor"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = rotateRequest(readerCaps(t, impostor.PublicKey(), true), reader.PublicKey(), "cs463-212", []byte("p"), "")
	if err == nil || !strings.Contains(err.Error(), "not the one recorded") {
		t.Fatalf("err = %v, want a refusal naming the recorded key", err)
	}
	if _, err := rotateRequest(readerCaps(t, reader.PublicKey(), true), "", "cs463-212", []byte("p"), ""); err == nil {
		t.Fatal("sealed with no recorded key")
	}
}

const (
	keyA = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	keyB = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA="
)

func TestKnownKeys_ReadsOneKeyPerReader(t *testing.T) {
	keys, err := knownKeys(strings.NewReader("# Frederick\n\ntrakrf.id/cs463-84027d " + keyA + "\n  trakrf.id/cs463-212\t" + keyB + "  \n"))
	if err != nil {
		t.Fatal(err)
	}
	if keys["trakrf.id/cs463-84027d"] != keyA || keys["trakrf.id/cs463-212"] != keyB || len(keys) != 2 {
		t.Errorf("keys = %v", keys)
	}
}

func TestKnownKeys_RefusesABadFile(t *testing.T) {
	for name, in := range map[string]string{
		"one field":          "trakrf.id/cs463-212\n",
		"three fields":       "trakrf.id/cs463-212 " + keyA + " extra\n",
		"not base64":         "trakrf.id/cs463-212 not-a-key\n",
		"wrong size":         "trakrf.id/cs463-212 AAAA\n",
		"two keys, one base": "trakrf.id/cs463-212 " + keyA + "\ntrakrf.id/cs463-212 " + keyB + "\n",
	} {
		if _, err := knownKeys(strings.NewReader(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func capsReply(t *testing.T, pubkey string) []byte {
	t.Helper()
	b, err := json.Marshal(readerrpc.Response{ID: 1, Result: readerCaps(t, pubkey, true)})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The real daemon always answers, so a forged answer arrives as a second key.
func TestOneAnswer_RefusesTwoDifferentKeys(t *testing.T) {
	if _, err := oneAnswer([][]byte{capsReply(t, keyA), capsReply(t, keyB)}); err == nil || !strings.Contains(err.Error(), "two different") {
		t.Fatalf("err = %v, want a refusal of two keys", err)
	}
	caps, err := oneAnswer([][]byte{capsReply(t, keyA), capsReply(t, keyA)})
	if err != nil {
		t.Fatal(err)
	}
	var c readerrpc.Capabilities
	if err := json.Unmarshal(caps, &c); err != nil || c.Daemon.CredentialPubkey != keyA {
		t.Errorf("caps = %s, %v", caps, err)
	}
	if _, err := oneAnswer(nil); err == nil {
		t.Error("no answer accepted")
	}
	bad, _ := json.Marshal(readerrpc.Response{ID: 1, Error: &readerrpc.RPCError{Code: -32601, Message: "nope"}})
	if _, err := oneAnswer([][]byte{bad}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("err = %v, want the reader's error", err)
	}
}
