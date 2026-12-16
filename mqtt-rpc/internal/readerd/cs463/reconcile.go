package cs463

import (
	"context"
	"fmt"
)

// Reconcile converges the reader to the golden TrakRF mqtt-rpc entities and starts
// inventory. It runs in a single /API login window (all entity writes are /API,
// unlike the SetOperProfile servlet path): verify the pre-created CloudServer + Operation
// Profile exist, list-then-add-or-mod the four read-chain entities, re-arm the golden
// event, then set the heartbeat pair. A safe function-level defer Logout is fine here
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
	// The heartbeat comes last. A reader that refuses it (a web user without the
	// heartbeat right answers "No authorization access right!") must keep its reads
	// and not sit at golden_config pending, so that failure is logged, not returned.
	// Known limit: it is not tried again until the next reconcile (daemon start, or
	// after an outage), and the health status does not show it yet. The reconcile's
	// own deadline passing, or a cancellation, is not a refusal: it is returned, so the
	// caller retries. (One request timing out with the deadline still ahead is logged.)
	if _, err := reconcileHeartbeat(ctx, session, a.rec); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("cs463: reconcile heartbeat: %w", err)
		}
		a.log.Error().Err(err).Msg("heartbeat not set on the reader; reads are unaffected. The usual cause is the daemon's web user lacking the heartbeat right (the commissioning setup step grants HeartBeatNotification=3)")
	}
	return nil
}
