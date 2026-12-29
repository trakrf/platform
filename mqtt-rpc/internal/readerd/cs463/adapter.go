package cs463

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// readerOps is the minimal slice of CS463 reader operations the adapter drives.
// *Client satisfies it; tests inject a fake. Keeping it small keeps the adapter
// testable without an HTTP round-trip.
type readerOps interface {
	Login(ctx context.Context) (session, holderIP string, err error)
	Logout(ctx context.Context, session string) error
	ForceLogout(ctx context.Context) error
	GetActiveProfile(ctx context.Context, session string) (Profile, error)
	GetProfile(ctx context.Context, session, id string) (Profile, error)
	GetReaderError(ctx context.Context, session string) ([]readerrpc.AntennaFault, error)
	ListEvent(ctx context.Context, session string) (map[string]EntityRow, error)
	ListTriggeringLogic(ctx context.Context, session string) (map[string]EntityRow, error)
	ModEvent(ctx context.Context, session string, p url.Values) error
	LoginServlet(ctx context.Context) error
	LogoutServlet(ctx context.Context) error
	SetProfilePower(ctx context.Context, profileID string, ports, enabledPorts []int, powers map[int]float64, profileFields map[string]string) error
	CreateProfile(ctx context.Context, session, profileID string, antennaPort int, txPowerDBm float64) error
	EnableEvent(ctx context.Context, session, eventID string, enable bool) error
	DirectIOOutput(ctx context.Context, port int, on bool) error
}

// AdapterConfig holds the static facts the adapter needs about this reader.
type AdapterConfig struct {
	// Pinned is READERD_RECONCILE=false: the daemon does not turn on settings of its
	// own in the operation profile.
	Pinned bool
	// AntennaCount is the highest antenna port number (4 on both models: a
	// CS203X's two antennas are ports 3 and 4).
	AntennaCount int
	// FirstAntenna is the lowest port the reader has: 3 on a CS203X. Zero means 1.
	FirstAntenna int
	// DefaultAntenna is the one port a newly created profile arms. Zero means 1,
	// the CS463's first port; a CS203X has no port 1 and reads on 4.
	DefaultAntenna int
	// EventID is the reader event bound to the active operation profile; it is
	// re-armed (disable then enable) after every profile write so inventory
	// resumes on the new configuration.
	EventID string
	// PowerStatePath keeps which antennas were lowered. Empty keeps it in memory.
	PowerStatePath string
	// ProfileFile is the vendor's own file of saved profiles (see activeProfile).
	ProfileFile string
	// Logger receives operator-relevant warnings (e.g. a forced logout). Nil
	// discards them.
	Logger *zerolog.Logger
	// GPO is the kernel path to the outputs, below the vendor app (see gpo.go).
	// Every OFF goes through it as well as /API. Nil means /API only.
	GPO GPOLines
	// DefaultOn is the on-time of a Gpo.Set ON that names no pulse. Zero means
	// readerrpc.GpoDefaultOn; anything above readerrpc.GpoMaxOn is cut to it.
	DefaultOn time.Duration
}

// reconcileOps is the slice of reader operations the golden-config reconcile needs:
// the entity list/add/mod surface plus the session lifecycle and event re-arm. The
// transport *Client satisfies it; the adapter holds it separately from readerOps so
// SetOperProfile's fake does not have to implement the whole entity surface.
type reconcileOps interface {
	entityOps
	Login(ctx context.Context) (session, holderIP string, err error)
	Logout(ctx context.Context, session string) error
	EnableEvent(ctx context.Context, session, eventID string, enable bool) error
}

var _ reconcileOps = (*Client)(nil)

