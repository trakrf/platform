package cs463

// Antenna faults. The reader shuts an antenna off when it trips the
// reflected-power guard (MAC error 0x0309), and says so only in getReaderError.
// Measured on a CS203X, web application 1.4.92, and a CS463, 1.3.23:
//
//   - On 1.4.92 a port stays listed until it runs again or is disabled; on
//     1.3.23 it stays listed. The reflected power is that of the first trip.
//   - One faulted port stops every port, unless the profile has
//     reconfigAntennaPortError on. The vendor's retry alone does not help.
//   - With it on, the reader leaves the faulted port out of the running profile
//     until the event is started again.
//   - The vendor's retry (retryErrorAntennaPortTime) has to stay off. On 1.3.23
//     its timer outlives a profile write, so the next fault can meet an overdue
//     retry: the port then stays off while the reader shows it as running.
//   - Turning a faulted port off while the event runs does not stick: the reader
//     puts it back. So a profile is only written with the event stopped.
//   - A port with nothing connected trips at 21.5 dBm and runs at 20. It can
//     report 0.1 dBm reflected, so a step is never computed from that figure.

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// DefaultPowerStatePath keeps the lowered antennas on the reader's persistent
// root filesystem, so what was asked for is still reported after a restart.
const DefaultPowerStatePath = "/opt/trakrf/recovery/power-reduced.json"

const (
	codeReflectedPower = "0309"
	powerStepDBm       = 3.0
	powerFloorDBm      = 20.0

	// goldenRetryErrorPortS turns the vendor's own retry off (see the top).
	goldenRetryErrorPortS = "0"

	// lowerPowerPolls is how many checks in a row must find an antenna faulted
	// before its power is lowered. The first one tries it at the same power.
	lowerPowerPolls = 2
	// slowRetryPolls is how often an antenna that is left off is tried again:
	// 10 minutes. Every try pauses the good antennas for a moment.
	slowRetryPolls = 20

	sessionWait = 3 * time.Second
	// closeWait covers a write that meets a hung vendor app: an RPC's 10 s, a web
	// logout, and a rearm with its logout.
	closeWait = 30 * time.Second
)

// GetReaderError returns the reader's unresolved errors; empty when it has none.
func (c *Client) GetReaderError(ctx context.Context, session string) ([]readerrpc.AntennaFault, error) {
	var doc struct {
		XMLName xml.Name  `xml:"CSL"`
		Rows    []xmlRow  `xml:"readerError"`
		Error   *xmlError `xml:"Error"`
	}
	if err := c.do(ctx, url.Values{"session_id": {session}, "command": {"getReaderError"}}, &doc); err != nil {
		return nil, err
	}
	if doc.Error != nil {
		return nil, fmt.Errorf("cs463: getReaderError failed: %s", doc.Error.Msg)
	}
	var out []readerrpc.AntennaFault
	for _, r := range doc.Rows {
		m := attrMap(r.Attrs)
		port, _ := atoiOK(m["antennaPort"])
		out = append(out, readerrpc.AntennaFault{
			Antenna: port, Code: m["error_code"], Detail: strings.TrimSpace(m["desc"]),
			ReflectedDBm: parseDBm(m["reflected_power"]), ThresholdDBm: parseDBm(m["reflected_power_threshold"]),
		})
	}
	return out, nil
}

// parseDBm reads "25.3dBm" (what 1.4.92 sends) or "26" (what the manual shows).
func parseDBm(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "dBm"), 64)
	return v
}

// lockSession serializes the daemon's own uses of its single reader session:
// the fault check runs every 30 s and must not make an operator's RPC "busy".
// The wait is short because RPCs run one at a time, and an alarm output command
// may be next in line.
func (a *Adapter) lockSession(ctx context.Context) (unlock func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, sessionWait)
	defer cancel()
	for !a.sessionMu.TryLock() {
		select {
		case <-ctx.Done():
			return nil, busyErr("")
		case <-time.After(20 * time.Millisecond):
		}
	}
	return a.sessionMu.Unlock, nil
}

// Close waits for a profile write in progress, so that a daemon stop does not
// leave the inventory event stopped. Nothing uses the session after it.
func (a *Adapter) Close() {
	for end := time.Now().Add(closeWait); time.Now().Before(end); {
		if _, err := a.lockSession(context.Background()); err == nil {
			return
		}
	}
	a.log.Error().Msg("stopping during a profile write; the inventory event may be left stopped")
}

