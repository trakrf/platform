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

// cmdRotateCredential moves a reader onto a new broker login. The password is
// read from stdin and sealed to the key the reader advertises, so only that
// reader can open it.
func cmdRotateCredential(args []string) error {
	fs, base, ca := rpcFlags("rotate-credential")
	username := fs.String("username", "", "the reader's new broker username")
	requestID := fs.String("request-id", "", "an id for the reader's log")
	_ = fs.Parse(args)
	if *base == "" {
		return errors.New("-base is required")
	}
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		return errors.New("pipe the new password on stdin, e.g. < file; it is never taken as a flag")
	}
	password, err := readPassword(os.Stdin)
	if err != nil {
		return err
	}

	b, err := ask(*base, *ca, readerrpc.MethodGetCapabilities, nil, 15*time.Second)
	if err != nil {
		return err
	}
	var resp readerrpc.Response
	if err := json.Unmarshal(b, &resp); err != nil {
		return fmt.Errorf("unreadable capabilities reply: %w", err)
	}
	if resp.Error != nil {
		return fmt.Errorf("reader error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	params, err := rotateRequest(resp.Result, *username, password, *requestID)
	if err != nil {
		return err
	}
	return rpcWithin(*base, *ca, readerrpc.MethodDaemonRotateCredential, params, rotateWait)
}

// rotateRequest builds Daemon.RotateCredential params from the reader's
// capabilities, refusing a reader that cannot rotate.
func rotateRequest(caps json.RawMessage, username string, password []byte, requestID string) (json.RawMessage, error) {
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
