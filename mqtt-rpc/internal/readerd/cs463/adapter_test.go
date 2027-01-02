package cs463

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// fakeOps is an injectable readerOps for adapter tests. It records calls and
// serves scripted profiles. getProfile may return a different profile on the
// 2nd+ call (to exercise the antenna-wipe verify guard).
type fakeOps struct {
	session  string
	holderIP string
	// holderOwn: the held session is the daemon's lost one. stuck: a forced
	// logout does not free it. nextHolder: who takes the slot after one.
	holderOwn, stuck bool
	nextHolder       string
	loginErr         error
	// forceErr fails the forced logout. reloginErr fails only a login after one.
	forceErr, reloginErr error

	profiles []Profile // returned in order across GetActiveProfile calls; last repeats
	profErr  error

	setErr         error
	enableEr       error
	loginServletEr error

	// recorded
	loggedOut    bool
	forced       bool
	getCalls     int
	setProfileID string
	setAntPorts  []int
	setPorts     []int
	setPowers    map[int]float64
	setFields    map[string]string
	enableSeq    []bool

	// new fields for GetOperProfile / SetOperProfile
	events    map[string]EntityRow
	logics    map[string]EntityRow
	modEvents []url.Values // recorded ModEvent calls

	modEventErr error
	// noActive: no event runs, so no profile is active. A start clears it.
	noActive bool
	// disableErr fails only the stop of the event.
	disableErr error

	// GPO: guarded because a pulse releases from its own goroutine.
	mu       sync.Mutex
	gpoCalls []gpoCall
	gpoErr   error
	// gpoOffErr, when set, fails only off writes: the vendor app wedged
	// after the port was energised.
	gpoOffErr error
	// gpoOnErr fails only on writes, after gpoOnDelay: an ON the vendor app
	// never answered.
	gpoOnErr   error
	gpoOnDelay time.Duration
	// ioOrder records every GPO write, /API and sysfs, as "api|sysfs:port:on",
	// in the order they happened.
	ioOrder []string
	// gpoOffDelay, when set, simulates slow reader-side HTTP latency on the
	// RELEASE (off) write only — used to widen the window in which a stale,
	// in-flight release can be observed racing a superseding command's write
	// (TRA-1028 review finding). on-writes are never delayed.
	gpoOffDelay time.Duration

	// faults is what GetReaderError lists; onSet runs on a successful profile
	// write, so a test can make the write land.
	faults   []readerrpc.AntennaFault
	faultErr error
	onSet    func()
	// onServletLogin runs on each web login.
	onServletLogin func()
	// running, when set, is antenna_port while the event runs: the saved ports
	// without the faulted ones. Only used with faults listed.
	running string

	// callOrder records method names in the order they were invoked, used to
	// assert LoginServlet runs before SetProfilePower.
	callOrder []string
}

func (f *fakeOps) Login(ctx context.Context) (session string, holder Holder, err error) {
	f.callOrder = append(f.callOrder, "Login")
	if f.loginErr != nil {
		return "", Holder{}, f.loginErr
	}
	if f.forced && f.reloginErr != nil {
		return "", Holder{}, f.reloginErr
	}
	if f.holderIP != "" {
		return "", Holder{IP: f.holderIP, Own: f.holderOwn}, nil
	}
	s := f.session
	if s == "" {
		s = "sess1"
	}
	return s, Holder{}, nil
}

func (f *fakeOps) Logout(ctx context.Context, session string) error {
	f.callOrder = append(f.callOrder, "Logout")
	f.loggedOut = true
	return nil
}

func (f *fakeOps) ForceLogout(ctx context.Context) error {
	f.forced = true
	if f.forceErr != nil {
		return f.forceErr
	}
	if !f.stuck {
		f.holderIP = f.nextHolder // a forced logout frees the held session
	}
	return nil
}

func (f *fakeOps) GetActiveProfile(ctx context.Context, session string) (Profile, error) {
	f.callOrder = append(f.callOrder, "GetActiveProfile")
	if f.profErr != nil {
		return Profile{}, f.profErr
	}
	if f.noActive {
		return Profile{}, errNoProfile
	}
	i := f.getCalls
	f.getCalls++
	if i >= len(f.profiles) {
		i = len(f.profiles) - 1
	}
	p := f.profiles[i]
	if len(f.faults) > 0 {
		p.Attrs = cloneAttrs(p.Attrs)
		p.Attrs["antenna_port"] = f.running
	}
	return p, nil
}

