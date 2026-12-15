package readerd

import (
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// After a rotation the daemon restarts onto the new login. That start is on
// probation: it must answer an rpc through the broker (the self-test, or any
// cloud request) within the switch timeout, or the old login goes back and
// the daemon restarts again. Answering proves more than connecting does: a
// login with no read on the rpc topic still connects, and its subscription
// is still granted, but no request ever arrives.

// DefaultCredentialSwitchTimeout is how long a new login has to answer an rpc.
const DefaultCredentialSwitchTimeout = 60 * time.Second

func (d *Daemon) credentialSwitchTimeout() time.Duration {
	if d.cfg.CredentialSwitchTimeout > 0 {
		return d.cfg.CredentialSwitchTimeout
	}
	return DefaultCredentialSwitchTimeout
}

// startCredentialProbation runs once, before the daemon connects. It reports
// the last rotation, and puts a rotation saved before this start on probation.
func (d *Daemon) startCredentialProbation() {
	if d.rot == nil {
		return
	}
	if last, err := d.rot.store.Last(); err != nil {
		d.log.Error().Err(err).Msg("cannot read the last credential rotation")
	} else if last != nil {
		d.statusMu.Lock()
		d.credInfo = last
		d.statusMu.Unlock()
	}

	p, err := d.rot.store.Pending()
	if err != nil {
		d.log.Error().Err(err).Msg("cannot read the pending credential rotation; leaving it for an operator, no rollback is possible")
		return
	}
	if p == nil {
		return
	}
	log := d.log.With().Str("from", p.From.Username).Str("to", p.To).Logger()

	if d.currentLogin() == p.From {
		// Stopped after keeping the old login aside, before the new one was
		// saved: still on the old login, so there is nothing to confirm.
		if err := d.rot.store.ClearPending(); err != nil {
			log.Error().Err(err).Msg("clear pending rotation failed")
		}
		log.Warn().Msg("credential rotation did not complete; still on the old login")
		d.setCredentialInfo(readerrpc.CredentialInfo{Username: p.To, State: readerrpc.CredentialStateRolledBack,
			At: d.now().UTC().Format(time.RFC3339), Error: "the new login was not saved before the daemon stopped"})
		return
	}

	wait := d.credentialSwitchTimeout()
	d.statusMu.Lock()
	d.credProb = p
	d.credInfo = &readerrpc.CredentialInfo{Username: p.To, State: readerrpc.CredentialStatePending, At: p.At.UTC().Format(time.RFC3339)}
	d.statusMu.Unlock()
	log.Warn().Dur("timeout", wait).Msg("on the new broker login; it must answer an rpc or the old one goes back")
	d.after(wait, d.credentialTimedOut)
}

// credentialOnProbation reports whether this start must still confirm a new login.
func (d *Daemon) credentialOnProbation() bool {
	d.statusMu.Lock()
	defer d.statusMu.Unlock()
	return d.credProb != nil
}

// takeProbation ends the probation and returns it; nil when it had already
// ended. Whoever takes it, the confirmation or the timeout, acts alone.
func (d *Daemon) takeProbation() *credential.Pending {
	d.statusMu.Lock()
	defer d.statusMu.Unlock()
	p := d.credProb
	d.credProb = nil
	return p
}

// confirmCredential is called when an rpc was answered: the new login works.
func (d *Daemon) confirmCredential() {
	p := d.takeProbation()
	if p == nil {
		return
	}
	to := p.To
	if err := d.rot.store.ClearPending(); err != nil {
		d.log.Error().Err(err).Msg("clear pending rotation failed")
	}
	d.log.Info().Str("username", to).Msg("new broker login confirmed: answered an rpc through the broker")
	d.setCredentialInfo(readerrpc.CredentialInfo{Username: to, State: readerrpc.CredentialStateConfirmed, At: d.now().UTC().Format(time.RFC3339)})
}

// credentialTimedOut puts the old login back and restarts onto it.
func (d *Daemon) credentialTimedOut() {
	p := d.takeProbation()
	if p == nil {
		return
	}
	to := p.To
	log := d.log.With().Str("from", p.From.Username).Str("to", to).Logger()
	if err := d.rot.writer.WriteCredential(p.From); err != nil {
		// Keep the old login aside: the next start is on probation again and
		// retries the rollback.
		log.Error().Err(err).Msg("could not put the old broker login back; restarting to try again")
		d.after(d.powerDelay, d.rot.restart)
		return
	}
	if err := d.rot.store.ClearPending(); err != nil {
		log.Error().Err(err).Msg("clear pending rotation failed")
	}
	log.Error().Dur("timeout", d.credentialSwitchTimeout()).Msg("new broker login answered no rpc in time; old login restored, restarting onto it")
	d.setCredentialInfo(readerrpc.CredentialInfo{Username: to, State: readerrpc.CredentialStateRolledBack,
		At: d.now().UTC().Format(time.RFC3339), Error: "no rpc answered on the new login within " + d.credentialSwitchTimeout().String()})
	d.after(d.powerDelay, d.rot.restart)
}
