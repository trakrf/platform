package readerd

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"reflect"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// HealthPolicy sets the monitor's timings and limits.
type HealthPolicy struct {
	// Interval is how often /API is probed.
	Interval time.Duration
	// WedgeAfter is how long /API must stay unhealthy before the reader counts
	// as wedged. It is also the wait after each recovery action. A boot takes
	// about 3 min to serve (TLS entropy stall, then the GlassFish deploy), so
	// it must be longer than that.
	WedgeAfter time.Duration
	// MaxAutoReboots caps automatic reboots until the API is healthy again for
	// ResetAfter.
	MaxAutoReboots int
	ResetAfter     time.Duration
	// ReconcileRetry spaces reconcile attempts that fail while /API is healthy.
	ReconcileRetry time.Duration
	// AutoRecover enables the recovery actions. Off, the monitor only reports.
	AutoRecover bool
}

// DefaultHealthPolicy is the production policy.
func DefaultHealthPolicy() HealthPolicy {
	return HealthPolicy{
		Interval:       30 * time.Second,
		WedgeAfter:     6 * time.Minute,
		MaxAutoReboots: 2,
		ResetAfter:     time.Hour,
		ReconcileRetry: 5 * time.Minute,
		AutoRecover:    true,
	}
}

// faultMemory is how long an antenna has to stay clean before a new fault counts
// as its first.
const faultMemory = 10 * time.Minute

const (
	probeTimeout      = 10 * time.Second
	reconcileTimeout  = 30 * time.Second
	appRestartTimeout = 2 * time.Minute
	// outageProbes is how many failed probes in a row make an outage that needs
	// the reconcile (and its inventory re-arm) once /API is back. One failed
	// probe is a blip, not a reason to pause inventory.
	outageProbes = 2
)

// rebootCounter is the persisted automatic-reboot count (RebootStore).
type rebootCounter interface {
	Count() (int, error)
	Record(at time.Time) error
	Reset() error
}

// MonitorDeps are the monitor's collaborators.
type MonitorDeps struct {
	// Probe returns a readerrpc.API* state and a reason.
	Probe func(ctx context.Context) (state, detail string)
	// Reconcile applies the golden config; nil means reconcile is off.
	Reconcile func(ctx context.Context) error
	// Heartbeat sets the reader's heartbeat after each successful Reconcile and
	// is retried by itself, so its failure never re-runs the reconcile (and its
	// inventory re-arm). nil means there is none.
	Heartbeat func(ctx context.Context) error
	Host      Host
	Store     rebootCounter
	// Episode keeps the unhealthy window and its recovery step across a daemon
	// restart. nil keeps them in this process only.
	Episode *EpisodeStore
	// Publish receives the health whenever it changes.
	Publish func(readerrpc.Health)
	// GoingDown claims the going-down state for an automatic reboot and
	// announces it. false means an operator's reboot or shutdown holds it, and
	// the monitor does not reboot.
	GoingDown func(reason string) bool
	// AbortGoingDown releases the monitor's claim when the reboot did not
	// happen, so a reader that stayed up is not announced as offline.
	AbortGoingDown func(reason string)
	// CloudServer returns the golden CloudServer fault ("" when clean), re-run
	// every tick so an operator's fix, or a firmware update reverting one,
	// shows without a daemon restart. nil checks nothing.
	CloudServer func() string
	// Antennas returns the antennas the reader has shut off and the ones running
	// lowered. It is called every tick /API is healthy and the config is not
	// pending. RecoverAntennas tries the faulted ones again, given how many checks,
	// this one included, tried each of them (see faultMemory). nil turns either off.
	Antennas func(ctx context.Context) ([]readerrpc.AntennaFault, []readerrpc.PowerReduction, error)
	// FaultRecovery turns on the setting that keeps the good antennas reading
	// beside a faulted one. It runs after each reconcile, until it succeeds.
	FaultRecovery   func(ctx context.Context) error
	RecoverAntennas func(ctx context.Context, polls map[int]int) ([]readerrpc.PowerReduction, error)
	Log             *zerolog.Logger
	Now             func() time.Time
}