// GetProfile serves the profile last read, or the next one once it was written.
func (f *fakeOps) GetProfile(ctx context.Context, session, id string) (Profile, error) {
	f.callOrder = append(f.callOrder, "GetProfile")
	if f.setProfileID != "" {
		f.getCalls++
	}
	return f.profiles[min(max(f.getCalls-1, 0), len(f.profiles)-1)], f.profErr
}

func (f *fakeOps) LoginServlet(ctx context.Context) error {
	f.callOrder = append(f.callOrder, "LoginServlet")
	if f.onServletLogin != nil {
		f.onServletLogin()
	}
	return f.loginServletEr
}

func (f *fakeOps) LogoutServlet(ctx context.Context) error {
	f.callOrder = append(f.callOrder, "LogoutServlet")
	return nil
}

func (f *fakeOps) SetProfilePower(ctx context.Context, profileID string, ports, enabledPorts []int, powers map[int]float64, profileFields map[string]string) error {
	f.callOrder = append(f.callOrder, "SetProfilePower")
	f.setProfileID = profileID
	f.setAntPorts = ports
	f.setPorts = enabledPorts
	f.setPowers = powers
	f.setFields = profileFields
	if f.setErr == nil && f.onSet != nil {
		f.onSet()
	}
	return f.setErr
}

func (f *fakeOps) GetReaderError(ctx context.Context, session string) ([]readerrpc.AntennaFault, error) {
	return f.faults, f.faultErr
}

func (f *fakeOps) CreateProfile(ctx context.Context, session, profileID string, antennaPort int, txPowerDBm float64) error {
	f.callOrder = append(f.callOrder, "CreateProfile")
	return nil
}

func (f *fakeOps) EnableEvent(ctx context.Context, session, eventID string, enable bool) error {
	if enable {
		f.callOrder = append(f.callOrder, "EnableEvent(true)")
	} else {
		f.callOrder = append(f.callOrder, "EnableEvent(false)")
	}
	f.enableSeq = append(f.enableSeq, enable)
	if !enable && f.disableErr != nil {
		return f.disableErr
	}
	if enable {
		f.noActive = false
	}
	return f.enableEr
}

func (f *fakeOps) ListEvent(ctx context.Context, session string) (map[string]EntityRow, error) {
	return f.events, nil
}

