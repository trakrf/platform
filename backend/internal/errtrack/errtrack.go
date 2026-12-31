// Package errtrack reports errors the backend recovers from or turns into 5xx
// responses to Sentry, and keeps a repeating error from using up the event
// quota.
//
// Every function here is a no-op when Sentry is not initialised (no client on
// the hub), so callers need no "is Sentry on" check.
package errtrack

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/go-chi/chi/v5"
)

// keyTag names the event tag that, when set, is the repeat-limit key. Events
// without it are keyed by their exception or message text.
const keyTag = "dedupe_key"

// maxKeys bounds the limiter's memory. Past it, expired keys are pruned, and
// if the map is still full the event is dropped: a burst of distinct errors
// must not grow the map, or slow every send, without limit.
const maxKeys = 1000

// Limiter drops an event whose key was already sent within the window. It is
// per process: each pod keeps its own budget.
type Limiter struct {
	window time.Duration
	now    func() time.Time

	mu   sync.Mutex
	last map[string]time.Time
}

// NewLimiter returns a limiter that sends each key at most once per window.
func NewLimiter(window time.Duration, now func() time.Time) *Limiter {
	return &Limiter{window: window, now: now, last: make(map[string]time.Time)}
}

// Allow reports whether an event with this key should be sent now, and if so
// starts a new window for it.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if at, ok := l.last[key]; ok && now.Sub(at) < l.window {
		return false
	}
	if len(l.last) >= maxKeys {
		for k, at := range l.last {
			if now.Sub(at) >= l.window {
				delete(l.last, k)
			}
		}
		if len(l.last) >= maxKeys {
			return false
		}
	}
	l.last[key] = now
	return true
}

// BeforeSend is a sentry.ClientOptions.BeforeSend hook that applies the
// limiter to every error event, whichever code path captured it, and strips
// request data from it first.
func (l *Limiter) BeforeSend(event *sentry.Event, _ *sentry.EventHint) *sentry.Event {
	scrubRequest(event)
	if !l.Allow(eventKey(event)) {
		return nil
	}
	delete(event.Tags, keyTag)
	return event
}

// scrubRequest drops the parts of the request that sentryhttp attaches to
// every event and the SDK does not filter: the body (login passwords, payload
// values) and the query string (tokens). The SDK already strips auth and
// cookie headers. Method, URL path and the remaining headers stay, so an event
// still says which request failed.
func scrubRequest(event *sentry.Event) {
	if event.Request == nil {
		return
	}
	event.Request.Data = ""
	event.Request.QueryString = ""
	event.Request.Cookies = ""
	kept := make(map[string]string, len(keptHeaders))
	for name, value := range event.Request.Headers {
		if keptHeaders[http.CanonicalHeaderKey(name)] {
			kept[name] = value
		}
	}
	event.Request.Headers = kept
}

// keptHeaders is an allowlist: any other header, such as Cloudflare's
// Cf-Connecting-Ip with the user's address, never leaves.
var keptHeaders = map[string]bool{
	"User-Agent":   true,
	"Content-Type": true,
	"Host":         true,
}

// eventKey is the repeat key. Without a keyTag it is the error text plus the
// newest frame of the event's stack: Go's runtime and Sentry frames are already
// dropped from it, so for a panic that frame is where the panic happened. That
// keeps one frequent nil dereference from hiding a different one elsewhere.
func eventKey(event *sentry.Event) string {
	if k := event.Tags[keyTag]; k != "" {
		return k
	}
	if n := len(event.Exception); n > 0 {
		e := event.Exception[n-1]
		return e.Type + ": " + e.Value + newestFrame(e.Stacktrace)
	}
	if len(event.Threads) > 0 {
		return event.Message + newestFrame(event.Threads[0].Stacktrace)
	}
	return event.Message
}

func newestFrame(st *sentry.Stacktrace) string {
	if st == nil || len(st.Frames) == 0 {
		return ""
	}
	f := st.Frames[len(st.Frames)-1] // Sentry orders frames oldest first
	return fmt.Sprintf(" @ %s.%s:%d", f.Module, f.Function, f.Lineno)
}

// panicOrigin names the function and line that panicked, as seen from inside
// the deferred recover that called CapturePanic: the first frame below
// runtime.gopanic that is not itself part of the runtime (sigpanic, panicmem).
func panicOrigin() string {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	seenPanic := false
	for {
		f, more := frames.Next()
		if f.Function == "runtime.gopanic" {
			seenPanic = true
		} else if seenPanic && !strings.HasPrefix(f.Function, "runtime.") {
			return fmt.Sprintf(" @ %s:%d", f.Function, f.Line)
		}
		if !more {
			return ""
		}
	}
}

// CapturePanic reports a value recovered from a panic. site names the recover
// block (for example "ingest.subscriber") and, with the value, forms the
// repeat key. tags are added to the event but not to the key. A nil value is
// ignored, so a deferred call can pass recover() straight through.
func CapturePanic(ctx context.Context, site string, recovered any, tags map[string]string) {
	if recovered == nil {
		return
	}
	hub := hubFor(ctx)
	if hub.Client() == nil {
		return
	}
	origin := panicOrigin()
	hub.WithScope(func(scope *sentry.Scope) {
		scope.SetTag("site", site)
		scope.SetTags(tags)
		scope.SetTag(keyTag, site+": "+fmt.Sprint(recovered)+origin)
		hub.RecoverWithContext(ctx, recovered)
	})
}

// CaptureServerError reports a 5xx response. The repeat key is the method,
// route pattern and error type, so one failing route is one event per window
// whatever ids are in its path.
//
// The event carries no error detail: a 5xx cause is often err.Error() text
// with row values, device addresses and the like, which the client never
// sees and a third party should not either. The request id tag leads to the
// full cause in our own logs.
//
// Only requests that carry a Sentry hub are reported. sentryhttp puts one on
// every request it wraps, and the outer panic recovery sits outside it: the
// 500 that recovery writes is for a panic sentryhttp has already sent.
func CaptureServerError(r *http.Request, status int, errType, requestID string) {
	hub := sentry.GetHubFromContext(r.Context())
	if hub == nil || hub.Client() == nil {
		return
	}
	route := r.Method + " " + routePattern(r)
	hub.WithScope(func(scope *sentry.Scope) {
		scope.SetTag("http.status", strconv.Itoa(status))
		scope.SetTag("route", route)
		scope.SetTag("error_type", errType)
		if requestID != "" {
			scope.SetTag("request_id", requestID)
		}
		scope.SetTag(keyTag, fmt.Sprintf("%d %s %s", status, errType, route))
		scope.SetLevel(sentry.LevelError)
		hub.CaptureMessage(fmt.Sprintf("HTTP %d %s on %s", status, errType, route))
	})
}

func routePattern(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if p := rc.RoutePattern(); p != "" {
			return p
		}
	}
	// Never the raw path: its ids would make every request a new key.
	return "(unrouted)"
}

// hubFor returns the request's hub when ctx has one, else a clone of the
// global hub, so concurrent callers never share a scope stack.
func hubFor(ctx context.Context) *sentry.Hub {
	if ctx != nil {
		if hub := sentry.GetHubFromContext(ctx); hub != nil {
			return hub
		}
	}
	return sentry.CurrentHub().Clone()
}