// Monitor probes the reader API and drives the golden-config reconcile and the
// wedge recovery from what it finds. Tick is called from one goroutine (Run);
// Health is safe from any.
//
// It recovers in steps, once per episode. The first step restarts the vendor
// app. If /API is still unhealthy a further WedgeAfter later, the second step
// is a clean reboot, capped by MaxAutoReboots. Past the cap the daemon stays up
// and reports auto_reboots_exhausted for a person to decide.
type Monitor struct {
	policy HealthPolicy
	deps   MonitorDeps
	log    zerolog.Logger

	mu sync.Mutex
	h  readerrpc.Health // guarded by mu; what Health returns

	// Owned by Tick.
	published     *readerrpc.Health
	badSince      time.Time // start of the current unhealthy window; zero while healthy
	goodSince     time.Time // start of the current healthy run; zero while unhealthy
	failures      int       // consecutive unhealthy probes
	step          string    // last recovery action this episode
	needReconcile bool
	lastReconcile time.Time
	needHeartbeat bool
	lastHeartbeat time.Time
	needRecovery  bool
	lastRecovery  time.Time
	recoveryErr   string      // why the last FaultRecovery failed
	antennaErrs   int         // consecutive antenna checks that failed
	faultPolls    map[int]int // checks that tried each faulted antenna
	lastFault     map[int]time.Time
	recoverFailed time.Time // when RecoverAntennas last failed; zero after it worked
	recoverErr    string    // why it did
}

// NewMonitor builds a monitor. It reads the persisted reboot count once so the
// first status already carries it.
func NewMonitor(p HealthPolicy, deps MonitorDeps) *Monitor {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	log := zerolog.Nop()
	if deps.Log != nil {
		log = *deps.Log
	}
	m := &Monitor{
		policy:        p,
		deps:          deps,
		log:           log.With().Str("component", "health").Logger(),
		needReconcile: deps.Reconcile != nil,
		faultPolls:    map[int]int{},
		lastFault:     map[int]time.Time{},
	}
	m.h = readerrpc.Health{API: readerrpc.APIUnknown, GoldenConfig: readerrpc.GoldenOff}
	if deps.Reconcile != nil {
		m.h.GoldenConfig = readerrpc.GoldenPending
	}
	if n, err := deps.Store.Count(); err == nil {
		m.h.AutoReboots = n
	}
	if deps.Episode != nil {
		// Go on with the episode an earlier process of this boot left open.
		// Nothing is done on it here: only an unhealthy probe acts.
		badFor, step, ok, err := deps.Episode.Load()
		if err != nil {
			m.log.Warn().Err(err).Msg("starting a new unhealthy window")
		}
		if ok {
			m.badSince, m.step = deps.Now().Add(-badFor), step
			m.h.Wedged, m.h.Recovery = step != "", step
			m.log.Info().Dur("unhealthy_for", badFor).Str("step", step).Msg("continuing the unhealthy window from before the daemon restart")
		}
	}
	return m
}

// Health returns the current reader-API health.
func (m *Monitor) Health() readerrpc.Health {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.h
}