func (f *fakeOps) DirectIOOutput(ctx context.Context, port int, on bool) error {
	if !on && f.gpoOffDelay > 0 {
		// Simulate a slow reader-side release write, unguarded by any
		// adapter lock from the fake's point of view — the point is to give
		// a competing call a real window to run concurrently, the same way
		// a real HTTP round-trip to the reader would.
		time.Sleep(f.gpoOffDelay)
	}
	if on && f.gpoOnDelay > 0 {
		time.Sleep(f.gpoOnDelay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gpoCalls = append(f.gpoCalls, gpoCall{port: port, on: on})
	f.ioOrder = append(f.ioOrder, "api:"+strconv.Itoa(port)+":"+strconv.FormatBool(on))
	if !on && f.gpoOffErr != nil {
		return f.gpoOffErr
	}
	if on && f.gpoOnErr != nil {
		return f.gpoOnErr
	}
	return f.gpoErr
}

type gpoCall struct {
	port int
	on   bool
}

func (f *fakeOps) ListTriggeringLogic(ctx context.Context, session string) (map[string]EntityRow, error) {
	return f.logics, nil
}

func (f *fakeOps) ModEvent(ctx context.Context, session string, p url.Values) error {
	f.callOrder = append(f.callOrder, "ModEvent")
	f.modEvents = append(f.modEvents, p)
	return f.modEventErr
}

func profile(id, antennaPort string, powers map[int]float64) Profile {
	attrs := map[string]string{"profile_id": id, "antenna_port": antennaPort, "active": "true"}
	return Profile{ID: id, Attrs: attrs, Powers: powers}
}

func newAdapter(f *fakeOps) *Adapter {
	return NewAdapter(f, AdapterConfig{AntennaCount: 4, EventID: "evt1"})
}

func TestGetCapabilities(t *testing.T) {
	a := newAdapter(&fakeOps{})
	caps, err := a.GetCapabilities(context.Background())
	if err != nil {
		t.Fatalf("GetCapabilities: %v", err)
	}
	if caps.ContractVersion != readerrpc.ContractVersion {
		t.Errorf("contract version = %d, want %d", caps.ContractVersion, readerrpc.ContractVersion)
	}
	if caps.ReaderModel != "csl_cs463" {
		t.Errorf("reader model = %q", caps.ReaderModel)
	}
	if caps.Antennas != 4 {
		t.Errorf("antennas = %d, want 4", caps.Antennas)
	}
	if caps.TxPower.MinDBm != 10.0 || caps.TxPower.MaxDBm != 31.5 || !caps.TxPower.PerAntenna {
		t.Errorf("tx power cap = %+v", caps.TxPower)
	}
	wantSupports := []string{
		readerrpc.MethodGetCapabilities,
		readerrpc.MethodGetOperProfile,
		readerrpc.MethodSetOperProfile,
		readerrpc.MethodGetStatus,
		readerrpc.MethodGpoSet,
	}
	if !reflect.DeepEqual(caps.Supports, wantSupports) {
		t.Errorf("supports = %v, want %v", caps.Supports, wantSupports)
	}
	// Reader.Reboot and Reader.Shutdown are the daemon's, not the adapter's: it
	// advertises them itself when it has a host to run them on.
	wantUnsupported := []string{
		readerrpc.MethodScanStart,
		readerrpc.MethodScanStop,
	}
	if !reflect.DeepEqual(caps.Unsupported, wantUnsupported) {
		t.Errorf("unsupported = %v, want %v", caps.Unsupported, wantUnsupported)
	}
}

func TestGetOperProfile_MapsAntennasAndKnobs(t *testing.T) {
	prof := Profile{
		ID:     "TrakRF",
		Attrs:  map[string]string{"profile_id": "TrakRF", "antenna_port": "1,2", "active": "true", "dwellTime1": "500"},
		Powers: map[int]float64{1: 30.0, 2: 22.5, 3: 0.0, 4: 0.0},
	}
	f := &fakeOps{
		profiles: []Profile{prof},
		events:   map[string]EntityRow{NameEvent: {"duplicateEliminationWindow": "500", "antennaDifferentiation": "true"}},
		logics:   map[string]EntityRow{NameTrigger: {"logic": "-80"}},
	}
	a := newAdapter(f)
	cfg, err := a.GetOperProfile(context.Background(), false)
	if err != nil {
		t.Fatalf("GetOperProfile: %v", err)
	}
	want := []readerrpc.AntennaConfig{
		{Antenna: 1, Enabled: true, PowerDBm: 30.0},
		{Antenna: 2, Enabled: true, PowerDBm: 22.5},
		{Antenna: 3, Enabled: false, PowerDBm: 0.0},
		{Antenna: 4, Enabled: false, PowerDBm: 0.0},
	}
	if !reflect.DeepEqual(cfg.Antennas, want) {
		t.Errorf("antennas = %+v, want %+v", cfg.Antennas, want)
	}
	if cfg.DwellMs == nil || *cfg.DwellMs != 500 {
		t.Errorf("dwell = %v, want 500", cfg.DwellMs)
	}
	if cfg.DedupWindowMs == nil || *cfg.DedupWindowMs != 500 {
		t.Errorf("dedup = %v, want 500", cfg.DedupWindowMs)
	}
	if cfg.RSSIGateDBm == nil || *cfg.RSSIGateDBm != -80 {
		t.Errorf("rssi gate = %v, want -80", cfg.RSSIGateDBm)
	}
	if cfg.AntennaDifferentiation == nil || !*cfg.AntennaDifferentiation {
		t.Errorf("antenna differentiation = %v, want true", cfg.AntennaDifferentiation)
	}
	if !f.loggedOut {
		t.Error("expected logout")
	}
}

func TestGetOperProfile_BusyWithoutForce(t *testing.T) {
	f := &fakeOps{holderIP: "192.168.50.203", profiles: []Profile{profile("TrakRF", "1,2", nil)}}
	a := newAdapter(f)
	_, err := a.GetOperProfile(context.Background(), false)
	var be *readerrpc.BusyError
	if !errors.As(err, &be) {
		t.Fatalf("want *readerrpc.BusyError, got %v", err)
	}
	if be.HeldBy != "192.168.50.203" {
		t.Errorf("held_by = %q", be.HeldBy)
	}
	if f.forced {
		t.Error("must NOT force without force flag")
	}
}

func TestGetOperProfile_ForceClearsBusy(t *testing.T) {
	f := &fakeOps{holderIP: "192.168.50.203", profiles: []Profile{profile("TrakRF", "1,2", map[int]float64{1: 30})}}
	a := newAdapter(f)
	_, err := a.GetOperProfile(context.Background(), true)
	if err != nil {
		t.Fatalf("GetOperProfile(force): %v", err)
	}
	if !f.forced {
		t.Error("expected ForceLogout on force")
	}
}

func TestSetOperProfile_PushesEnablement(t *testing.T) {
	// active: ports 1,2 enabled; request enables 1,2,3 and sets powers.
	before := profile("TrakRF", "1,2", map[int]float64{1: 30.0, 2: 22.5, 3: 0.0, 4: 0.0})
	after := profile("TrakRF", "1,2,3", map[int]float64{1: 25.0, 2: 22.5, 3: 28.0, 4: 0.0})
	f := &fakeOps{profiles: []Profile{before, after}}
	a := newAdapter(f)

	res, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{
			{Antenna: 1, Enabled: true, PowerDBm: 25.0},
			{Antenna: 2, Enabled: true, PowerDBm: 22.5},
			{Antenna: 3, Enabled: true, PowerDBm: 28.0},
		},
	}, false)
	if err != nil {
		t.Fatalf("SetOperProfile: %v", err)
	}
	if res.Applied != readerrpc.AppliedPendingReload {
		t.Errorf("applied = %q", res.Applied)
	}
	if !reflect.DeepEqual(f.setPorts, []int{1, 2, 3}) {
		t.Errorf("enabled ports = %v, want [1 2 3]", f.setPorts)
	}
	wantPowers := map[int]float64{1: 25.0, 2: 22.5, 3: 28.0, 4: 0.0}
	if !reflect.DeepEqual(f.setPowers, wantPowers) {
		t.Errorf("powers = %v, want %v", f.setPowers, wantPowers)
	}
	if !reflect.DeepEqual(f.enableSeq, []bool{false, true}) {
		t.Errorf("re-arm = %v, want [false true]", f.enableSeq)
	}
}

