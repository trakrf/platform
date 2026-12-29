// Package errtracktest records the Sentry events a test triggers.
package errtracktest

import (
	"testing"

	"github.com/getsentry/sentry-go"
)

// Record binds a client with a recording transport to the global hub for the
// rest of the test, and unbinds it afterwards. Tests that use it must not run
// in parallel with other tests that report to Sentry.
func Record(t *testing.T) *sentry.MockTransport {
	t.Helper()
	transport := &sentry.MockTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:              "https://public@example.invalid/1",
		Transport:        transport,
		AttachStacktrace: true,
	})
	if err != nil {
		t.Fatalf("sentry client: %v", err)
	}
	sentry.CurrentHub().BindClient(client)
	t.Cleanup(func() { sentry.CurrentHub().BindClient(nil) })
	return transport
}
