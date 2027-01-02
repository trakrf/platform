package readerd

import (
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// After a rotation the daemon restarts onto the new login. That start is on
// probation: within the switch timeout it must answer an rpc through the
// broker (the self-test, or any cloud request) and see the reader's own app
// publish on the reads topic, or the old login goes back and the daemon
// restarts again. Answering proves more than connecting does: a login with no
// read on the rpc topic still connects, and its subscription is still
// granted, but no request ever arrives. The publish proves the half the
// daemon cannot do itself: a login that may not write reads is dropped by the
// broker without an error, and the reader's app logs every publish as sent.
// A tag read counts, and so does the app's MQTT heartbeat, which makes a
// message when no tag is in range. A reader with neither cannot rotate.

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
		// Stopped after keeping the old login aside, and still on the old
		// login: there is nothing to confirm. But the reader's app may still
		// hold the save of the new login and complete it later, so the old
		// login is saved again before it is forgotten. Not on the start path:
		// one try takes as long as the app takes to answer. Another rotation is
		// refused until it is done, so the status shows this one from now on.
		d.setCredentialInfo(readerrpc.CredentialInfo{Username: p.To, State: readerrpc.CredentialStatePending,
			At: p.At.UTC().Format(time.RFC3339), Error: notSavedStuck})
		log.Warn().Msg("credential rotation did not complete; saving the old login again")
		d.after(d.powerDelay, func() { d.restoreAtStart(p) })
		return
	}

	if u := d.currentLogin().Username; u != p.To {
		// Someone changed the entry since: proving this login says nothing
		// about p.To, and putting p.From back would undo their change.
		d.changedOutside(p, u)
		return
	}

	wait := d.credentialSwitchTimeout()
	d.statusMu.Lock()
	d.credProb = p
	d.credInfo = &readerrpc.CredentialInfo{Username: p.To, State: readerrpc.CredentialStatePending, At: p.At.UTC().Format(time.RFC3339)}
	d.statusMu.Unlock()
	log.Warn().Dur("timeout", wait).Msg("on the new broker login; it must answer an rpc and the reader must publish on it, or the old one goes back")
	d.after(wait, d.credentialTimedOut)
}

// changedOutside ends a rotation whose reader is on neither of its logins but
// on the one of username on, and leaves that login in place.
func (d *Daemon) changedOutside(p *credential.Pending, on string) {
	log := d.log.With().Str("from", p.From.Username).Str("to", p.To).Logger()
	if err := d.rot.store.ClearPending(); err != nil {
		log.Error().Err(err).Msg("clear pending rotation failed")
	}
	log.Warn().Str("on", on).Msg("the reader is on neither login of the pending rotation; leaving it there")
	d.setCredentialInfo(readerrpc.CredentialInfo{Username: p.To, State: readerrpc.CredentialStateRolledBack,
		At: d.now().UTC().Format(time.RFC3339), Error: "the reader's login was changed outside the rotation"})
}

// credentialOnProbation reports whether this start must still confirm a new login.
func (d *Daemon) credentialOnProbation() bool {
	d.statusMu.Lock()
	defer d.statusMu.Unlock()
	return d.credProb != nil
}

// takeProbation ends the probation and returns it, with what it was still
// waiting for; nil when it had already ended. Whoever takes it, the
// confirmation or the timeout, acts alone. With onlyIfProven it is taken only
// once both proofs are in.
func (d *Daemon) takeProbation(onlyIfProven bool) (p *credential.Pending, missing string) {
	d.statusMu.Lock()
	defer d.statusMu.Unlock()
	switch {
	case !d.credAnswered:
		missing = "no rpc answered on the new login"
	case !d.credPublished:
		missing = "the reader published nothing on the new login (it may lack write on the reads topic; with no tag in range the reader's MQTT heartbeat must be on)"
	}
	if d.credProb == nil || (onlyIfProven && missing != "") {
		return nil, missing
	}
	p = d.credProb
	d.credProb = nil
	return p, missing
}