func TestSetOperProfile_DisableAntenna(t *testing.T) {
	before := profile("TrakRF", "1,2", map[int]float64{1: 30.0, 2: 22.5, 3: 0.0, 4: 0.0})
	after := profile("TrakRF", "1", map[int]float64{1: 30.0})
	f := &fakeOps{profiles: []Profile{before, after}}
	a := newAdapter(f)

	if _, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{
			{Antenna: 1, Enabled: true, PowerDBm: 30.0},
			{Antenna: 2, Enabled: false, PowerDBm: 22.5},
		},
	}, false); err != nil {
		t.Fatalf("SetOperProfile: %v", err)
	}
	if !reflect.DeepEqual(f.setPorts, []int{1}) {
		t.Errorf("enabled ports = %v, want [1]", f.setPorts)
	}
}

func TestSetOperProfile_PowerNotAppliedFails(t *testing.T) {
	// Seen on a reader running vendor web application 1.4.92: the servlet
	// enabled the antenna, threw, and left the power where it was. The ports
	// matched, so the change was reported as applied.
	before := profile("TrakRF", "4", map[int]float64{4: 30.0})
	after := profile("TrakRF", "4", map[int]float64{4: 30.0})
	f := &fakeOps{profiles: []Profile{before, after}}
	a := newAdapter(f)
	_, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 4, Enabled: true, PowerDBm: 27.0}},
	}, false)
	if err == nil {
		t.Fatal("a power the reader did not take must not be reported as applied")
	}
	if !strings.Contains(err.Error(), "power not applied") {
		t.Errorf("error = %v, want it to say the power was not applied", err)
	}
	if !reflect.DeepEqual(f.enableSeq, []bool{false, false, true}) {
		t.Errorf("event calls %v, want it started again after a failed write", f.enableSeq)
	}
}

func TestSetOperProfile_PowerReadsBackAtOneDecimal(t *testing.T) {
	// The servlet is sent one decimal place, and a CS463 stores exactly that:
	// 16.25 read back as 16.2 and 16.75 as 16.8 on a bench reader. A request
	// finer than the reader's resolution is applied, not failed.
	for _, tc := range []struct{ asked, stored float64 }{{16.25, 16.2}, {16.75, 16.8}, {16.5, 16.5}, {16, 16}} {
		before := profile("TrakRF", "4", map[int]float64{4: 30.0})
		after := profile("TrakRF", "4", map[int]float64{4: tc.stored})
		f := &fakeOps{profiles: []Profile{before, after}}
		a := newAdapter(f)
		if _, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
			Antennas: []readerrpc.AntennaConfig{{Antenna: 4, Enabled: true, PowerDBm: tc.asked}},
		}, false); err != nil {
			t.Errorf("asked %v, reader stored %v: %v", tc.asked, tc.stored, err)
		}
	}
}