// Run probes immediately, then every Interval, until ctx is done.
func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(m.policy.Interval)
	defer t.Stop()
	for {
		m.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick runs one probe and acts on it.
func (m *Monitor) Tick(ctx context.Context) {
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	state, detail := m.deps.Probe(pctx)
	cancel()
	if ctx.Err() != nil {
		// The daemon is stopping, and that cut the probe short. Its result says
		// nothing about /API, so it must not be saved or acted on.
		return
	}
	now := m.deps.Now()

	h := m.Health()
	if state != h.API {
		m.log.Info().Str("from", h.API).Str("to", state).Str("detail", detail).Msg("reader api health changed")
		h.API, h.Since = state, now.UTC().Format(time.RFC3339)
	}
	h.Detail = detail
	m.checkCloudServer(&h)

	switch state {
	case readerrpc.APIUnknown:
		// The adapter cannot probe; nothing to act on.
	case readerrpc.APIHealthy:
		m.healthy(ctx, now, &h)
		m.heartbeat(ctx, now)
		m.checkAntennas(ctx, &h)
	default:
		m.unhealthy(ctx, now, &h)
	}
	m.set(h)
}

// checkCloudServer refreshes h.CloudServerFault, logging only when it changes.
func (m *Monitor) checkCloudServer(h *readerrpc.Health) {
	if m.deps.CloudServer == nil {
		return
	}
	fault := m.deps.CloudServer()
	if fault == h.CloudServerFault {
		return
	}
	if fault == "" {
		m.log.Info().Str("was", h.CloudServerFault).Msg("golden cloudserver fault cleared")
	} else {
		m.log.Error().Str("fault", fault).Msg("golden cloudserver config fault")
	}
	h.CloudServerFault = fault
}

func (m *Monitor) healthy(ctx context.Context, now time.Time, h *readerrpc.Health) {
	if m.goodSince.IsZero() {
		if h.Wedged {
			m.log.Info().Str("after", m.step).Msg("reader api recovered")
		}
		m.goodSince = now
		// Before the reconcile, which can exit the daemon.
		if m.deps.Episode != nil {
			if err := m.deps.Episode.Clear(); err != nil {
				m.log.Error().Err(err).Msg("the unhealthy window is over, but its file stays")
			}
		}
	}
	m.badSince, m.failures, m.step = time.Time{}, 0, ""
	h.Wedged, h.Recovery, h.AutoRebootsExhausted = false, "", false

	if h.AutoReboots > 0 && now.Sub(m.goodSince) >= m.policy.ResetAfter {
		if err := m.deps.Store.Reset(); err != nil {
			m.log.Error().Err(err).Msg("reset the automatic-reboot count")
		} else {
			m.log.Info().Dur("healthy_for", now.Sub(m.goodSince)).Msg("automatic-reboot count reset")
			h.AutoReboots = 0
		}
	}

	if !m.needReconcile || m.deps.Reconcile == nil {
		return
	}
	if !m.lastReconcile.IsZero() && now.Sub(m.lastReconcile) < m.policy.ReconcileRetry {
		return
	}
	m.lastReconcile = now
	rctx, cancel := context.WithTimeout(ctx, reconcileTimeout)
	err := m.deps.Reconcile(rctx)
	cancel()
	if err != nil {
		m.log.Error().Err(err).Dur("retry_in", m.policy.ReconcileRetry).Msg("golden-config reconcile failed; will retry")
		return
	}
	m.needReconcile = false
	m.needHeartbeat, m.lastHeartbeat = m.deps.Heartbeat != nil, time.Time{}
	m.needRecovery, m.lastRecovery = m.deps.FaultRecovery != nil, time.Time{}
	h.GoldenConfig = readerrpc.GoldenApplied
	m.log.Info().Msg("golden-config reconcile complete")
}

// heartbeat runs the heartbeat step once the reconcile is done, and again on the
// retry interval until it succeeds. It does not change the golden-config status.
func (m *Monitor) heartbeat(ctx context.Context, now time.Time) {
	if !m.needHeartbeat || m.needReconcile {
		return
	}
	if !m.lastHeartbeat.IsZero() && now.Sub(m.lastHeartbeat) < m.policy.ReconcileRetry {
		return
	}
	m.lastHeartbeat = now
	hctx, cancel := context.WithTimeout(ctx, reconcileTimeout)
	err := m.deps.Heartbeat(hctx)
	cancel()
	if err != nil {
		m.log.Error().Err(err).Dur("retry_in", m.policy.ReconcileRetry).Msg("heartbeat not set on the reader; reads are unaffected; will retry")
		return
	}
	m.needHeartbeat = false
}

// checkAntennas refreshes the antenna faults and tries to recover them.
func (m *Monitor) checkAntennas(ctx context.Context, h *readerrpc.Health) {
	if m.deps.Antennas == nil {
		return
	}
	actx, cancel := context.WithTimeout(ctx, reconcileTimeout)
	defer cancel()
	faults, reduced, err := m.deps.Antennas(actx)
	if err != nil {
		// Someone else may hold the session for a moment; the last answer stands.
		if m.antennaErrs++; m.antennaErrs == 2 {
			m.log.Error().Err(err).Msg("cannot check the antennas for faults")
			h.AntennaCheckError = err.Error()
		}
		return
	}
	if len(faults) == 0 {
		m.recoverErr = ""
	}
	m.antennaErrs, h.AntennaCheckError = 0, cmp.Or(m.recoveryErr, m.recoverErr)
	if !reflect.DeepEqual(faults, h.AntennaFaults) {
		m.log.Warn().Interface("was", h.AntennaFaults).Interface("now", faults).Msg("antenna faults changed")
	}
	h.AntennaFaults, h.PowerReduced = faults, reduced
	// Only a try that happened counts: the second one lowers the power for good.
	now := m.deps.Now()
	for antenna, last := range m.lastFault {
		if now.Sub(last) >= faultMemory {
			delete(m.lastFault, antenna)
			delete(m.faultPolls, antenna)
		}
	}
	polls := maps.Clone(m.faultPolls)
	for _, f := range faults {
		m.lastFault[f.Antenna] = now
		polls[f.Antenna]++
	}
	if h.GoldenConfig == readerrpc.GoldenPending {
		return // the reconcile comes first, and starts the event itself
	}
	if m.faultRecovery(actx) {
		h.AntennaCheckError = m.recoveryErr
		return // it wrote the profile, which also tried the faulted antennas again
	}
	if len(faults) == 0 || !m.policy.AutoRecover || m.deps.RecoverAntennas == nil {
		return
	}
	if !m.recoverFailed.IsZero() && now.Sub(m.recoverFailed) < m.policy.ReconcileRetry {
		return
	}
	reduced, err = m.deps.RecoverAntennas(actx, polls)
	if err != nil {
		m.log.Error().Err(err).Msg("could not recover the faulted antenna; will retry")
		// A failed write paused the good antennas, so it waits. A busy reader was not touched.
		var busy *readerrpc.BusyError
		if !errors.As(err, &busy) {
			m.recoverFailed, m.recoverErr = now, err.Error()
			h.AntennaCheckError = m.recoverErr
		}
		return
	}
	m.faultPolls, m.recoverFailed, m.recoverErr = polls, time.Time{}, ""
	h.AntennaCheckError = m.recoveryErr
	h.PowerReduced = reduced
}

// faultRecovery runs the FaultRecovery step when it is due, and reports whether
// it did. Each try pauses reads, so a failed one waits for the retry interval.
func (m *Monitor) faultRecovery(ctx context.Context) bool {
	now := m.deps.Now()
	if !m.needRecovery || (!m.lastRecovery.IsZero() && now.Sub(m.lastRecovery) < m.policy.ReconcileRetry) {
		return false
	}
	m.lastRecovery = now
	if err := m.deps.FaultRecovery(ctx); err != nil {
		m.recoveryErr = err.Error()
		m.log.Error().Err(err).Dur("retry_in", m.policy.ReconcileRetry).Msg("antenna fault recovery not turned on; will retry")
		return true
	}
	m.needRecovery, m.recoveryErr = false, ""
	return true
}

func (m *Monitor) unhealthy(ctx context.Context, now time.Time, h *readerrpc.Health) {
	m.goodSince = time.Time{}
	m.failures++
	if m.failures >= outageProbes && m.deps.Reconcile != nil {
		m.needReconcile, m.lastReconcile = true, time.Time{}
		h.GoldenConfig = readerrpc.GoldenPending
	}
	if m.badSince.IsZero() {
		m.badSince = now
	}
	m.saveEpisode()
	if now.Sub(m.badSince) < m.policy.WedgeAfter {
		return
	}
	if !h.Wedged {
		m.log.Error().Str("api", h.API).Str("detail", h.Detail).Dur("for", now.Sub(m.badSince)).Msg("reader api wedged")
	}
	h.Wedged = true
	if !m.policy.AutoRecover {
		return
	}
	// Each action starts a fresh window, so the next step waits a full WedgeAfter.
	m.badSince = now
	if m.step == "" {
		m.restartApp(ctx, h)
		return
	}
	m.reboot(now, h)
}

// saveEpisode records the window and the step for the next daemon process. A
// save that fails costs only that: recovery in this process goes on.
func (m *Monitor) saveEpisode() {
	if m.deps.Episode == nil {
		return
	}
	if err := m.deps.Episode.Save(m.deps.Now().Sub(m.badSince), m.step); err != nil {
		m.log.Error().Err(err).Msg("a daemon restart will start a new unhealthy window")
	}
}

func (m *Monitor) restartApp(ctx context.Context, h *readerrpc.Health) {
	m.step = readerrpc.RecoveryAppRestart
	m.saveEpisode() // before the action: a daemon killed during it must not restart the app again
	h.Recovery = m.step
	m.set(*h) // report the wedge before a restart that can take a minute
	m.log.Warn().Msg("auto-recovery: restarting the reader app")
	actx, cancel := context.WithTimeout(ctx, appRestartTimeout)
	defer cancel()
	if err := m.deps.Host.RestartReaderApp(actx); err != nil {
		m.log.Error().Err(err).Msg("auto-recovery: reader app restart failed; a reboot follows if it stays wedged")
	}
}

func (m *Monitor) reboot(now time.Time, h *readerrpc.Health) {
	n, err := m.deps.Store.Count()
	if err != nil {
		// A count that cannot be read is a cap that cannot be enforced.
		m.exhausted(h, err)
		return
	}
	h.AutoReboots = n
	if n >= m.policy.MaxAutoReboots {
		m.exhausted(h, nil)
		return
	}
	// Claim before spending an automatic reboot: an operator's reboot or
	// shutdown already under way owns the going-down state.
	if m.deps.GoingDown != nil && !m.deps.GoingDown(readerrpc.StatusReasonAutoRecovery) {
		m.log.Warn().Msg("auto-recovery: an operator reboot or shutdown is under way; not rebooting")
		return
	}
	release := func() {
		if m.deps.AbortGoingDown != nil {
			m.deps.AbortGoingDown(readerrpc.StatusReasonAutoRecovery)
		}
	}
	if err := m.deps.Store.Record(now); err != nil {
		release()
		m.exhausted(h, err)
		return
	}
	m.step = readerrpc.RecoveryReboot
	m.saveEpisode() // before the action; it matters when systemd refuses the reboot and the reader stays up
	h.Recovery, h.AutoReboots = m.step, n+1
	m.set(*h)
	m.log.Warn().Int("auto_reboots", n+1).Int("max", m.policy.MaxAutoReboots).Msg("auto-recovery: rebooting the reader")
	if err := m.deps.Host.Reboot(); err != nil {
		m.log.Error().Err(err).Msg("auto-recovery: reboot failed; retrying after the next window")
		release()
	}
}

func (m *Monitor) exhausted(h *readerrpc.Health, err error) {
	if !h.AutoRebootsExhausted {
		ev := m.log.Error()
		if err != nil {
			ev = ev.Err(err)
		}
		ev.Int("auto_reboots", h.AutoReboots).Msg("auto-recovery: no automatic reboot left; staying up for a person to decide")
	}
	h.AutoRebootsExhausted = true
}

// set stores h and publishes it if it changed.
func (m *Monitor) set(h readerrpc.Health) {
	m.mu.Lock()
	m.h = h
	m.mu.Unlock()
	if m.published != nil && reflect.DeepEqual(*m.published, h) {
		return
	}
	m.published = &h
	if m.deps.Publish != nil {
		m.deps.Publish(h)
	}
}