// credentialAnswered is called when an rpc was answered on this login.
func (d *Daemon) credentialAnswered() {
	d.statusMu.Lock()
	d.credAnswered = true
	d.statusMu.Unlock()
	d.confirmCredential()
}

// vendorPublished is called when a message from the reader's own app arrived
// on the reads topic.
func (d *Daemon) vendorPublished() {
	d.statusMu.Lock()
	d.credPublished = true
	d.statusMu.Unlock()
	d.confirmCredential()
}

// confirmCredential ends the probation once both proofs are in: the new
// login works for the daemon and for the reader's app.
func (d *Daemon) confirmCredential() {
	if p, _ := d.takeProbation(true); p != nil {
		d.credentialConfirmed(p)
	}
}

// credentialConfirmed records a proven login. p is the probation its caller took.
func (d *Daemon) credentialConfirmed(p *credential.Pending) {
	if d.client != nil {
		d.client.Unsubscribe(d.cfg.Broker.ReadsTopic) // the reads were only evidence
	}
	to := p.To
	if err := d.rot.store.ClearPending(); err != nil {
		d.log.Error().Err(err).Msg("clear pending rotation failed")
	}
	d.log.Info().Str("username", to).Msg("new broker login confirmed: answered an rpc through the broker, and the reader published on it")
	d.setCredentialInfo(readerrpc.CredentialInfo{Username: to, State: readerrpc.CredentialStateConfirmed, At: d.now().UTC().Format(time.RFC3339)})
}

// maxStartWaits bounds how often the timeout is put off for a reader that is
// still starting: with the default timeout, about five minutes on top of the
// first one, against a boot of about two. A reader whose API keeps flapping
// is then judged anyway, so a login that does not work cannot stay for good.
const maxStartWaits = 5

// readerStillStarting returns how much longer the probation must wait because
// the reader's own app has not been up for a full switch timeout; zero when
// the timeout may be judged. After a boot the daemon runs about a minute
// before the app serves its API, and until then the app can neither publish
// nor take the old login back. A daemon with no health monitor never waits.
func (d *Daemon) readerStillStarting() time.Duration {
	wait := d.credentialSwitchTimeout()
	d.statusMu.Lock()
	defer d.statusMu.Unlock()
	if d.credProb == nil || d.health == nil || d.credStartWaits >= maxStartWaits {
		return 0
	}
	if !d.apiHealthySince.IsZero() {
		// Both times are this process's own: the reader's clock is stepped
		// from its factory date after a power cut, in just this window.
		up := d.now().Sub(d.apiHealthySince)
		if up >= wait {
			return 0
		}
		wait -= up
	}
	d.credStartWaits++
	return wait
}

// credentialTimedOut judges the probation: the old login goes back unless both
// proofs are in.
func (d *Daemon) credentialTimedOut() {
	if wait := d.readerStillStarting(); wait > 0 {
		d.log.Warn().Dur("wait", wait).Msg("new broker login not proven yet, but the reader's app has not been up for a full timeout; waiting")
		d.after(wait, d.credentialTimedOut)
		return
	}
	p, missing := d.takeProbation(false)
	if p == nil {
		return
	}
	if missing == "" {
		d.credentialConfirmed(p) // the last proof landed as the timer fired
		return
	}
	if d.client != nil {
		// Judged: a later read proves nothing, and rollBack can go on for long.
		d.client.Unsubscribe(d.cfg.Broker.ReadsTopic)
	}
	d.rollBack(p, missing, true)
}

