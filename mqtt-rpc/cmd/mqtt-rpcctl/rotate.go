package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// rotateWait covers the reader's test of the new login, up to 15 s, and the
// trip there and back.
const rotateWait = 30 * time.Second

// answerLinger is how long to keep listening after the reader's first answer
// to GetCapabilities, for a second, forged one.
const answerLinger = 2 * time.Second

// cmdRotateCredential moves a reader onto a new broker login. The password is
// read from stdin and sealed to the reader's key, and only to the key recorded
// for it: the key the reader advertises comes over the broker, where anyone
// holding a login that may publish there could answer with their own.
func cmdRotateCredential(args []string) error {
	fs, base, ca := rpcFlags("rotate-credential")
	username := fs.String("username", "", "the reader's new broker username")
	requestID := fs.String("request-id", "", "an id for the reader's log")
	keysFile := fs.String("known-keys", "", "file of recorded reader keys: <base topic> <public key> per line")
	expectKey := fs.String("expect-key", "", "the reader's recorded public key (base64), instead of -known-keys")
	_ = fs.Parse(args)
	if *base == "" {
		return errors.New("-base is required")
	}
	pinned, err := recordedKey(*keysFile, *expectKey, *base)
	if err != nil {
		return err
	}
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		return errors.New("pipe the new password on stdin, e.g. < file; it is never taken as a flag")
	}
	password, err := readPassword(os.Stdin)
	if err != nil {
		return err
	}

	answers, err := askAll(*base, *ca, readerrpc.MethodGetCapabilities, nil, 15*time.Second, answerLinger)
	if err != nil {
		return err
	}
	caps, err := oneAnswer(answers)
	if err != nil {
		return err
	}
	params, err := rotateRequest(caps, pinned, *username, password, *requestID)
	if err != nil {
		return err
	}
	return rpcWithin(*base, *ca, readerrpc.MethodDaemonRotateCredential, params, rotateWait)
}

// oneAnswer returns the capabilities from the reader's answers to one
// GetCapabilities. The real daemon always answers, so a forged answer shows
// up as a second, different key: refuse then.
func oneAnswer(answers [][]byte) (json.RawMessage, error) {
	if len(answers) == 0 {
		return nil, errors.New("no answer from the reader")
	}
	var first json.RawMessage
	key := ""
	for i, b := range answers {
		var resp readerrpc.Response
		if err := json.Unmarshal(b, &resp); err != nil {
			return nil, fmt.Errorf("unreadable capabilities reply: %w", err)
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("reader error %d: %s", resp.Error.Code, resp.Error.Message)
		}
		var c readerrpc.Capabilities
		if err := json.Unmarshal(resp.Result, &c); err != nil {
			return nil, fmt.Errorf("unreadable capabilities: %w", err)
		}
		k := ""
		if c.Daemon != nil {
			k = c.Daemon.CredentialPubkey
		}
		if i == 0 {
			first, key = resp.Result, k
		} else if k != key {
			return nil, errors.New("two different credential keys answered for this reader: someone else is answering on the broker; nothing was sent")
		}
	}
	return first, nil
}

// rotateRequest builds Daemon.RotateCredential params from the reader's
// capabilities, refusing a reader that cannot rotate or whose key is not the
// one recorded for it.
func rotateRequest(caps json.RawMessage, pinned, username string, password []byte, requestID string) (json.RawMessage, error) {
	if username == "" {
		return nil, errors.New("-username is required")
	}
	if len(password) == 0 {
		return nil, errors.New("the new password is empty")
	}
	var c readerrpc.Capabilities
	if err := json.Unmarshal(caps, &c); err != nil {
		return nil, fmt.Errorf("unreadable capabilities: %w", err)
	}
	if !slices.Contains(c.Supports, readerrpc.MethodDaemonRotateCredential) {
		return nil, errors.New("this reader's daemon cannot rotate its login (too old, or no credential writer on this reader)")
	}
	if c.Daemon == nil || c.Daemon.CredentialPubkey == "" {
		return nil, errors.New("this reader's daemon advertises no credential key")
	}
	if pinned == "" {
		return nil, errors.New("no key recorded for this reader; record it over SSH first (see CREDENTIALS.md)")
	}
	if c.Daemon.CredentialPubkey != pinned {
		return nil, errors.New("the key this reader reports is not the one recorded for it; nothing was sent. If its key really changed, record it again over SSH")
	}
	sealed, err := credential.Seal(c.Daemon.CredentialPubkey, password)
	if err != nil {
		return nil, err
	}
	return json.Marshal(readerrpc.RotateCredentialParams{Username: username, SealedPassword: sealed, RequestID: requestID})
}

// readPassword takes the first line of r, without its line ending.
func readPassword(r io.Reader) ([]byte, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if line == "" {
		return nil, errors.New("the new password is empty")
	}
	return []byte(line), nil
}