func TestSetOperProfile_VerifyMismatchFails(t *testing.T) {
	before := profile("TrakRF", "1,2", map[int]float64{1: 30.0, 2: 22.5})
	after := profile("TrakRF", "", map[int]float64{1: 25.0}) // servlet wiped antenna_port
	f := &fakeOps{profiles: []Profile{before, after}}
	a := newAdapter(f)
	_, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 1, Enabled: true, PowerDBm: 25.0}, {Antenna: 2, Enabled: true, PowerDBm: 22.5}},
	}, false)
	if err == nil {
		t.Fatal("expected verify-mismatch error")
	}
	if f.setProfileID == "" {
		t.Error("guard fires AFTER the write")
	}
}

func TestSetOperProfile_OutOfRange(t *testing.T) {
	p := profile("TrakRF", "1,2", map[int]float64{1: 30.0})
	f := &fakeOps{profiles: []Profile{p, p}}
	a := newAdapter(f)
	_, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 1, Enabled: true, PowerDBm: 99.0}},
	}, false)
	if err == nil {
		t.Fatal("expected out-of-range error")
	}
	if f.getCalls != 0 || f.setProfileID != "" {
		t.Error("must validate before any reader call/write")
	}
}

func TestSetOperProfile_Busy(t *testing.T) {
	f := &fakeOps{holderIP: "192.168.50.203", profiles: []Profile{profile("TrakRF", "1,2", nil)}}
	a := newAdapter(f)
	_, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 1, Enabled: true, PowerDBm: 25.0}},
	}, false)
	var be *readerrpc.BusyError
	if !errors.As(err, &be) {
		t.Fatalf("want *readerrpc.BusyError, got %v", err)
	}
	if f.setProfileID != "" {
		t.Error("must not write while busy")
	}
}

func TestSetOperProfile_DwellAppliedToAllPorts(t *testing.T) {
	// dwell change only (no antennas, no event): servlet RMW preserves enablement,
	// sets dwellTime{1..N} to the requested value via profileFields.
	p := profile("TrakRF", "1,2", map[int]float64{1: 30.0, 2: 22.5, 3: 0.0, 4: 0.0})
	f := &fakeOps{profiles: []Profile{p, p}}
	a := newAdapter(f)
	dwell := 400
	if _, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{DwellMs: &dwell}, false); err != nil {
		t.Fatalf("SetOperProfile(dwell): %v", err)
	}
	for port := 1; port <= 4; port++ {
		if got := f.setFields["dwellTime"+strconv.Itoa(port)]; got != "400" {
			t.Errorf("dwellTime%d = %q, want 400", port, got)
		}
	}
	// enablement unchanged (RMW preserves current antenna_port set).
	if !reflect.DeepEqual(f.setPorts, []int{1, 2}) {
		t.Errorf("enabled ports = %v, want [1 2]", f.setPorts)
	}
	// no event write for a dwell-only change.
	if len(f.modEvents) != 0 {
		t.Errorf("unexpected ModEvent calls: %v", f.modEvents)
	}
}

func TestSetOperProfile_EventKnobsOnly(t *testing.T) {
	// dedup/antDiff change only: no servlet write, modEvent carries the overrides,
	// event re-armed.
	f := &fakeOps{} // no profile read needed for an event-only change
	a := newAdapter(f)
	dedup := 750
	diff := false
	if _, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		DedupWindowMs: &dedup, AntennaDifferentiation: &diff,
	}, false); err != nil {
		t.Fatalf("SetOperProfile(event): %v", err)
	}
	if f.setProfileID != "" {
		t.Error("must NOT do a servlet profile write for an event-only change")
	}
	if len(f.modEvents) != 1 {
		t.Fatalf("want 1 ModEvent, got %d", len(f.modEvents))
	}
	if got := f.modEvents[0].Get("duplicateEliminationWindow"); got != "750" {
		t.Errorf("dedup = %q, want 750", got)
	}
	if got := f.modEvents[0].Get("antennaDifferentiation"); got != "false" {
		t.Errorf("antDiff = %q, want false", got)
	}
	if !reflect.DeepEqual(f.enableSeq, []bool{false, true}) {
		t.Errorf("re-arm = %v, want [false true]", f.enableSeq)
	}
}

