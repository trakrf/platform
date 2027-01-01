package readerd

import (
	"testing"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// A session lockout is in the status while it lasts, on a reader whose /API
// answers the probe: the probe does not log in, so nothing else shows it.
func TestSessionLockoutShowsInHealth(t *testing.T) {
	r := newRig(t, DefaultHealthPolicy(), false)
	heldBy, locked := "127.0.0.1", true
	r.m.deps.Session = func() (string, bool) { return heldBy, locked }

	r.run(H, time.Second)
	if h := r.last(); h.API != H || h.Session != readerrpc.SessionLockedOut || h.SessionHeldBy != "127.0.0.1" {
		t.Fatalf("health = %+v, want healthy and locked out, held by 127.0.0.1", h)
	}

	heldBy, locked = "", false
	r.run(H, time.Second)
	if h := r.last(); h.Session != "" || h.SessionHeldBy != "" {
		t.Fatalf("health = %+v, want no lockout after a good login", h)
	}
}
