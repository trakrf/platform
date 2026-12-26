package cs463

import (
	"context"
	"fmt"
)

// Reconcile converges the reader to the golden TrakRF mqtt-rpc entities and starts
// inventory. It runs in a single /API login window (all entity writes are /API,
// unlike the SetOperProfile servlet path): verify the pre-created CloudServer + Operation
// Profile exist, list-then-add-or-mod the four read-chain entities, then re-arm the
// golden event. The heartbeat pair is not set here: see ReconcileHeartbeat. A safe
// function-level defer Logout is fine here
// precisely because no servlet form login is taken inside this window (contrast
// SetOperProfile's three-phase dance).
//
// The event is re-armed UNCONDITIONALLY (not only when config changed) — a defensive
// measure, because the CS463 does not RELIABLY auto-start inventory: an event with
// enable=true in config sometimes publishes nothing until a disable→enable cycle kicks
// the inventory engine (operator-confirmed "faith cure"; a bare enable(true) is a
// no-op). A clean boot often does auto-start, but the daemon can't tell, so it arms on
// every startup to guarantee reads. Cost is one inventory cycle if reads were already
// flowing. (A future on-demand Reader.Reconcile RPC run against an already-reading
// reader should gate the re-arm on whether config changed, to avoid that blip.)
func (a *Adapter) Reconcile(ctx context.Context) error {
	unlock, err := a.lockSession(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := a.reconcile(ctx); err != nil {
		return err
	}
	// The golden event is what runs now, whatever was enabled at startup.
	a.cfg.EventID, a.disarmed = NameEvent, false
	a.needRecovery = true // done by the next antenna check, which retries it
	return nil
}

func (a *Adapter) reconcile(ctx context.Context) error {
	if a.rec == nil {
		return fmt.Errorf("cs463: reconcile not supported by these reader ops")
	}
	// Ensure our Operation Profile exists (create-if-absent with an antenna-1 default)
	// (a.ops is always set by NewAdapter alongside a.rec.)
	// in its own session dance before the entity reconcile.
	if err := a.ensureProfile(ctx); err != nil {
		return err
	}

	session, holderIP, err := a.rec.Login(ctx)
	if err != nil {
		return err
	}
	if session == "" {
		return busyErr(holderIP)
	}
	defer func() { _ = a.rec.Logout(ctx, session) }()

	if err := verifyServer(ctx, session, a.rec); err != nil {
		return err
	}
	if _, err := reconcileGolden(ctx, session, a.rec, a.cfg.AntennaCount); err != nil {
		return err
	}
	// Always re-arm: start (or restart) inventory on the golden event.
	if err := a.rec.EnableEvent(ctx, session, NameEvent, false); err != nil {
		return fmt.Errorf("cs463: reconcile re-arm disable: %w", err)
	}
	if err := a.rec.EnableEvent(ctx, session, NameEvent, true); err != nil {
		return fmt.Errorf("cs463: reconcile re-arm enable: %w", err)
	}
	return nil
}

// ReconcileHeartbeat sets the heartbeat's format and the heartbeat. It is its own
// step, in its own /API login and on its own deadline, run after Reconcile has
// succeeded: a slow or failing heartbeat must never fail the reconcile, because a
// retried reconcile re-arms the event and so stops and restarts inventory on a
// reader whose read config is already right.
//
// A reader that refuses the heartbeat (a web user without the heartbeat right
// answers "No authorization access right!") is logged and returns nil: a retry
// cannot grant the right, and the health status does not show it yet. A busy
// session, or the deadline passing or a cancellation, is returned, so the caller
// retries this step alone. (One request timing out with the deadline still ahead
// is logged.)
func (a *Adapter) ReconcileHeartbeat(ctx context.Context) error {
	if a.rec == nil {
		return fmt.Errorf("cs463: reconcile not supported by these reader ops")
	}
	unlock, err := a.lockSession(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	session, holderIP, err := a.rec.Login(ctx)
	if err != nil {
		return err
	}
	if session == "" {
		return busyErr(holderIP)
	}
	defer func() { _ = a.rec.Logout(ctx, session) }()

	if _, err := reconcileHeartbeat(ctx, session, a.rec); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("cs463: reconcile heartbeat: %w", err)
		}
		a.log.Error().Err(err).Msg("heartbeat not set on the reader; reads are unaffected. The usual cause is the daemon's web user lacking the heartbeat right (the commissioning setup step grants HeartBeatNotification=3)")
	}
	return nil
}
