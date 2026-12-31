package cs463

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// The reader's reply decides whose session it is: only the daemon's own user at
// the reader itself is a session the daemon lost.
func TestLogin_OwnLostSession(t *testing.T) {
	cases := []struct {
		user, ip string
		own      bool
	}{
		{"trakrf", "127.0.0.1", true},
		{"trakrf", "0:0:0:0:0:0:0:1", true},
		{"trakrf", "192.168.50.203", false}, // a person at a workstation, as the daemon's user
		{"root", "127.0.0.1", false},        // another user on the reader
		{"trakrf", "", false},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<?xml version="1.0"?><CSL><Command>login</Command><Error alreadyLoginIP="` + c.ip +
				`" alreadyLoginUser="` + c.user + `" code="-10" msg="Error: Multiple login not allowed!"/></CSL>`))
		}))
		session, holder, err := New(srv.URL, "trakrf", "pw", 0).Login(context.Background())
		srv.Close()
		if err != nil || session != "" || holder != (Holder{IP: c.ip, Own: c.own}) {
			t.Errorf("%s at %q: session %q, holder %+v, err %v; want own=%v", c.user, c.ip, session, holder, err, c.own)
		}
	}
}

func ownRig(f *fakeOps) (*Adapter, *bytes.Buffer) {
	var buf bytes.Buffer
	log := zerolog.New(&buf)
	f.profiles = []Profile{profile("TrakRF", "1,2", map[int]float64{1: 30})}
	return NewAdapter(f, AdapterConfig{AntennaCount: 4, EventID: "E", Logger: &log}), &buf
}

func wantBusy(t *testing.T, err error, heldBy string) {
	t.Helper()
	var be *readerrpc.BusyError
	if !errors.As(err, &be) || be.HeldBy != heldBy {
		t.Fatalf("err = %v, want busy, held by %s", err, heldBy)
	}
}

// A login that timed out on the daemon's side leaves a session that nobody can
// log out. The next login clears it, with no operator and no force flag.
func TestOwnLostSessionIsClearedOnTheNextLogin(t *testing.T) {
	f := &fakeOps{holderIP: "127.0.0.1", holderOwn: true}
	a, buf := ownRig(f)

	if _, err := a.GetStatus(context.Background()); err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if !f.forced {
		t.Fatal("the lost session was not cleared")
	}
	if out := buf.String(); !strings.Contains(out, `"level":"warn"`) || !strings.Contains(out, `"own_lost_session":true`) {
		t.Errorf("want a warn line that says why, got %q", out)
	}
	if heldBy, locked := a.SessionLock(); locked {
		t.Errorf("locked out (held by %s) after a good login", heldBy)
	}

	// A good login ends the wait: the next lost session is cleared at once.
	f.holderIP, f.forced = "127.0.0.1", false
	if _, err := a.GetStatus(context.Background()); err != nil || !f.forced {
		t.Fatalf("second lost session: err %v, forced %v; want a clear and a session", err, f.forced)
	}
}

// The reconcile and the heartbeat step log in through the same place, so a lost
// session does not hold them back after a daemon restart.
func TestReconcileClearsAnOwnLostSession(t *testing.T) {
	steps := map[string]func(*Adapter) error{
		"Reconcile":          func(a *Adapter) error { return a.Reconcile(context.Background()) },
		"ReconcileHeartbeat": func(a *Adapter) error { return a.ReconcileHeartbeat(context.Background()) },
	}
	for name, step := range steps {
		f := newMatchingFake(2)
		f.holderIP, f.holderOwn = "127.0.0.1", true
		a := &Adapter{cfg: AdapterConfig{AntennaCount: 2}, rec: f, ops: f}
		if err := step(a); err != nil || !f.forced {
			t.Errorf("%s: err %v, forced %v; want a clear and no error", name, err, f.forced)
		}
	}
}

// A person logged in as the daemon's user is not logged out. The status shows
// the lockout until the next good login.
func TestAPersonsSessionIsNotClearedAndShows(t *testing.T) {
	f := &fakeOps{holderIP: "192.168.50.203"}
	a, _ := ownRig(f)

	_, err := a.GetStatus(context.Background())
	wantBusy(t, err, "192.168.50.203")
	if f.forced {
		t.Fatal("a person's session was logged out")
	}
	if heldBy, locked := a.SessionLock(); !locked || heldBy != "192.168.50.203" {
		t.Errorf("SessionLock = %q, %v; want locked, held by the person", heldBy, locked)
	}

	f.holderIP = "" // the person logs out
	if _, err := a.GetStatus(context.Background()); err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if _, locked := a.SessionLock(); locked {
		t.Error("still locked out after a good login")
	}
}

// A forced logout ends every session, so one that does not help is not repeated
// on each retry.
func TestOwnClearThatDoesNotHelpWaits(t *testing.T) {
	f := &fakeOps{holderIP: "127.0.0.1", holderOwn: true, stuck: true}
	a, _ := ownRig(f)

	_, err := a.GetStatus(context.Background())
	wantBusy(t, err, "127.0.0.1")
	if !f.forced {
		t.Fatal("the first login did not try to clear the lost session")
	}
	if heldBy, locked := a.SessionLock(); !locked || heldBy != "127.0.0.1" {
		t.Errorf("SessionLock = %q, %v; want locked, held by 127.0.0.1", heldBy, locked)
	}

	f.forced = false
	_, err = a.GetStatus(context.Background())
	wantBusy(t, err, "127.0.0.1")
	if f.forced {
		t.Fatal("a second forced logout inside the wait")
	}

	a.ownCleared = time.Now().Add(-ownClearEvery)
	f.stuck = false
	if _, err := a.GetStatus(context.Background()); err != nil || !f.forced {
		t.Fatalf("after the wait: err %v, forced %v; want a clear and a session", err, f.forced)
	}
}