// Adapter implements readerd.Adapter for the CSL CS463 by mapping the neutral
// readerrpc contract onto the reader's HTTP/servlet operations.
type Adapter struct {
	ops readerOps
	rec reconcileOps // set when ops also satisfies reconcileOps (the real *Client)
	cfg AdapterConfig
	log zerolog.Logger

	// sessionMu: see lockSession. It also guards the fields below it and
	// cfg.EventID.
	sessionMu  sync.Mutex
	disarmed   bool // the inventory event was stopped and not yet started again
	stopUnsure bool // a stop failed, so it may still land (see currentProfile)
	reduced    []readerrpc.PowerReduction

	// gpoPortsMu guards ONLY the gpoPorts map's lookup/lazy-create step — it is
	// never held across a reader HTTP call. Each port gets its OWN portGPO
	// (and its own mutex), so a slow or hung reader call driving one GPO port
	// can never block Gpo.Set on any OTHER port. See gpoPort and GpoSet.
	gpoPortsMu sync.Mutex
	gpoPorts   map[int]*portGPO

	gpo GPOLines // nil: no path below the vendor app
	// gpoClosed is set by the final OutputsOff (daemon stop). Every later ON
	// is refused, so an RPC still in flight cannot re-energise an output the
	// stop sweep just turned off.
	gpoClosed atomic.Bool
	// defaultOn is the resolved on-time for an ON with no pulse (see GpoSet).
	defaultOn time.Duration
	// afterFunc arms release timers; time.AfterFunc outside tests.
	afterFunc func(time.Duration, func()) *time.Timer
}

// Compile-time assertion: the transport Client satisfies readerOps. (That
// *Adapter satisfies readerd.Adapter is asserted in package readerd, where the
// daemon consumes it — asserting it here would import readerd and create a cycle
// once the daemon imports this package.)
var _ readerOps = (*Client)(nil)

// NewAdapter builds a CS463 adapter over the given reader operations. When ops also
// satisfies reconcileOps (the real *Client does), the adapter can run the golden
// config reconcile; SetOperProfile-only fakes that do not are simply not reconcilable.
func NewAdapter(ops readerOps, cfg AdapterConfig) *Adapter {
	a := &Adapter{ops: ops, cfg: cfg, log: zerolog.Nop(), gpoPorts: make(map[int]*portGPO), gpo: cfg.GPO,
		defaultOn: cfg.DefaultOn, afterFunc: time.AfterFunc}
	if cfg.Logger != nil {
		a.log = *cfg.Logger
	}
	if a.defaultOn <= 0 {
		a.defaultOn = readerrpc.GpoDefaultOn
	}
	if a.defaultOn > readerrpc.GpoMaxOn {
		a.log.Warn().Dur("configured", a.defaultOn).Dur("cap", readerrpc.GpoMaxOn).Msg("gpo default on-time above the cap; using the cap")
		a.defaultOn = readerrpc.GpoMaxOn
	}
	if r, ok := ops.(reconcileOps); ok {
		a.rec = r
	}
	a.loadReduced()
	return a
}

// ports are the antenna ports the reader has, in order.
func (a *Adapter) ports() []int {
	var out []int
	for p := max(a.cfg.FirstAntenna, 1); p <= a.cfg.AntennaCount; p++ {
		out = append(out, p)
	}
	return out
}

