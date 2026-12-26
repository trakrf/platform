package logger

import (
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A bare slog call anywhere in the backend follows the logger profile: one
// JSON line with the level, the profile fields and the error text.
func TestInitializeRoutesSlogThroughProfile(t *testing.T) {
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	require.NoError(t, err)
	stdout := os.Stdout
	os.Stdout = out // Initialize writes to os.Stdout
	// Only os.Stdout is restored: the logger globals keep this file, as the
	// other tests in this package also leave them set.
	t.Cleanup(func() { os.Stdout = stdout })

	Initialize(&Config{Environment: EnvProd, Level: "info", Format: "json"})
	slog.Error("Storage error", "status", 500, "error", errors.New("boom"))

	raw, err := os.ReadFile(out.Name())
	require.NoError(t, err)
	var line map[string]any
	require.NoError(t, json.Unmarshal(raw, &line), "slog output is not one JSON line: %q", raw)
	assert.Equal(t, "error", line["level"])
	assert.Equal(t, "Storage error", line["message"])
	assert.Equal(t, "prod", line["env"])
	assert.Equal(t, float64(500), line["status"])
	assert.Equal(t, "boom", line["error"])
	assert.Equal(t, 1, strings.Count(string(raw), `"time"`), "one timestamp, not two")
}

// A standard log line is not lost at level warn or error. net/http reports
// its server faults there: serve.go sets no http.Server.ErrorLog.
func TestInitializeKeepsStandardLogAtWarnAndError(t *testing.T) {
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	require.NoError(t, err)
	stdout, level := os.Stdout, zerolog.GlobalLevel()
	def, w, flags := slog.Default(), log.Writer(), log.Flags()
	logLevel := slog.SetLogLoggerLevel(slog.LevelInfo) // the Go default; this reads the old value
	os.Stdout = out                                    // Initialize writes to os.Stdout
	// The slog and log globals are restored too: a level above info that
	// stays set can hide the lines of a later test.
	t.Cleanup(func() {
		os.Stdout = stdout
		zerolog.SetGlobalLevel(level)
		slog.SetDefault(def)
		slog.SetLogLoggerLevel(logLevel)
		log.SetOutput(w) // after slog.SetDefault, which can set both
		log.SetFlags(flags)
	})

	for _, level := range []string{"warn", "error"} {
		Initialize(&Config{Environment: EnvProd, Level: level, Format: "json"})
		log.Print("http: panic serving 127.0.0.1:1: boom")
	}

	raw, err := os.ReadFile(out.Name())
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(raw), `"message":"http: panic serving 127.0.0.1:1: boom"`),
		"one line for each level: %q", raw)
}
