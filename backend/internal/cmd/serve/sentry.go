package serve

import (
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/errtrack"
)

// sentryRepeatWindow is how long an error with the same key is held back after
// it is sent, so one bad message type cannot use up the Sentry quota.
const sentryRepeatWindow = 10 * time.Minute

// initSentry turns on error reporting when dsn is set, and says so either way.
// An empty DSN once left reporting off for months without a trace in the logs.
func initSentry(log *zerolog.Logger, dsn, appEnv, release string) {
	if dsn == "" {
		log.Warn().Msg("Sentry disabled: SENTRY_DSN is not set, so errors are not reported")
		return
	}
	limiter := errtrack.NewLimiter(sentryRepeatWindow, time.Now)
	err := sentry.Init(sentry.ClientOptions{
		Dsn:              dsn,
		Environment:      appEnv,
		Release:          release,
		EnableTracing:    false,
		AttachStacktrace: true,
		BeforeSend:       limiter.BeforeSend,
	})
	if err != nil {
		log.Warn().Err(err).Msg("Sentry initialization failed")
		return
	}
	// Log() has no level, so the line survives prod's warn threshold.
	log.Log().Str("environment", appEnv).Msg("Sentry initialized")
}

// warnIfFrontendSentryOff says so at startup when the SPA will run without
// error reporting. Without this line an unset frontend DSN is silent.
func warnIfFrontendSentryOff(log *zerolog.Logger, dsn string) {
	if dsn == "" {
		log.Warn().Msg("Frontend Sentry disabled: FRONTEND_SENTRY_DSN is not set, so browser errors are not reported")
	}
}