// ensureProfile creates the golden Operation Profile if it is absent, with a default
// antenna-1-only @ DefaultProfileTxPowerDBm config (and dwell=golden on every slot).
// If the profile already exists it is LEFT UNTOUCHED — the operator owns its antenna/
// TX-power tuning via Reader.SetOperProfile; the daemon never clobbers it. Creation
// needs the servlet to actually enable the antenna (setOperProfile can't on this
// firmware), so this runs its own /API-then-servlet session sequence (each released
// before the next, per the single-session lock).
func (a *Adapter) ensureProfile(ctx context.Context) error {
	// Phase A (/API): does our profile already exist?
	session, holderIP, err := a.ops.Login(ctx)
	if err != nil {
		return err
	}
	if session == "" {
		return busyErr(holderIP)
	}
	profiles, err := a.rec.ListProfileIDs(ctx, session)
	if err != nil {
		_ = a.ops.Logout(ctx, session)
		return fmt.Errorf("cs463: list profiles: %w", err)
	}
	if profiles[NameProfile] {
		_ = a.ops.Logout(ctx, session) // exists — hands off (operator owns tuning)
		return nil
	}
	port := a.cfg.DefaultAntenna
	if port == 0 {
		port = 1
	}
	if err := a.ops.CreateProfile(ctx, session, NameProfile, port, DefaultProfileTxPowerDBm); err != nil {
		_ = a.ops.Logout(ctx, session)
		return fmt.Errorf("cs463: create profile: %w", err)
	}
	_ = a.ops.Logout(ctx, session) // release /API before the servlet login

	// Phase B (servlet): actually enable the antenna (setOperProfile cannot).
	if err := a.ops.LoginServlet(ctx); err != nil {
		_ = a.ops.LogoutServlet(ctx)
		return fmt.Errorf("cs463: servlet login for profile: %w", err)
	}
	err = a.ops.SetProfilePower(ctx, NameProfile, a.ports(),
		[]int{port}, map[int]float64{port: DefaultProfileTxPowerDBm}, map[string]string{})
	_ = a.ops.LogoutServlet(ctx)
	if err != nil {
		return fmt.Errorf("cs463: enable antenna %d on profile: %w", port, err)
	}
	return nil
}

// GetCapabilities reports the static CS463 control surface. No reader round-trip.
func (a *Adapter) GetCapabilities(ctx context.Context) (readerrpc.Capabilities, error) {
	return readerrpc.Capabilities{
		ContractVersion: readerrpc.ContractVersion,
		ReaderModel:     "csl_cs463",
		Antennas:        a.cfg.AntennaCount,
		TxPower: readerrpc.TxPowerCap{
			MinDBm:     MinPowerDBm,
			MaxDBm:     MaxPowerDBm,
			PerAntenna: true,
		},
		Supports: []string{
			readerrpc.MethodGetCapabilities,
			readerrpc.MethodGetOperProfile,
			readerrpc.MethodSetOperProfile,
			readerrpc.MethodGetStatus,
			readerrpc.MethodGpoSet,
		},
		// Reader.Reboot and Reader.Shutdown run on the host, not the reader API;
		// the daemon advertises them (readerd.Daemon.SetHost).
		Unsupported: []string{
			readerrpc.MethodScanStart,
			readerrpc.MethodScanStop,
		},
	}, nil
}

// GetOperProfile reads the active profile and the golden event/trigger entities,
// mapping per-antenna enablement + power and the read-only golden knobs into the
// neutral config. force force-logs-out a held single session first.
func (a *Adapter) GetOperProfile(ctx context.Context, force bool) (readerrpc.ReaderConfig, error) {
	unlock, err := a.lockSession(ctx)
	if err != nil {
		return readerrpc.ReaderConfig{}, err
	}
	defer unlock()
	session, err := a.login(ctx, force)
	if err != nil {
		return readerrpc.ReaderConfig{}, err
	}
	defer func() { _ = a.ops.Logout(ctx, session) }()

	prof, err := a.currentProfile(ctx, session)
	if err != nil {
		return readerrpc.ReaderConfig{}, err
	}
	// With reconfigure on, the running profile leaves a faulted antenna out, so the
	// saved one says which are on. A wrong answer here does not stay a wrong answer:
	// a settings panel sends back what it read.
	if prof.Attrs["reconfigAntennaPortError"] == "true" {
		running := enabledSet(prof)
		listed, err := a.ops.GetReaderError(ctx, session)
		if err != nil || slices.ContainsFunc(listed, func(f readerrpc.AntennaFault) bool { return f.Antenna != 0 && !running[f.Antenna] }) {
			saved, err := a.savedPorts(prof.ID)
			if err != nil {
				return readerrpc.ReaderConfig{}, fmt.Errorf("cs463: cannot tell which antennas are on: %w", err)
			}
			prof.Attrs = cloneAttrs(prof.Attrs)
			prof.Attrs["antenna_port"] = joinPorts(sortedEnabledPorts(saved))
		}
	}

	cfg := readerrpc.ReaderConfig{Antennas: antennaConfigs(prof, a.cfg.AntennaCount)}
	if dwell, ok := firstDwellMs(prof.Attrs, a.ports()); ok {
		cfg.DwellMs = &dwell
	}
	if events, err := a.ops.ListEvent(ctx, session); err == nil {
		if row, ok := events[NameEvent]; ok {
			if v, ok := atoiOK(row["duplicateEliminationWindow"]); ok {
				cfg.DedupWindowMs = &v
			}
			if raw := row["antennaDifferentiation"]; raw != "" {
				b := strings.EqualFold(raw, "true")
				cfg.AntennaDifferentiation = &b
			}
		}
	}
	if logics, err := a.ops.ListTriggeringLogic(ctx, session); err == nil {
		if row, ok := logics[NameTrigger]; ok {
			if v, ok := atoiOK(row["logic"]); ok {
				cfg.RSSIGateDBm = &v
			}
		}
	}
	return cfg, nil
}