// rollBack puts the old login back and restarts onto it. p is the probation
// its caller took, and missing the proof that did not come. timedOut says the
// caller waited the switch timeout for that proof; a save that failed waited
// for nothing, and its texts name no time limit.
//
// If the old login cannot be saved, it tries again from this process, one
// switch timeout later, for as long as it takes. It does not restart to try
// again: the write fails while the reader's app is down, and a restart then
// would start the health monitor's wedge timer from zero each time, or leave
// the app stopped halfway through the monitor's restart of it. The old login
// stays kept aside meanwhile, which also refuses another rotation.
func (d *Daemon) rollBack(p *credential.Pending, missing string, timedOut bool) {
	to := p.To
	log := d.log.With().Str("from", p.From.Username).Str("to", to).Logger()
	stuck := missing + "; the old login could not be put back yet, the reader keeps trying"
	if !d.restoreOldLogin(p, stuck, func() { d.rollBack(p, missing, timedOut) }) {
		return
	}
	// Before the pending record goes: from here to the restart no update may start.
	d.claimGoingDown(rotationClaim)
	if err := d.rot.store.ClearPending(); err != nil {
		log.Error().Err(err).Msg("clear pending rotation failed")
	}
	if timedOut {
		log.Error().Dur("timeout", d.credentialSwitchTimeout()).Str("missing", missing).Msg("new broker login not proven in time; old login restored, restarting onto it")
		missing += " within " + d.credentialSwitchTimeout().String()
	} else {
		log.Error().Msg("new broker login could not be saved cleanly; old login restored, restarting onto it")
	}
	d.setCredentialInfo(readerrpc.CredentialInfo{Username: to, State: readerrpc.CredentialStateRolledBack,
		At: d.now().UTC().Format(time.RFC3339), Error: missing})
	d.after(d.powerDelay, d.rot.restart)
}

// restoreOldLogin saves the old login and reports whether it is in place. If
// it is not, the status says stuck and again runs one switch timeout later.
func (d *Daemon) restoreOldLogin(p *credential.Pending, stuck string, again func()) bool {
	err := d.rot.writer.RestoreCredential(p.From)
	if err == nil {
		return true
	}
	wait := d.credentialSwitchTimeout()
	d.log.Error().Err(err).Str("from", p.From.Username).Str("to", p.To).Dur("retry_in", wait).Msg("could not put the old broker login back; will try again")
	d.statusMu.Lock()
	told := d.credInfo != nil && d.credInfo.Error == stuck
	d.statusMu.Unlock()
	if !told { // once: each call saves the state and publishes the status
		d.setCredentialInfo(readerrpc.CredentialInfo{Username: p.To, State: readerrpc.CredentialStatePending,
			At: p.At.UTC().Format(time.RFC3339), Error: stuck})
	}
	d.after(wait, again)
	return false
}

// The status texts of restoreAtStart. The reader is on the old login, so "not
// put back" would be false in the second one.
const (
	notSaved      = "the new login was not saved before the daemon stopped"
	notSavedStuck = notSaved + "; the old login is not confirmed yet, the reader keeps trying"
)

// restoreAtStart ends a rotation that the daemon stopped in the middle of,
// found at start with the daemon still on the old login. The kept-aside login
// goes only after the old one is saved again: the app answers that save after
// any save of the new login that it still held.
//
// It does not restart as rollBack does. The daemon is on the old login
// already, and if the kept-aside login could not be cleared, each start would
// save and restart again without end.
func (d *Daemon) restoreAtStart(p *credential.Pending) {
	// Before each try: an operator may have set another login since the last
	// one, and p.From must not go over it. An entry that cannot be read, or has
	// no username, shows no such login, so the save goes on.
	//
	// Known limit: in a rotation that keeps the username, a password set by hand
	// looks like the new login and is replaced. To tell them apart, the pending
	// record would have to hold the new password, and it does not.
	got, err := d.rot.writer.CurrentCredential()
	if err == nil && got.Username != "" && got != p.From && got.Username != p.To {
		d.changedOutside(p, got.Username)
		return
	}
	if !d.restoreOldLogin(p, notSavedStuck, func() { d.restoreAtStart(p) }) {
		return
	}
	log := d.log.With().Str("from", p.From.Username).Str("to", p.To).Logger()
	if err := d.rot.store.ClearPending(); err != nil {
		log.Error().Err(err).Msg("clear pending rotation failed")
	}
	log.Warn().Msg("credential rotation did not complete; the old login is saved again")
	d.setCredentialInfo(readerrpc.CredentialInfo{Username: p.To, State: readerrpc.CredentialStateRolledBack,
		At: d.now().UTC().Format(time.RFC3339), Error: notSaved})
}
