package logger

import (
	"log/slog"
	"os"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

var globalLogger *zerolog.Logger

func Initialize(cfg *Config) *zerolog.Logger {
	level := parseLevel(cfg.Level)
	zerolog.SetGlobalLevel(level)

	var logger zerolog.Logger
	if cfg.Format == "console" {
		output := zerolog.ConsoleWriter{
			Out:        os.Stdout,
			TimeFormat: time.RFC3339,
			NoColor:    !cfg.ColorOutput,
		}
		logger = zerolog.New(output).With().Timestamp().Logger()
	} else {
		logger = zerolog.New(os.Stdout).With().Timestamp().Logger()
	}

	if cfg.IncludeCaller {
		logger = logger.With().Caller().Logger()
	}

	logger = logger.With().
		Str("service", cfg.ServiceName).
		Str("env", string(cfg.Environment)).
		Str("version", cfg.Version).
		Logger()

	if cfg.IncludeStack {
		logger = logger.With().Stack().Logger()
	}

	globalLogger = &logger
	log.Logger = logger
	// The slog default below also takes the lines of the standard log package
	// (net/http writes its server faults there). They get level error, not
	// the Go default info, so that level warn or error does not drop them.
	// Limit: level fatal drops them, as it drops each error line.
	slog.SetLogLoggerLevel(slog.LevelError)
	// log/slog callers get the same profile as zerolog callers.
	// Limit: with IncludeCaller (dev profile) the caller field of a slog line
	// names zerolog's slog.go, not the call site. A handler that reads
	// Record.PC is the upgrade path.
	// Limit: a library that builds its own slog.Logger does not use this
	// default. River does (outbox/runtime.go sets no river.Config.Logger), so
	// its lines stay plain text. Logger: slog.Default() there is the upgrade
	// path.
	slog.SetDefault(slog.New(zerolog.NewSlogHandler(logger)))

	return &logger
}

func Get() *zerolog.Logger {
	if globalLogger == nil {
		cfg := NewConfig("unknown")
		return Initialize(cfg)
	}
	return globalLogger
}

// SetForTest replaces the global logger. Intended for tests only.
func SetForTest(l zerolog.Logger) {
	gl := l
	globalLogger = &gl
}

func parseLevel(level string) zerolog.Level {
	switch level {
	case "debug":
		return zerolog.DebugLevel
	case "info":
		return zerolog.InfoLevel
	case "warn":
		return zerolog.WarnLevel
	case "error":
		return zerolog.ErrorLevel
	case "fatal":
		return zerolog.FatalLevel
	default:
		return zerolog.InfoLevel
	}
}