// SetOperProfile applies a (partial) reader config: per-antenna enablement +
// power and reader-wide dwell via the servlet RMW; the event read-timing knobs
// dedup/antDiff via modEvent. A nil/empty field is left unchanged. It returns
// pending_reload (effective next inventory cycle). force force-logs-out a held
// single session first.
//
// The CS463 permits only ONE login per user at a time; the /API session_id and the
// web-UI cookie session both consume that slot, so phases are strictly sequenced
// and each releases its session before the next opens one. Do NOT hold the /API
// session across the Phase B form login.
func (a *Adapter) SetOperProfile(ctx context.Context, cfg readerrpc.ReaderConfig, force bool) (readerrpc.SetConfigResult, error) {
	for _, ac := range cfg.Antennas {
		if ac.Enabled && (ac.PowerDBm < MinPowerDBm || ac.PowerDBm > MaxPowerDBm) {
			return readerrpc.SetConfigResult{}, fmt.Errorf(
				"cs463: tx power %.1f dBm for antenna %d out of range [%.1f, %.1f]",
				ac.PowerDBm, ac.Antenna, MinPowerDBm, MaxPowerDBm)
		}
	}
	if len(cfg.Antennas) == 0 && cfg.DwellMs == nil && cfg.DedupWindowMs == nil && cfg.AntennaDifferentiation == nil {
		return readerrpc.SetConfigResult{}, fmt.Errorf("cs463: SetOperProfile: nothing to set")
	}
	unlock, err := a.lockSession(ctx)
	if err != nil {
		return readerrpc.SetConfigResult{}, err
	}
	// Alarm commands queue behind this RPC, so it answers at its deadline. Cleaning up
	// after a hung vendor app takes longer, and keeps the session lock until it is done.
	type result struct {
		res readerrpc.SetConfigResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer unlock()
		res, err := a.setOperProfile(ctx, cfg, force)
		done <- result{res, err}
	}()
	select {
	case r := <-done:
		return r.res, r.err
	case <-ctx.Done():
		return readerrpc.SetConfigResult{}, fmt.Errorf("cs463: the reader did not finish the change in time; read the settings back: %w", ctx.Err())
	}
}

