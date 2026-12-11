package storage

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestCleanDriveError_KeepsShortText(t *testing.T) {
	assert.Equal(t, "rpc timeout", cleanDriveError("rpc timeout"))
}

func TestCleanDriveError_CapsLongTextOnARuneBoundary(t *testing.T) {
	long := strings.Repeat("é", maxDriveErrorBytes) // 2 bytes per rune
	got := cleanDriveError(long)
	assert.LessOrEqual(t, len(got), maxDriveErrorBytes)
	assert.True(t, utf8.ValidString(got), "a cut must not split a rune")
	assert.Greater(t, len(got), maxDriveErrorBytes-4)
}

// Postgres rejects NUL and invalid UTF-8 in text; a transport error carrying a
// response body can hold either.
func TestCleanDriveError_DropsWhatPostgresRejects(t *testing.T) {
	assert.Equal(t, "bad body � end", cleanDriveError("bad\x00 body \xff end"))
}