func TestSetOperProfile_NothingToSet(t *testing.T) {
	f := &fakeOps{}
	a := newAdapter(f)
	if _, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{}, false); err == nil {
		t.Fatal("expected error when no settable fields provided")
	}
}

func TestSetOperProfile_PhaseSequencingReleasesSessions(t *testing.T) {
	// The CS463 single-session lock requires: /API session released BEFORE the
	// servlet form login, and the web session released BEFORE the 2nd /API login.
	p := profile("TrakRF", "1", map[int]float64{1: 30.0, 2: 22.5, 3: 0.0, 4: 0.0})
	f := &fakeOps{profiles: []Profile{p, p}}
	a := newAdapter(f)

	if _, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 1, Enabled: true, PowerDBm: 30.0}}, // the power the fake reads back
	}, false); err != nil {
		t.Fatalf("SetOperProfile: %v", err)
	}

	want := []string{
		"Login",            // Phase A: read via /API
		"GetActiveProfile", // Phase A: which profile is active
		"EnableEvent(false)",
		"GetProfile",      // Phase A: what is saved in it, now that nothing runs
		"Logout",          // Phase A: release /API session BEFORE form login
		"LoginServlet",    // Phase B: web/cookie auth
		"SetProfilePower", // Phase B: write
		"LogoutServlet",   // Phase B: release web session BEFORE 2nd /API login
		"Login",           // Phase C: verify + re-arm via /API
		"GetProfile",      // Phase C: verify re-read BEFORE re-arm
		"EnableEvent(true)",
		"Logout", // Phase C: release /API session
	}
	if !reflect.DeepEqual(f.callOrder, want) {
		t.Errorf("call order mismatch\n got: %v\nwant: %v", f.callOrder, want)
	}
}

func TestSetOperProfile_LoginServletBeforeWrite(t *testing.T) {
	p := profile("TrakRF", "1", map[int]float64{1: 30.0, 2: 22.5, 3: 0.0, 4: 0.0})
	f := &fakeOps{profiles: []Profile{p, p}}
	a := newAdapter(f)

	if _, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 1, Enabled: true, PowerDBm: 30.0}}, // the power the fake reads back
	}, false); err != nil {
		t.Fatalf("SetOperProfile: %v", err)
	}

	// LoginServlet must be called, and must precede the servlet write.
	li, si := -1, -1
	for i, m := range f.callOrder {
		if m == "LoginServlet" && li == -1 {
			li = i
		}
		if m == "SetProfilePower" && si == -1 {
			si = i
		}
	}
	if li == -1 {
		t.Fatalf("LoginServlet was never called (order=%v)", f.callOrder)
	}
	if si == -1 || li >= si {
		t.Fatalf("LoginServlet must run before SetProfilePower (order=%v)", f.callOrder)
	}
}

func TestSetOperProfile_LoginServletErrorAbortsWrite(t *testing.T) {
	p := profile("TrakRF", "1", map[int]float64{1: 30.0, 2: 22.5, 3: 0.0, 4: 0.0})
	f := &fakeOps{profiles: []Profile{p, p}, loginServletEr: errors.New("login html")}
	a := newAdapter(f)

	_, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 1, Enabled: true, PowerDBm: 25.0}},
	}, false)
	if err == nil {
		t.Fatal("expected LoginServlet error to abort SetOperProfile")
	}
	if f.setProfileID != "" {
		t.Error("must NOT write after LoginServlet failure")
	}
	for _, m := range f.callOrder {
		if m == "SetProfilePower" {
			t.Fatal("SetProfilePower must not be called after LoginServlet error")
		}
	}
}

func TestSetOperProfile_PropagatesWriteError(t *testing.T) {
	p := profile("TrakRF", "1", map[int]float64{1: 30.0})
	f := &fakeOps{profiles: []Profile{p, p}, setErr: errors.New("servlet boom")}
	a := newAdapter(f)
	_, err := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 1, Enabled: true, PowerDBm: 25.0}},
	}, false)
	if err == nil {
		t.Fatal("expected write error to propagate")
	}
}

func TestGetStatus_Reading(t *testing.T) {
	f := &fakeOps{profiles: []Profile{profile("TrakRF", "1,2", nil)}}
	a := newAdapter(f)
	st, err := a.GetStatus(context.Background())
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if !st.Online || !st.Reading || st.ActiveProfile != "TrakRF" {
		t.Errorf("status = %+v, want online+reading+TrakRF", st)
	}
}