func (a *Adapter) setOperProfile(ctx context.Context, cfg readerrpc.ReaderConfig, force bool) (readerrpc.SetConfigResult, error) {
	if cfg.DwellMs != nil && *cfg.DwellMs <= 0 {
		return readerrpc.SetConfigResult{}, fmt.Errorf("cs463: dwell_ms must be > 0")
	}
	if cfg.DedupWindowMs != nil && *cfg.DedupWindowMs <= 0 {
		return readerrpc.SetConfigResult{}, fmt.Errorf("cs463: dedup_window_ms must be > 0")
	}

	// An empty cfg writes the profile back as it is, with the daemon's own settings
	// turned on (see turnOnFaultRecovery).
	needEvent := cfg.DedupWindowMs != nil || cfg.AntennaDifferentiation != nil
	needProfile := len(cfg.Antennas) > 0 || cfg.DwellMs != nil || !needEvent

	var enabledPorts []int
	var powers map[int]float64
	var profileID string
	defer func() {
		if a.disarmed {
			a.rearm(ctx)
		}
	}()

	if needProfile {
		// --- Phase A: stop the event, read the profile via /API, release the slot. ---
		// Stopped first: a write beside a faulted antenna does not stick, and the
		// running profile leaves that antenna out (see antenna.go).
		session, err := a.login(ctx, force)
		if err != nil {
			return readerrpc.SetConfigResult{}, err
		}
		prof, err := a.currentProfile(ctx, session)
		if err == nil {
			err = a.stopEvent(ctx, session)
		}
		if err == nil {
			prof, err = a.ops.GetProfile(ctx, session, prof.ID)
		}
		_ = a.ops.Logout(ctx, session)
		if err != nil {
			return readerrpc.SetConfigResult{}, err
		}
		profileID = prof.ID

		// Merge requested enablement + power over the reader's current profile.
		enabled := make(map[int]bool)
		for _, p := range parseAntennaPorts(prof.Attrs["antenna_port"]) {
			enabled[p] = true
		}
		powers = make(map[int]float64, a.cfg.AntennaCount)
		for port, pw := range prof.Powers {
			powers[port] = pw
		}
		for _, ac := range cfg.Antennas {
			enabled[ac.Antenna] = ac.Enabled
			powers[ac.Antenna] = ac.PowerDBm
		}
		enabledPorts = sortedEnabledPorts(enabled)

		// Dwell is applied uniformly to all ports via the servlet's profileFields
		// (SetProfilePower sources dwell from dwellTime{port}); clone so we don't
		// mutate the read profile.
		fields := cloneAttrs(prof.Attrs)
		if saved, err := a.savedProfile(prof.ID); err == nil {
			saved.keep(fields)
		} else {
			a.log.Warn().Err(err).Msg("cannot read the reader's saved profile; tag filters on it, if any, are cleared by this change")
		}
		if cfg.DwellMs != nil {
			for port := 1; port <= a.cfg.AntennaCount; port++ {
				fields["dwellTime"+strconv.Itoa(port)] = strconv.Itoa(*cfg.DwellMs)
			}
		}

		// --- Phase B: write via the web servlet (cookie auth), then release. ---
		if err := a.ops.LoginServlet(ctx); err != nil {
			_ = a.ops.LogoutServlet(ctx) // it may have logged in before it failed
			return readerrpc.SetConfigResult{}, fmt.Errorf("cs463: servlet form login: %w", err)
		}
		if err := a.ops.SetProfilePower(ctx, prof.ID, a.ports(), enabledPorts, powers, fields); err != nil {
			_ = a.ops.LogoutServlet(ctx)
			return readerrpc.SetConfigResult{}, err
		}
		_ = a.ops.LogoutServlet(ctx)
	}

	// --- Phase C (/API): verify profile write, push event knobs, re-arm. ---
	session, err := a.login(ctx, force)
	if err != nil {
		return readerrpc.SetConfigResult{}, err
	}
	if needProfile {
		after, err := a.ops.GetProfile(ctx, session, profileID)
		if err != nil {
			_ = a.ops.Logout(ctx, session)
			return readerrpc.SetConfigResult{}, fmt.Errorf("cs463: verify re-read: %w", err)
		}
		gotPorts := parseAntennaPorts(after.Attrs["antenna_port"])
		if !sameInts(gotPorts, enabledPorts) {
			_ = a.ops.Logout(ctx, session)
			return readerrpc.SetConfigResult{}, fmt.Errorf(
				"cs463: antenna enablement not applied (wanted %v, reader has %v) — refusing to report success",
				enabledPorts, gotPorts)
		}
		// The ports can land while the power does not. Compared the way
		// it was sent, at one decimal place: a CS463 stores exactly what the servlet
		// was given (16.25 reads back as 16.2), so a finer request is not a failure.
		oneDecimal := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
		for _, port := range enabledPorts {
			if want, sent := powers[port]; sent && oneDecimal(after.Powers[port]) != oneDecimal(want) {
				_ = a.ops.Logout(ctx, session)
				return readerrpc.SetConfigResult{}, fmt.Errorf(
					"cs463: antenna %d power not applied (wanted %.1f dBm, reader has %.1f) — refusing to report success",
					port, want, after.Powers[port])
			}
		}
		// Only when it is the point of the write: an operator's change stands without it.
		if len(cfg.Antennas) == 0 && cfg.DwellMs == nil && !faultRecoveryOn(after) {
			_ = a.ops.Logout(ctx, session)
			return readerrpc.SetConfigResult{}, errors.New("cs463: the reader did not store the fault recovery setting")
		}
	}
	if needEvent {
		// modEvent re-writes the golden event with the customer's dedup/antDiff
		// overrides (other event fields stay golden — the daemon owns the event
		// identity). The golden reconcile no longer re-asserts these two fields, so
		// the edit survives a daemon restart (TRA-1002 coexistence).
		p := goldenEventParams()
		if cfg.DedupWindowMs != nil {
			p.Set("duplicateEliminationWindow", strconv.Itoa(*cfg.DedupWindowMs))
		}
		if cfg.AntennaDifferentiation != nil {
			p.Set("antennaDifferentiation", strconv.FormatBool(*cfg.AntennaDifferentiation))
		}
		// It is written with enable=true, which can leave it armed but silent. From
		// here only a stop and a start will do, also when this change fails.
		a.disarmed = true
		if err := a.ops.ModEvent(ctx, session, p); err != nil {
			_ = a.ops.Logout(ctx, session)
			return readerrpc.SetConfigResult{}, fmt.Errorf("cs463: write event knobs: %w", err)
		}
	}
	// Re-arm the inventory event so changes take effect on the next cycle.
	if needEvent {
		err = a.cycleEvent(ctx, session)
	} else if err = a.ops.EnableEvent(ctx, session, a.cfg.EventID, true); err == nil {
		a.disarmed = false // Phase A stopped it
	}
	_ = a.ops.Logout(ctx, session)
	if err != nil {
		return readerrpc.SetConfigResult{}, fmt.Errorf("cs463: re-arm: %w", err)
	}

	if len(a.reduced) > 0 && len(cfg.Antennas) > 0 && profileID == NameProfile {
		for _, ac := range cfg.Antennas {
			for _, r := range a.reduced {
				// The same power sent back is a settings panel saving what it read, or
				// the daemon's own step.
				if r.Antenna == ac.Antenna && (!ac.Enabled || ac.PowerDBm != r.AppliedDBm) {
					a.reduced = withoutAntenna(a.reduced, ac.Antenna)
				}
			}
		}
		a.saveReduced()
	}
	return readerrpc.SetConfigResult{
		Applied:     readerrpc.AppliedPendingReload,
		EffectiveAt: "next_inventory_cycle",
	}, nil
}

