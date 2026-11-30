package logger

import (
	"context"
	"log/slog"

	"github.com/rs/zerolog"
)

// slogHandler routes log/slog records through the zerolog logger, so a slog
// call gets the same profile (format, level, service/env/version fields) as
// every other backend log line instead of slog's plain-text default.
//
// ponytail: with LOG_INCLUDE_CALLER on (dev profile only) the caller field
// names this file, not the slog call site. Use Record.PC if that matters.
type slogHandler struct {
	log    zerolog.Logger
	prefix string // open groups, dot-joined, prepended to attribute keys
}

func newSlogHandler(l zerolog.Logger) slog.Handler {
	return slogHandler{log: l}
}

func (h slogHandler) Enabled(_ context.Context, level slog.Level) bool {
	l := zerologLevel(level)
	return l >= zerolog.GlobalLevel() && l >= h.log.GetLevel()
}

func (h slogHandler) Handle(_ context.Context, r slog.Record) error {
	kv := make([]any, 0, r.NumAttrs()*2)
	r.Attrs(func(a slog.Attr) bool {
		kv = appendAttr(kv, h.prefix, a)
		return true
	})
	h.log.WithLevel(zerologLevel(r.Level)).Fields(kv).Msg(r.Message)
	return nil
}

func (h slogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	var kv []any
	for _, a := range attrs {
		kv = appendAttr(kv, h.prefix, a)
	}
	h.log = h.log.With().Fields(kv).Logger()
	return h
}

func (h slogHandler) WithGroup(name string) slog.Handler {
	if name != "" {
		h.prefix += name + "."
	}
	return h
}

// appendAttr flattens an attribute into zerolog key/value pairs. Groups become
// dotted keys; zerolog's Fields renders error values through its error marshaler.
func appendAttr(kv []any, prefix string, a slog.Attr) []any {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		if a.Key != "" {
			prefix += a.Key + "."
		}
		for _, ga := range v.Group() {
			kv = appendAttr(kv, prefix, ga)
		}
		return kv
	}
	return append(kv, prefix+a.Key, v.Any())
}

func zerologLevel(l slog.Level) zerolog.Level {
	switch {
	case l >= slog.LevelError:
		return zerolog.ErrorLevel
	case l >= slog.LevelWarn:
		return zerolog.WarnLevel
	case l >= slog.LevelInfo:
		return zerolog.InfoLevel
	default:
		return zerolog.DebugLevel
	}
}