func TestGetStatus_NotReading(t *testing.T) {
	f := &fakeOps{profiles: []Profile{profile("TrakRF", "", nil)}}
	a := newAdapter(f)
	st, err := a.GetStatus(context.Background())
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if st.Reading {
		t.Error("reading should be false when antenna_port empty")
	}
}

func TestParseAntennaPorts(t *testing.T) {
	cases := map[string][]int{
		"1,2,4":   {1, 2, 4},
		"1":       {1},
		"":        nil,
		" 1 , 3 ": {1, 3},
	}
	for in, want := range cases {
		got := parseAntennaPorts(in)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("parseAntennaPorts(%q) = %v, want %v", in, got, want)
		}
	}
}

// --- Gpo.Set --------------------------------------------------------------

func (f *fakeOps) gpoSnapshot() []gpoCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gpoCall(nil), f.gpoCalls...)
}

// pulse_ms arms a reader-side one-shot: on now, off after the delay, with no
// second request. This is the Shelly toggle_after analog the geofence engine's
// auto_off_seconds maps onto.
func TestGpoSet_PulseReleasesAfterDelay(t *testing.T) {
	f := &fakeOps{}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 2, true, 40); err != nil {
		t.Fatalf("GpoSet: %v", err)
	}

	// Returns immediately, before the pulse expires: the caller is acknowledged
	// as soon as the port is energised rather than waiting out the pulse.
	if got := f.gpoSnapshot(); len(got) != 1 || !got[0].on {
		t.Fatalf("calls immediately after GpoSet = %+v, want exactly one on-call", got)
	}

	time.Sleep(120 * time.Millisecond)
	got := f.gpoSnapshot()
	want := []gpoCall{{port: 2, on: true}, {port: 2, on: false}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %+v, want %+v", got, want)
	}
}

// An off command never schedules a release, whatever pulse_ms says.
func TestGpoSet_OffIgnoresPulse(t *testing.T) {
	f := &fakeOps{}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 3, false, 40); err != nil {
		t.Fatalf("GpoSet: %v", err)
	}
	time.Sleep(120 * time.Millisecond)

	got := f.gpoSnapshot()
	want := []gpoCall{{port: 3, on: false}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %+v, want %+v", got, want)
	}
}