// GetStatus reports liveness and whether the reader is driving any antenna: one
// is enabled, and the reader has not shut it off (see antenna.go).
func (a *Adapter) GetStatus(ctx context.Context) (readerrpc.Status, error) {
	unlock, err := a.lockSession(ctx)
	if err != nil {
		return readerrpc.Status{}, err
	}
	defer unlock()
	session, holderIP, err := a.ops.Login(ctx)
	if err != nil {
		return readerrpc.Status{}, err
	}
	if session == "" {
		return readerrpc.Status{}, busyErr(holderIP)
	}
	defer func() { _ = a.ops.Logout(ctx, session) }()

	prof, faults, err := a.activeProfile(ctx, session)
	if err != nil {
		return readerrpc.Status{}, err
	}
	a.syncReduced(prof)
	return readerrpc.Status{
		Online:        true,
		Reading:       canRead(prof, faults),
		ActiveProfile: prof.ID,
		AntennaFaults: faults,
		PowerReduced:  a.reduced,
	}, nil
}

// --- helpers --------------------------------------------------------------

// WithSession runs f with the session held, for a caller that uses the reader's
// session outside the adapter: the login rotation's save. It waits for the lock
// (see lockSession), because it runs on a goroutine of its own.
func (a *Adapter) WithSession(f func() error) error {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	return f()
}