// currentProfile returns the active profile as the reader shows it. None is
// active while the event is stopped, so one that a failed change left stopped is
// started first.
func (a *Adapter) currentProfile(ctx context.Context, session string) (Profile, error) {
	if a.disarmed {
		if err := a.cycleEvent(ctx, session); err != nil {
			return Profile{}, fmt.Errorf("cs463: the inventory event is stopped and did not start: %w", err)
		}
	}
	prof, err := a.ops.GetActiveProfile(ctx, session)
	if a.stopUnsure && errors.Is(err, errNoProfile) {
		// The vendor's web server passes on a request the daemon gave up on, so a stop
		// that failed can land after the restart. Only then: a person may have stopped it.
		a.log.Warn().Msg("the inventory event is stopped, by an earlier stop that seemed to fail; starting it again")
		a.stopUnsure = false
		if err := a.cycleEvent(ctx, session); err != nil {
			return Profile{}, fmt.Errorf("cs463: the inventory event is stopped and did not start: %w", err)
		}
		return a.ops.GetActiveProfile(ctx, session)
	}
	return prof, err
}

// stopEvent stops the inventory event. Also after an error the reader may have
// stopped it, now or later.
func (a *Adapter) stopEvent(ctx context.Context, session string) error {
	a.disarmed = true
	err := a.ops.EnableEvent(ctx, session, a.cfg.EventID, false)
	if err != nil {
		a.stopUnsure = true
	}
	return err
}

// activeProfile returns the active profile and its faulted antennas. With
// reconfigure on, the running profile leaves a faulted port out; here it counts
// as enabled, because it is what the operator set.
//
// The reader's fault list alone does not say a port is faulted: 1.3.23 keeps a
// port on it after the port recovers or is turned off. So a listed port has to
// be on in the saved profile and missing from the running one.
func (a *Adapter) activeProfile(ctx context.Context, session string) (Profile, []readerrpc.AntennaFault, error) {
	prof, err := a.currentProfile(ctx, session)
	if err != nil {
		return Profile{}, nil, err
	}
	listed, err := a.ops.GetReaderError(ctx, session)
	if err != nil || len(listed) == 0 {
		return prof, nil, err
	}
	running := enabledSet(prof)
	reconfigures := prof.Attrs["reconfigAntennaPortError"] == "true"
	saved, err := a.savedPorts(prof.ID)
	if err != nil {
		a.log.Warn().Err(err).Msg("cannot read the reader's saved profile; an antenna that is off may be reported as faulted")
	}
	on := enabledSet(prof)
	var faults []readerrpc.AntennaFault
	for _, f := range listed {
		// Port 0 is an error the reader did not tie to a port.
		if f.Antenna != 0 {
			if running[f.Antenna] && reconfigures {
				continue
			}
			if err == nil && !running[f.Antenna] && !saved[f.Antenna] {
				continue
			}
			on[f.Antenna] = true
		}
		faults = append(faults, f)
	}
	prof.Attrs = cloneAttrs(prof.Attrs)
	prof.Attrs["antenna_port"] = joinPorts(sortedEnabledPorts(on))
	return prof, faults, nil
}

// savedProfile is what the vendor's own file has on a profile and /API does not
// show: the enabled ports while an event runs, and the filters.
type savedProfile struct {
	ID            string   `json:"profileId"`
	On            []bool   `json:"enableAntenna"`
	PreFilters    []string `json:"preFilterIdList"`
	PostFilter    string   `json:"postFilterId"`
	NonContinuous bool     `json:"nonContinuousInventory"`
}

func (a *Adapter) savedProfile(profileID string) (savedProfile, error) {
	b, err := os.ReadFile(a.cfg.ProfileFile)
	if err != nil {
		return savedProfile{}, err
	}
	var profiles []savedProfile
	if err := json.Unmarshal(b, &profiles); err != nil {
		return savedProfile{}, fmt.Errorf("parse %s: %w", a.cfg.ProfileFile, err)
	}
	for _, p := range profiles {
		if p.ID == profileID {
			return p, nil
		}
	}
	return savedProfile{}, fmt.Errorf("%s has no profile %q", a.cfg.ProfileFile, profileID)
}

func (a *Adapter) savedPorts(profileID string) (map[int]bool, error) {
	p, err := a.savedProfile(profileID)
	if err != nil {
		return nil, err
	}
	on := map[int]bool{}
	for i, v := range p.On {
		on[i+1] = v
	}
	return on, nil
}

// keep adds what the web form would clear to the fields of a write.
func (p savedProfile) keep(fields map[string]string) {
	for i, id := range p.PreFilters {
		fields["preFilterId"+strconv.Itoa(i+1)] = id
	}
	fields["postFilterId"] = p.PostFilter
	fields["nonContinuousInventory"] = strconv.FormatBool(p.NonContinuous)
}

// cycleEvent stops the event and starts it. A start alone can do nothing: see
// Reconcile.
func (a *Adapter) cycleEvent(ctx context.Context, session string) error {
	if err := a.stopEvent(ctx, session); err != nil {
		return fmt.Errorf("stop the inventory event: %w", err)
	}
	if err := a.ops.EnableEvent(ctx, session, a.cfg.EventID, true); err != nil {
		return fmt.Errorf("start the inventory event: %w", err)
	}
	a.disarmed = false
	return nil
}

