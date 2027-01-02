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

// failedClears are the two ways a clear gets no answer: the forced logout fails,
// or the login after it does. The reader holds the lost session in both.
func failedClears() map[string]*fakeOps {
	noAnswer := errors.New("no answer")
	return map[string]*fakeOps{
		"forced logout": {holderIP: "127.0.0.1", holderOwn: true, forceErr: noAnswer},
		"second login":  {holderIP: "127.0.0.1", holderOwn: true, stuck: true, reloginErr: noAnswer},
	}
}

// One slow reply does not block the recovery for the full wait: the next forced
// logout comes after 1 minute, and not on each retry before that.
func TestOwnClearThatFailsIsTriedAgainAfterAMinute(t *testing.T) {
	for name, f := range failedClears() {
		t.Run(name, func(t *testing.T) {
			a, _ := ownRig(f)
			if _, err := a.GetStatus(context.Background()); err == nil || !f.forced {
				t.Fatalf("err %v, forced %v; want a forced logout and an error", err, f.forced)
			}

			f.forced = false
			a.ownCleared = a.ownCleared.Add(-50 * time.Second) // 50 s go by
			_, err := a.GetStatus(context.Background())
			wantBusy(t, err, "127.0.0.1")
			if f.forced {
				t.Fatal("a second forced logout inside 1 minute")
			}

			a.ownCleared = a.ownCleared.Add(-10 * time.Second)
			f.forceErr, f.reloginErr, f.stuck = nil, nil, false
			if _, err := a.GetStatus(context.Background()); err != nil || !f.forced {
				t.Fatalf("after 1 minute: err %v, forced %v; want a clear and a session", err, f.forced)
			}
		})
	}
}

// The reader refused the login, so the status shows the lockout, also when the
// clear then gets no answer.
func TestOwnClearThatFailsShowsTheLockout(t *testing.T) {
	for name, f := range failedClears() {
		t.Run(name, func(t *testing.T) {
			a, _ := ownRig(f)
			if _, err := a.GetStatus(context.Background()); err == nil {
				t.Fatal("want an error")
			}
			if heldBy, locked := a.SessionLock(); !locked || heldBy != "127.0.0.1" {
				t.Errorf("SessionLock = %q, %v; want locked, held by 127.0.0.1", heldBy, locked)
			}
		})
	}
}

// The short wait is for a clear that failed. One that succeeded and did not help
// keeps the full wait.
func TestOwnClearThatDoesNotHelpKeepsTheFullWait(t *testing.T) {
	f := &fakeOps{holderIP: "127.0.0.1", holderOwn: true, stuck: true}
	a, _ := ownRig(f)
	_, err := a.GetStatus(context.Background())
	wantBusy(t, err, "127.0.0.1")

	f.forced = false
	a.ownCleared = a.ownCleared.Add(-4 * time.Minute)
	_, err = a.GetStatus(context.Background())
	wantBusy(t, err, "127.0.0.1")
	if f.forced {
		t.Fatal("a second forced logout after 4 minutes")
	}
}

// Every forced logout that does not help starts the full wait, an operator's
// too: the daemon does not force one more 30 s after it.
func TestOperatorForceThatDoesNotHelpStartsTheFullWait(t *testing.T) {
	f := &fakeOps{holderIP: "127.0.0.1", holderOwn: true, stuck: true, forceErr: errors.New("no answer")}
	a, _ := ownRig(f)
	if _, err := a.GetStatus(context.Background()); err == nil || !f.forced {
		t.Fatalf("err %v, forced %v; want a forced logout and an error", err, f.forced)
	}

	f.forced, f.forceErr = false, nil
	a.ownCleared = a.ownCleared.Add(-30 * time.Second) // 30 s go by
	_, err := a.GetOperProfile(context.Background(), true)
	wantBusy(t, err, "127.0.0.1")
	if !f.forced {
		t.Fatal("the operator's force did not force a logout")
	}

	f.forced = false
	a.ownCleared = a.ownCleared.Add(-30 * time.Second)
	_, err = a.GetStatus(context.Background())
	wantBusy(t, err, "127.0.0.1")
	if f.forced {
		t.Fatal("an automatic forced logout 30 s after the operator's")
	}
}

// A person can log in between the forced logout and the login after it. The
// status then shows the person's address, not the lost session's.
func TestLockoutShowsWhoTookTheSlotAfterTheClear(t *testing.T) {
	f := &fakeOps{holderIP: "127.0.0.1", holderOwn: true, nextHolder: "192.168.50.203"}
	a, _ := ownRig(f)
	_, err := a.GetStatus(context.Background())
	wantBusy(t, err, "192.168.50.203")
	if heldBy, locked := a.SessionLock(); !locked || heldBy != "192.168.50.203" {
		t.Errorf("SessionLock = %q, %v; want locked, held by 192.168.50.203", heldBy, locked)
	}
}
