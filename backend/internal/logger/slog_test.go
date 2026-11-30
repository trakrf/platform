package logger

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/rs/zerolog"
)

func slogLine(t *testing.T, level zerolog.Level, emit func(*slog.Logger)) map[string]any {
	t.Helper()
	prev := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.DebugLevel)
	t.Cleanup(func() { zerolog.SetGlobalLevel(prev) })

	var buf bytes.Buffer
	zl := zerolog.New(&buf).Level(level).With().Str("env", "prod").Logger()
	emit(slog.New(newSlogHandler(zl)))
	if buf.Len() == 0 {
		return nil
	}
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("slog output is not one JSON line: %v\n%s", err, buf.String())
	}
	return line
}

func TestSlogHandlerWritesThroughZerolog(t *testing.T) {
	line := slogLine(t, zerolog.InfoLevel, func(l *slog.Logger) {
		l.Error("Storage error", "status", 500, "error", errors.New("boom"))
	})

	want := map[string]any{
		"level":   "error",
		"message": "Storage error",
		"env":     "prod", // fields set on the zerolog logger carry over
		"status":  float64(500),
		"error":   "boom", // not "{}", which plain JSON marshalling gives an error
	}
	for k, v := range want {
		if line[k] != v {
			t.Errorf("%s = %v, want %v", k, line[k], v)
		}
	}
}

func TestSlogHandlerLevels(t *testing.T) {
	for slogLevel, want := range map[slog.Level]string{
		slog.LevelDebug: "debug",
		slog.LevelInfo:  "info",
		slog.LevelWarn:  "warn",
		slog.LevelError: "error",
	} {
		line := slogLine(t, zerolog.DebugLevel, func(l *slog.Logger) {
			l.Log(t.Context(), slogLevel, "msg")
		})
		if line["level"] != want {
			t.Errorf("slog %v logged at %v, want %v", slogLevel, line["level"], want)
		}
	}
}

func TestSlogHandlerRespectsLoggerLevel(t *testing.T) {
	line := slogLine(t, zerolog.WarnLevel, func(l *slog.Logger) { l.Info("dropped") })
	if line != nil {
		t.Errorf("info line written by a warn-level logger: %v", line)
	}
}

func TestSlogHandlerWithAttrsAndGroups(t *testing.T) {
	line := slogLine(t, zerolog.InfoLevel, func(l *slog.Logger) {
		l.With("request_id", "r1").WithGroup("db").Info("msg", "pool", slog.GroupValue(slog.Int("max", 4)))
	})
	if line["request_id"] != "r1" || line["db.pool.max"] != float64(4) {
		t.Errorf("unexpected fields: %v", line)
	}
}

// Initialize is the single place that wires slog, so a bare slog.Info anywhere
// in the backend follows the configured profile.
func TestInitializeSetsSlogDefault(t *testing.T) {
	Initialize(&Config{Level: "info", Format: "json", Environment: EnvProd})
	if _, ok := slog.Default().Handler().(slogHandler); !ok {
		t.Errorf("slog default handler is %T, want slogHandler", slog.Default().Handler())
	}
}
