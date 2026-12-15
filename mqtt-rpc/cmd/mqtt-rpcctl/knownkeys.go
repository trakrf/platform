package main

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// recordedKey is the key recorded for base, from -expect-key or from the
// -known-keys file. Exactly one of them is required.
func recordedKey(keysFile, expectKey, base string) (string, error) {
	switch {
	case keysFile != "" && expectKey != "":
		return "", errors.New("pass -known-keys or -expect-key, not both")
	case expectKey != "":
		if err := checkKey(expectKey); err != nil {
			return "", fmt.Errorf("-expect-key: %w", err)
		}
		return expectKey, nil
	case keysFile != "":
		f, err := os.Open(keysFile)
		if err != nil {
			return "", err
		}
		defer f.Close()
		keys, err := knownKeys(f)
		if err != nil {
			return "", fmt.Errorf("%s: %w", keysFile, err)
		}
		k, ok := keys[base]
		if !ok {
			return "", fmt.Errorf("%s has no key for %s; record it over SSH first (see CREDENTIALS.md)", keysFile, base)
		}
		return k, nil
	default:
		return "", errors.New("pass -known-keys FILE or -expect-key KEY: the password is sealed only to a key recorded for the reader")
	}
}

// knownKeys reads "<base topic> <public key>" lines. Blank lines and lines
// starting with # are skipped. A base listed twice with different keys is an
// error, never a choice.
func knownKeys(r io.Reader) (map[string]string, error) {
	keys := map[string]string{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 {
			return nil, fmt.Errorf("line %d: want <base topic> <public key>", n)
		}
		if err := checkKey(f[1]); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if prev, ok := keys[f[0]]; ok && prev != f[1] {
			return nil, fmt.Errorf("line %d: %s is listed with two different keys", n, f[0])
		}
		keys[f[0]] = f[1]
	}
	return keys, sc.Err()
}

func checkKey(k string) error {
	raw, err := base64.StdEncoding.DecodeString(k)
	if err != nil || len(raw) != 32 {
		return errors.New("not a base64 32-byte public key")
	}
	return nil
}