func busyErr(holderIP string) error {
	return &readerrpc.BusyError{HeldBy: holderIP}
}

// login opens an /API session, force-logging-out a held session first when force
// is set. On a busy reader without force it returns a *readerrpc.BusyError. It
// always forces while the daemon has the inventory event stopped: whoever took the
// slot would otherwise keep the reader silent until they log out.
func (a *Adapter) login(ctx context.Context, force bool) (string, error) {
	session, holderIP, err := a.ops.Login(ctx)
	if err != nil {
		return "", err
	}
	if session != "" {
		return session, nil
	}
	if !force && !a.disarmed {
		return "", busyErr(holderIP)
	}
	// The daemon logs in as its own reader user, so a held slot for that user
	// is normally the daemon's own leftover session. But forceLogout is not
	// per-user: it ends ALL reader sessions, a person in the vendor UI included.
	// It stays the last resort, operator-confirmed (force=true) or to start reads
	// again, and is never silent. Waiting out the session timeout instead does not fit the 10 s RPC
	// budget, so it is not attempted.
	a.log.Warn().Str("held_by", holderIP).Bool("force", force).Bool("reads_stopped", a.disarmed).Msg("reader session held; forcing logout of all reader sessions (vendor UI included)")
	if err := a.ops.ForceLogout(ctx); err != nil {
		return "", fmt.Errorf("cs463: force logout: %w", err)
	}
	session, holderIP, err = a.ops.Login(ctx)
	if err != nil {
		return "", err
	}
	if session == "" {
		return "", busyErr(holderIP)
	}
	return session, nil
}

// antennaConfigs builds per-antenna enabled+power for ports 1..count, sorted by
// antenna. Enablement is driven by the profile's antenna_port set; power from the
// profile's per-port powers (0 when absent).
func antennaConfigs(prof Profile, count int) []readerrpc.AntennaConfig {
	enabled := make(map[int]bool)
	for _, p := range parseAntennaPorts(prof.Attrs["antenna_port"]) {
		enabled[p] = true
	}
	if count <= 0 {
		for p := range prof.Powers {
			if p > count {
				count = p
			}
		}
		for p := range enabled {
			if p > count {
				count = p
			}
		}
	}
	out := make([]readerrpc.AntennaConfig, 0, count)
	for port := 1; port <= count; port++ {
		out = append(out, readerrpc.AntennaConfig{
			Antenna:  port,
			Enabled:  enabled[port],
			PowerDBm: prof.Powers[port],
		})
	}
	return out
}

// firstDwellMs returns the dwellTime of the reader's first port that has one
// (golden sets them all equal, so the first is representative). A port the
// reader does not have keeps the factory value.
func firstDwellMs(attrs map[string]string, ports []int) (int, bool) {
	for _, port := range ports {
		if n, ok := atoiOK(attrs["dwellTime"+strconv.Itoa(port)]); ok {
			return n, true
		}
	}
	return 0, false
}

func atoiOK(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return n, true
}

func sortedEnabledPorts(enabled map[int]bool) []int {
	out := []int{}
	for port, on := range enabled {
		if on {
			out = append(out, port)
		}
	}
	sort.Ints(out)
	return out
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func cloneAttrs(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// parseAntennaPorts parses the CS463 "antenna_port" attribute (e.g. "1,2,4")
// into a sorted-by-appearance list of port numbers. Empty/blank yields nil.
func parseAntennaPorts(s string) []int {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out []int
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if n, err := strconv.Atoi(part); err == nil {
			out = append(out, n)
		}
	}
	return out
}