// TRA-1028 whole-branch-review finding: each pulsed Gpo.Set used to spawn an
// INDEPENDENT release goroutine with no per-port state. If a second tag exited
// (a second GpoSet on the same port) before the first pulse elapsed, the FIRST
// timer still fired at its ORIGINAL deadline and cut the second, longer alarm
// short. A per-port timer must be superseded — Stop()'d and replaced — not
// raced. This mirrors Shelly's toggle_after REPLACE semantics.
//
// The bug is proven by checking the port state at a time PAST the first
// pulse's original deadline but BEFORE the second pulse's deadline: if the
// stale first timer fired, the port would already show an (incorrect) off
// call at that checkpoint.
func TestGpoSet_LongerPulseSupersedesPendingRelease(t *testing.T) {
	f := &fakeOps{}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 1, true, 40); err != nil {
		t.Fatalf("GpoSet #1: %v", err)
	}
	time.Sleep(15 * time.Millisecond) // well before pulse #1's 40ms deadline

	// A second, longer pulse arrives on the SAME port before #1 elapses — the
	// two-tags-in-one-window scenario from the finding.
	if err := a.GpoSet(context.Background(), 1, true, 200); err != nil {
		t.Fatalf("GpoSet #2: %v", err)
	}

	// Checkpoint: past #1's original deadline (~40ms from its call, i.e. ~55ms
	// from test start) but well before #2's (~15+200=215ms from test start).
	time.Sleep(70 * time.Millisecond) // ~85ms since test start
	got := f.gpoSnapshot()
	want := []gpoCall{{port: 1, on: true}, {port: 1, on: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls at the ~85ms checkpoint = %+v, want %+v (pulse #1's stale timer must NOT have released the port)", got, want)
	}

	// Past #2's deadline: exactly one release, timed off the SECOND pulse.
	time.Sleep(200 * time.Millisecond) // ~285ms since test start
	got = f.gpoSnapshot()
	want = []gpoCall{{port: 1, on: true}, {port: 1, on: true}, {port: 1, on: false}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("final calls = %+v, want %+v (exactly one release, driven by pulse #2's timer)", got, want)
	}
}

// The re-fire case from the finding: a no-pulse ON arriving while a shorter
// pulse is pending must not be cut by the stale timer. It runs its own
// default on-time instead (it used to latch forever; TRA-1138 ended that).
func TestGpoSet_NoPulseOnSupersedesPendingRelease(t *testing.T) {
	f := &fakeOps{}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4, DefaultOn: 250 * time.Millisecond})

	if err := a.GpoSet(context.Background(), 2, true, 40); err != nil {
		t.Fatalf("GpoSet #1 (pulse): %v", err)
	}
	time.Sleep(15 * time.Millisecond)

	if err := a.GpoSet(context.Background(), 2, true, 0); err != nil {
		t.Fatalf("GpoSet #2 (no pulse): %v", err)
	}

	// Past pulse #1's original deadline: the port must still be on.
	time.Sleep(120 * time.Millisecond)
	got := f.gpoSnapshot()
	want := []gpoCall{{port: 2, on: true}, {port: 2, on: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %+v, want %+v (the superseded pulse's deadline must not release the port)", got, want)
	}

	// Past #2's default on-time: exactly one release.
	time.Sleep(250 * time.Millisecond)
	got = f.gpoSnapshot()
	want = append(want, gpoCall{port: 2, on: false})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %+v, want %+v (one release, from #2's default on-time)", got, want)
	}
}

// An explicit off arriving while a pulse is pending must cancel the pending
// release outright — there must be exactly one off call (the explicit one),
// never a second one from the stale timer firing later.
func TestGpoSet_OffCancelsPendingRelease(t *testing.T) {
	f := &fakeOps{}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 3, true, 40); err != nil {
		t.Fatalf("GpoSet #1 (pulse): %v", err)
	}
	time.Sleep(15 * time.Millisecond)

	if err := a.GpoSet(context.Background(), 3, false, 0); err != nil {
		t.Fatalf("GpoSet #2 (explicit off): %v", err)
	}

	// Wait well past pulse #1's original deadline: no second off must appear.
	time.Sleep(120 * time.Millisecond)
	got := f.gpoSnapshot()
	want := []gpoCall{{port: 3, on: true}, {port: 3, on: false}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %+v, want %+v (the stale pulse timer must have been cancelled, not just superseded in effect)", got, want)
	}
}

// TRA-1028 review finding: the first supersession fix stopped the STALE
// timer from firing spuriously, but a release that had ALREADY started
// (i.e. the timer fired first) could still lose a race with a superseding
// command's write, because the release wrote its OFF *before* checking
// whether it had been superseded, and that write was not serialized against
// the superseding call at all. Interleaving: pulse #1 elapses and its
// release goroutine begins a (slow) OFF write; before that OFF lands, a
// superseding on:true,pulse_ms:0 ON arrives and writes ON; the slow OFF
// then finally lands, landing LAST — leaving the port physically OFF when
// the last real intent was ON. The reviewer reproduced this 200/200 against
// the prior fix.
//
// The fake's OFF path is given an injected delay (gpoOffDelay) to make the
// window observable deterministically rather than relying on scheduler luck.
func TestGpoSet_StaleReleaseNeverOutracesSupersedingWrite(t *testing.T) {
	const (
		shortPulseMs   = 40                     // pulse #1: short, expires quickly
		offDelay       = 100 * time.Millisecond // simulated slow reader OFF write
		supersedeDelay = 70 * time.Millisecond  // issue the latch AFTER pulse #1
		// has elapsed (40ms) but comfortably inside the OFF write's simulated
		// in-flight window (which runs from ~40ms to ~140ms).
	)
	f := &fakeOps{gpoOffDelay: offDelay}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 4, true, shortPulseMs); err != nil {
		t.Fatalf("GpoSet #1 (short pulse): %v", err)
	}

	// Past pulse #1's deadline, while its (slow) release OFF write should
	// still be in flight.
	time.Sleep(supersedeDelay)

	if err := a.GpoSet(context.Background(), 4, true, 0); err != nil {
		t.Fatalf("GpoSet #2 (superseding latch): %v", err)
	}

	// Wait well past the slow OFF's simulated latency (and any lock-wait it
	// may have imposed on GpoSet #2) before reading the final state.
	time.Sleep(200 * time.Millisecond)

	got := f.gpoSnapshot()
	if len(got) == 0 || !got[len(got)-1].on {
		t.Fatalf("final calls = %+v, want the LAST recorded call to be on:true — "+
			"a stale, already-in-flight release must never land after a superseding command's write", got)
	}
}
