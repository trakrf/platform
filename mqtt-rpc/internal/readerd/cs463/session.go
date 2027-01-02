package cs463

import (
	"context"
	"fmt"
	"time"
)

// ownClearEvery is the least time between two forced logouts for a session the
// daemon lost, while they do not give a session. A forced logout ends a person's
// session too, so it must not repeat on every retry.
const ownClearEvery = 5 * time.Minute

// ownClearRetry is that time when the forced logout, or the login after it, gave
// an error. One more can free the reader, so the wait is short.
const ownClearRetry = time.Minute

// refused keeps the holder for the status and returns the busy error.
func (a *Adapter) refused(h Holder) error {
	a.lockedOut.Store(&h.IP)
	return busyErr(h.IP)
}

// SessionLock reports whether the reader refused the daemon's last login, and
// the address that held the session.
func (a *Adapter) SessionLock() (heldBy string, locked bool) {
	if p := a.lockedOut.Load(); p != nil {
		return *p, true
	}
	return "", false
}

// login opens an /API session. It is the one place the daemon logs in. On a held
// session it returns a *readerrpc.BusyError, except in three cases, where it
// forces a logout and logs in once more:
//   - force is set: an operator confirmed it.
//   - The daemon has the inventory event stopped: whoever took the slot would
//     otherwise keep the reader silent until they log out.
//   - The session is one the daemon lost (Holder.Own). Nobody holds its id, so
//     nobody logs it out, and it does not expire.
func (a *Adapter) login(ctx context.Context, force bool) (string, error) {
	session, holder, err := a.ops.Login(ctx)
	if err != nil {
		return "", err
	}
	if session == "" {
		// Stored now: the forced logout below can fail, and the status must still
		// show the lockout.
		busy := a.refused(holder)
		own := holder.Own && time.Since(a.ownCleared) >= a.ownWait
		if !force && !a.disarmed && !own {
			return "", busy
		}
		if own {
			// The short wait, until the reader answers that the clear did not help.
			a.ownCleared, a.ownWait = time.Now(), ownClearRetry
		}
		// forceLogout is not per-user: it ends ALL reader sessions, a person in the
		// vendor UI included. So it is never silent. Waiting out the session timeout
		// instead does not fit the 10 s RPC budget, so it is not attempted.
		a.log.Warn().Str("held_by", holder.IP).Bool("force", force).Bool("reads_stopped", a.disarmed).Bool("own_lost_session", own).Msg("reader session held; forcing logout of all reader sessions (vendor UI included)")
		if err := a.ops.ForceLogout(ctx); err != nil {
			return "", fmt.Errorf("cs463: force logout: %w", err)
		}
		session, holder, err = a.ops.Login(ctx)
		if err != nil {
			return "", err
		}
		if session == "" {
			// For every forced logout: a refused force, or one with the reads stopped,
			// also holds back the automatic clear of a lost session.
			a.ownCleared, a.ownWait = time.Now(), ownClearEvery
			return "", a.refused(holder)
		}
	}
	a.ownCleared, a.ownWait = time.Time{}, 0
	a.lockedOut.Store(nil)
	return session, nil
}