func (a *Adapter) restartEvent(ctx context.Context) error {
	session, err := a.login(ctx, false)
	if err != nil {
		return err
	}
	err = a.cycleEvent(ctx, session)
	_ = a.ops.Logout(ctx, session)
	if err != nil {
		a.rearm(ctx)
	}
	return err
}

// rearm starts the event again after a change that did not get that far. It does
// not use the caller's context, which may be the reason the change stopped. If it
// fails too, currentProfile tries again on the next check.
func (a *Adapter) rearm(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionWait)
	defer cancel()
	session, err := a.login(ctx, false)
	if err == nil {
		err = a.cycleEvent(ctx, session)
		_ = a.ops.Logout(ctx, session)
	}
	if err != nil {
		a.log.Error().Err(err).Msg("inventory event not started again after a failed change; the reader is not reading; will retry")
	}
}

func joinPorts(ports []int) string {
	var out []string
	for _, p := range ports {
		out = append(out, strconv.Itoa(p))
	}
	return strings.Join(out, ",")
}

func enabledSet(prof Profile) map[int]bool {
	on := map[int]bool{}
	for _, p := range parseAntennaPorts(prof.Attrs["antenna_port"]) {
		on[p] = true
	}
	return on
}

// canRead reports whether any enabled antenna is still being driven.
func canRead(prof Profile, faults []readerrpc.AntennaFault) bool {
	good := enabledSet(prof)
	enabled := len(good)
	for _, f := range faults {
		delete(good, f.Antenna)
	}
	if len(good) < enabled && prof.Attrs["reconfigAntennaPortError"] != "true" {
		return false
	}
	return len(good) > 0
}

// CheckAntennas returns the faulted antennas and the ones running below the
// power they were set to.
func (a *Adapter) CheckAntennas(ctx context.Context) ([]readerrpc.AntennaFault, []readerrpc.PowerReduction, error) {
	unlock, err := a.lockSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	_, faults, err := a.checkAntennas(ctx)
	return faults, a.reduced, err
}

// EnsureFaultRecovery turns on fault recovery in our own profile. It runs once a
// reconcile has made that profile the active one.
func (a *Adapter) EnsureFaultRecovery(ctx context.Context) error {
	unlock, err := a.lockSession(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	prof, _, err := a.checkAntennas(ctx)
	if err != nil || prof.ID != NameProfile {
		return err
	}
	return a.turnOnFaultRecovery(ctx, prof)
}

// checkAntennas opens and closes its own session. Callers hold the session lock.
func (a *Adapter) checkAntennas(ctx context.Context) (Profile, []readerrpc.AntennaFault, error) {
	session, err := a.login(ctx, false)
	if err != nil {
		return Profile{}, nil, err
	}
	defer func() { _ = a.ops.Logout(ctx, session) }()
	prof, faults, err := a.activeProfile(ctx, session)
	if err != nil {
		return Profile{}, nil, err
	}
	a.syncReduced(prof)
	return prof, faults, nil
}

// RecoverAntennas starts the event again, which is what makes the reader try a
// faulted antenna: once at the same power, then a step lower each time, to
// powerFloorDBm at the least. It never raises power again: only a person knows
// the cable was fixed. polls is how many checks in a row found each one faulted.
func (a *Adapter) RecoverAntennas(ctx context.Context, polls map[int]int) ([]readerrpc.PowerReduction, error) {
	unlock, err := a.lockSession(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	prof, faults, err := a.checkAntennas(ctx)
	// Antenna 0 is an error of no antenna: trying them again cannot clear it.
	faults = slices.DeleteFunc(faults, func(f readerrpc.AntennaFault) bool { return f.Antenna == 0 })
	if err != nil || len(faults) == 0 {
		return a.reduced, err
	}
	if prof.ID != NameProfile {
		return a.reduced, fmt.Errorf("not recovering a faulted antenna: %q is not the daemon's own profile", prof.ID)
	}
	if prof.Attrs["reconfigAntennaPortError"] != "true" {
		if a.cfg.Pinned {
			return a.reduced, errors.New("not recovering a faulted antenna: its profile has fault recovery off, and READERD_RECONCILE=false keeps it off")
		}
		// Without it the fault list cannot be trusted, so nothing is lowered on it.
		return a.reduced, a.turnOnFaultRecovery(ctx, prof)
	}
	if _, err := a.savedPorts(prof.ID); err != nil {
		// The listed antenna may be one the operator turned off.
		return a.reduced, fmt.Errorf("not recovering a faulted antenna: %w", err)
	}
	var antennas []readerrpc.AntennaConfig
	tryAgain := false
	for _, f := range faults {
		now, n := prof.Powers[f.Antenna], polls[f.Antenna]
		if n < lowerPowerPolls || f.Code != codeReflectedPower || now <= powerFloorDBm || a.cfg.Pinned {
			tryAgain = tryAgain || n < lowerPowerPolls || n%slowRetryPolls == 0
			continue
		}
		to := math.Max(now-powerStepDBm, powerFloorDBm)
		requested := now
		for _, r := range a.reduced {
			if r.Antenna == f.Antenna {
				requested = r.RequestedDBm
			}
		}
		a.log.Warn().Int("antenna", f.Antenna).Float64("requested_dbm", requested).Float64("from_dbm", now).Float64("to_dbm", to).
			Float64("reflected_dbm", f.ReflectedDBm).Msg("antenna shut off by the reflected-power guard; lowering its power")
		antennas = append(antennas, readerrpc.AntennaConfig{Antenna: f.Antenna, Enabled: true, PowerDBm: to})
		a.reduced = append(withoutAntenna(a.reduced, f.Antenna),
			readerrpc.PowerReduction{Antenna: f.Antenna, RequestedDBm: requested, AppliedDBm: to})
	}
	if len(antennas) == 0 {
		if tryAgain {
			err = a.restartEvent(ctx)
		}
		return a.reduced, err
	}
	// Saved before the write, so a crash between the two cannot lose what was
	// asked for. A step that does not land is corrected by syncReduced.
	a.saveReduced()
	_, err = a.setOperProfile(ctx, readerrpc.ReaderConfig{Antennas: antennas}, false)
	return a.reduced, err
}

// syncReduced makes the record match the power the reader has. Power between
// the two figures is a step that did not land; anything else means a person
// changed it, and it is no longer the daemon's reduction.
func (a *Adapter) syncReduced(prof Profile) {
	if prof.ID != NameProfile {
		return // only our profile is ever lowered; another says nothing about it
	}
	on := enabledSet(prof)
	var out []readerrpc.PowerReduction
	changed := false
	for _, r := range a.reduced {
		now, was := prof.Powers[r.Antenna], r.AppliedDBm
		if !on[r.Antenna] || now < r.AppliedDBm || now >= r.RequestedDBm {
			changed = true
			continue
		}
		r.AppliedDBm = now
		changed = changed || now != was
		out = append(out, r)
	}
	if changed {
		a.reduced = out
		a.saveReduced()
	}
}

func withoutAntenna(in []readerrpc.PowerReduction, antenna int) []readerrpc.PowerReduction {
	var out []readerrpc.PowerReduction // never edits in place: the health status holds the old slice
	for _, r := range in {
		if r.Antenna != antenna {
			out = append(out, r)
		}
	}
	return out
}

func (a *Adapter) loadReduced() {
	if a.cfg.PowerStatePath == "" {
		return
	}
	b, err := os.ReadFile(a.cfg.PowerStatePath)
	if err == nil {
		err = json.Unmarshal(b, &a.reduced)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		a.log.Error().Err(err).Msg("cannot read which antennas were lowered; they are not reported")
	}
}

// saveReduced is best effort: the reader keeps its lowered power either way, and
// only the report of it after a restart depends on the file.
func (a *Adapter) saveReduced() {
	path := a.cfg.PowerStatePath
	if path == "" {
		return
	}
	b, err := json.Marshal(a.reduced)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err == nil {
		err = writeSynced(path, b)
	}
	if err != nil {
		a.log.Error().Err(err).Msg("cannot save which antennas were lowered; a restart will forget it")
	}
}

// writeSynced replaces a file so that a power cut leaves the old one or the new.
func writeSynced(path string, b []byte) error {
	f, err := os.Create(path + ".tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func faultRecoveryOn(prof Profile) bool {
	return prof.Attrs["reconfigAntennaPortError"] == "true" && prof.Attrs["retryErrorAntennaPortTime"] == goldenRetryErrorPortS
}

// turnOnFaultRecovery turns on the vendor setting that keeps the good antennas
// reading beside a faulted one, on a profile that does not have it. The verified
// write does it; it reads antennas and power with the event stopped, and writes
// them back as they are.
func (a *Adapter) turnOnFaultRecovery(ctx context.Context, prof Profile) error {
	if faultRecoveryOn(prof) {
		return nil
	}
	if prof.Attrs["antenna_port"] == "" {
		return nil
	}
	// An operator's change goes ahead without the file. The daemon's own does not: it
	// would clear filters nobody asked it to touch.
	_, err := a.savedProfile(prof.ID)
	if err == nil {
		_, err = a.setOperProfile(ctx, readerrpc.ReaderConfig{}, false)
	}
	if err != nil {
		return fmt.Errorf("antenna fault recovery not turned on, one bad antenna can stop every antenna: %w", err)
	}
	a.log.Info().Msg("antenna fault recovery turned on in the operation profile")
	return nil
}
