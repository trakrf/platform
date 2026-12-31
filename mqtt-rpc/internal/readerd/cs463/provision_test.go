package cs463

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// fakeReco implements reconcileOps (entityOps + session lifecycle + event re-arm)
// with in-memory rows and write counters.
type fakeReco struct {
	rows     map[string]map[string]EntityRow // entity kind -> id -> row
	servers  map[string]EntityRow
	profiles map[string]bool
	adds     map[string]int
	mods     map[string]int

	// session lifecycle / re-arm tracking (for Adapter.Reconcile tests)
	holderIP  string
	holderOwn bool // the held session is one the daemon lost
	forced    bool
	enableSeq []bool // EnableEvent enable flags in call order

	// injected list failures and a call counter (for the failure-isolation tests)
	eventListErr     error
	heartbeatListErr error
	heartbeatAddErr  error
	heartbeatLists   int

	// profile-create tracking (for ensureProfile tests)
	createProfileCalls int
	createProfilePort  int
	servletPorts       []int // enabledPorts passed to SetProfilePower
	active             Profile
}

func newFakeReco() *fakeReco {
	return &fakeReco{
		rows:     map[string]map[string]EntityRow{"dataformat": {}, "trigger": {}, "action": {}, "event": {}, "heartbeat": {}},
		servers:  map[string]EntityRow{},
		profiles: map[string]bool{},
		adds:     map[string]int{},
		mods:     map[string]int{},
	}
}

// newMatchingFake seeds every entity with a golden-matching row plus the required
// pre-created server + profile.
func newMatchingFake(antennaCount int) *fakeReco {
	f := newFakeReco()
	f.servers[NameMQTTServer] = EntityRow{"server_id": NameMQTTServer, "type": "MQTT"}
	f.profiles[NameProfile] = true
	f.rows["dataformat"][NameDataFormat] = EntityRow{
		"format": "JSON",
		"field1": "SequenceNumber", "label1": "sequenceNumber",
		"field2": "NumberOfTags", "label2": "numberOfTags",
		"field3": "TagDataList", "label3": "tags",
		"tagDataField1": "EPC", "tagDataLabel1": "epc",
		"tagDataField2": "TimeStampOfRead", "tagDataLabel2": "timeStampOfRead",
		"tagDataField3": "AntennaPort_Number", "tagDataLabel3": "antennaPort",
		"tagDataField4": "RSSI_Number", "tagDataLabel4": "rssi",
	}
	f.rows["trigger"][NameTrigger] = EntityRow{
		"mode": triggerModeRSSIGate, "logic": "-80", "capture_point": "12",
	}
	f.rows["action"][NameAction] = EntityRow{
		"server_id": NameMQTTServer, "data_format_id": NameDataFormat,
		"transport": "MQTT", "action_mode": actionModeLowLat,
	}
	f.rows["event"][NameEvent] = EntityRow{
		"operProfile_id": NameProfile, "triggering_logic": NameTrigger,
		"resultant_action": NameAction, "exclusivity": "Non-exclusive",
		"duplicateEliminationWindow": "500", "antennaDifferentiation": "true", "enable": "true",
	}
	f.rows["dataformat"][NameHeartbeatFormat] = EntityRow{"format": "JSON"}
	for i, g := range goldenHeartbeatFields {
		n := strconv.Itoa(i + 1)
		f.rows["dataformat"][NameHeartbeatFormat]["field"+n] = g.field
		f.rows["dataformat"][NameHeartbeatFormat]["label"+n] = g.label
	}
	f.rows["heartbeat"][NameHeartbeat] = EntityRow{
		"type": "MQTT", "interval": "30", "server_id": NameMQTTServer,
		"data_format_id": NameHeartbeatFormat, "enable": "true",
	}
	return f
}

func (f *fakeReco) totalWrites() int {
	n := 0
	for _, v := range f.adds {
		n += v
	}
	for _, v := range f.mods {
		n += v
	}
	return n
}

func (f *fakeReco) Login(ctx context.Context) (string, Holder, error) {
	if f.holderIP != "" {
		return "", Holder{IP: f.holderIP, Own: f.holderOwn}, nil
	}
	return "sess1", Holder{}, nil
}
func (f *fakeReco) Logout(ctx context.Context, s string) error { return nil }
func (f *fakeReco) EnableEvent(ctx context.Context, s, eventID string, enable bool) error {
	f.enableSeq = append(f.enableSeq, enable)
	return nil
}

// --- readerOps methods (so *fakeReco can also be the Adapter's a.ops for ensureProfile) ---
func (f *fakeReco) ForceLogout(ctx context.Context) error {
	f.forced, f.holderIP = true, ""
	return nil
}
func (f *fakeReco) GetActiveProfile(ctx context.Context, s string) (Profile, error) {
	f.active.ID = NameProfile
	return f.active, nil
}
func (f *fakeReco) GetProfile(ctx context.Context, s, id string) (Profile, error) {
	return f.GetActiveProfile(ctx, s)
}
func (f *fakeReco) GetReaderError(ctx context.Context, s string) ([]readerrpc.AntennaFault, error) {
	return nil, nil
}
func (f *fakeReco) LoginServlet(ctx context.Context) error  { return nil }
func (f *fakeReco) LogoutServlet(ctx context.Context) error { return nil }
func (f *fakeReco) SetProfilePower(ctx context.Context, profileID string, ports, enabledPorts []int, powers map[int]float64, profileFields map[string]string) error {
	f.servletPorts = enabledPorts
	if f.active.Attrs != nil { // the form always sends both
		f.active.Attrs["reconfigAntennaPortError"], f.active.Attrs["retryErrorAntennaPortTime"] = "true", "0"
	}
	return nil
}
func (f *fakeReco) CreateProfile(ctx context.Context, s, profileID string, antennaPort int, txPowerDBm float64) error {
	f.createProfilePort = antennaPort
	f.createProfileCalls++
	f.profiles[profileID] = true // now it exists
	return nil
}

func (f *fakeReco) ListServer(ctx context.Context, s string) (map[string]EntityRow, error) {
	return f.servers, nil
}
func (f *fakeReco) ListProfileIDs(ctx context.Context, s string) (map[string]bool, error) {
	return f.profiles, nil
}
func (f *fakeReco) ListDataFormat(ctx context.Context, s string) (map[string]EntityRow, error) {
	return f.rows["dataformat"], nil
}
func (f *fakeReco) ListTriggeringLogic(ctx context.Context, s string) (map[string]EntityRow, error) {
	return f.rows["trigger"], nil
}
func (f *fakeReco) ListResultantAction(ctx context.Context, s string) (map[string]EntityRow, error) {
	return f.rows["action"], nil
}
func (f *fakeReco) ListEvent(ctx context.Context, s string) (map[string]EntityRow, error) {
	return f.rows["event"], f.eventListErr
}

// DirectIOOutput satisfies readerOps; the reconcile path never drives a GPO.
func (f *fakeReco) DirectIOOutput(ctx context.Context, port int, on bool) error {
	return nil
}
func (f *fakeReco) AddDataFormat(ctx context.Context, s string, p url.Values) error {
	f.adds["dataformat"]++
	return nil
}
func (f *fakeReco) ModDataFormat(ctx context.Context, s string, p url.Values) error {
	f.mods["dataformat"]++
	return nil
}
func (f *fakeReco) AddTriggeringLogic(ctx context.Context, s string, p url.Values) error {
	f.adds["trigger"]++
	return nil
}
func (f *fakeReco) ModTriggeringLogic(ctx context.Context, s string, p url.Values) error {
	f.mods["trigger"]++
	return nil
}
func (f *fakeReco) AddResultantAction(ctx context.Context, s string, p url.Values) error {
	f.adds["action"]++
	return nil
}
func (f *fakeReco) ModResultantAction(ctx context.Context, s string, p url.Values) error {
	f.mods["action"]++
	return nil
}
func (f *fakeReco) AddEvent(ctx context.Context, s string, p url.Values) error {
	f.adds["event"]++
	return nil
}
func (f *fakeReco) ModEvent(ctx context.Context, s string, p url.Values) error {
	f.mods["event"]++
	return nil
}
func (f *fakeReco) ListHeartBeat(ctx context.Context, s string) (map[string]EntityRow, error) {
	f.heartbeatLists++
	return f.rows["heartbeat"], f.heartbeatListErr
}
func (f *fakeReco) AddHeartBeat(ctx context.Context, s string, p url.Values) error {
	if f.heartbeatAddErr != nil {
		return f.heartbeatAddErr
	}
	f.adds["heartbeat"]++
	return nil
}
func (f *fakeReco) ModHeartBeat(ctx context.Context, s string, p url.Values) error {
	f.mods["heartbeat"]++
	return nil
}

func TestReconcileCreatesWhenAbsent(t *testing.T) {
	f := newFakeReco()
	changed, err := reconcileGolden(context.Background(), "sid", f, 2)
	if err != nil || !changed {
		t.Fatalf("want changed=true err=nil, got changed=%v err=%v", changed, err)
	}
	for _, k := range []string{"dataformat", "trigger", "action", "event"} {
		if f.adds[k] != 1 {
			t.Errorf("expected one add for %s, got %d", k, f.adds[k])
		}
	}
	if f.totalWrites() != 4 {
		t.Errorf("expected exactly 4 writes (one add each, no heartbeat), got %d", f.totalWrites())
	}
}

func TestReconcileHeartbeatCreatesWhenAbsent(t *testing.T) {
	f := newFakeReco()
	changed, err := reconcileHeartbeat(context.Background(), "sid", f)
	if err != nil || !changed {
		t.Fatalf("want changed=true err=nil, got changed=%v err=%v", changed, err)
	}
	if f.adds["dataformat"] != 1 || f.adds["heartbeat"] != 1 || f.totalWrites() != 2 {
		t.Errorf("expected the format and the heartbeat added and nothing else, got adds=%v mods=%v", f.adds, f.mods)
	}
}

func TestReconcileHeartbeatNoOpWhenMatches(t *testing.T) {
	f := newMatchingFake(2)
	changed, err := reconcileHeartbeat(context.Background(), "sid", f)
	if err != nil || changed {
		t.Fatalf("want changed=false err=nil, got changed=%v err=%v", changed, err)
	}
	if f.totalWrites() != 0 {
		t.Fatalf("a matching heartbeat pair must produce zero writes, got adds=%v mods=%v", f.adds, f.mods)
	}
}

func TestReconcileNoOpWhenMatches(t *testing.T) {
	f := newMatchingFake(2)
	changed, err := reconcileGolden(context.Background(), "sid", f, 2)
	if err != nil || changed {
		t.Fatalf("want changed=false err=nil, got changed=%v err=%v", changed, err)
	}
	if f.totalWrites() != 0 {
		t.Fatalf("converged reader must produce zero writes, got %d (adds=%v mods=%v)", f.totalWrites(), f.adds, f.mods)
	}
}

func TestReconcileModsOnDrift(t *testing.T) {
	// Structural drift (wrong operProfile_id) must trigger a mod.
	f := newMatchingFake(2)
	f.rows["event"][NameEvent]["operProfile_id"] = "SomeOtherProfile" // structural drift
	changed, err := reconcileGolden(context.Background(), "sid", f, 2)
	if err != nil || !changed {
		t.Fatalf("want changed=true, got changed=%v err=%v", changed, err)
	}
	if f.mods["event"] != 1 || f.adds["event"] != 0 {
		t.Fatalf("expected one event mod (no add), got mods=%v adds=%v", f.mods, f.adds)
	}
	if f.totalWrites() != 1 {
		t.Fatalf("only the drifted event should be written, got %d total", f.totalWrites())
	}
}

func TestReconcileNoOpWhenOnlyDedupOrAntDiffDiffers(t *testing.T) {
	// dedup/antDiff are customer-editable (TRA-1003): reconcile must NOT
	// revert them on restart (they are not structural drift).
	f := newMatchingFake(2)
	f.rows["event"][NameEvent]["duplicateEliminationWindow"] = "5000"
	f.rows["event"][NameEvent]["antennaDifferentiation"] = "false"
	changed, err := reconcileGolden(context.Background(), "sid", f, 2)
	if err != nil {
		t.Fatalf("reconcileGolden: %v", err)
	}
	if changed {
		t.Error("dedup/antDiff change must NOT trigger a reconcile write (customer-editable knobs)")
	}
	if f.mods["event"] != 0 {
		t.Errorf("expected zero event mods, got %d", f.mods["event"])
	}
}

func TestVerifyServer(t *testing.T) {
	f := newMatchingFake(2)
	if err := verifyServer(context.Background(), "sid", f); err != nil {
		t.Fatalf("present server must verify, got %v", err)
	}
	noServer := newMatchingFake(2)
	delete(noServer.servers, NameMQTTServer)
	// A near-miss (triple-space typo) must NOT satisfy the exact match, and must be
	// surfaced in the error so the operator spots it.
	noServer.servers["TrakRF mqtt-rpc MQTT   Server"] = EntityRow{"server_id": "TrakRF mqtt-rpc MQTT   Server"}
	err := verifyServer(context.Background(), "sid", noServer)
	if err == nil {
		t.Fatal("missing CloudServer must fail verify")
	}
	if !errors.Is(err, ErrMissingCloudServer) {
		t.Errorf("missing CloudServer must satisfy errors.Is(ErrMissingCloudServer); got %v", err)
	}
	if !strings.Contains(err.Error(), "TrakRF mqtt-rpc MQTT   Server") {
		t.Errorf("error must list present CloudServers (the near-miss) for operator hint; got %v", err)
	}
}

func TestEnsureProfileCreatesWhenAbsent(t *testing.T) {
	f := newMatchingFake(2)
	delete(f.profiles, NameProfile) // profile absent -> daemon creates it
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 4}, rec: f, ops: f}
	if err := a.ensureProfile(context.Background()); err != nil {
		t.Fatalf("ensureProfile: %v", err)
	}
	if f.createProfileCalls != 1 {
		t.Fatalf("absent profile must be created once, got %d", f.createProfileCalls)
	}
	if len(f.servletPorts) != 1 || f.servletPorts[0] != 1 {
		t.Fatalf("created profile must enable antenna 1 via servlet, got ports %v", f.servletPorts)
	}
}

func TestEnsureProfileHandsOffWhenPresent(t *testing.T) {
	f := newMatchingFake(2) // profile present
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 4}, rec: f, ops: f}
	if err := a.ensureProfile(context.Background()); err != nil {
		t.Fatalf("ensureProfile: %v", err)
	}
	if f.createProfileCalls != 0 || f.servletPorts != nil {
		t.Fatalf("existing profile must be left untouched, got creates=%d servletPorts=%v", f.createProfileCalls, f.servletPorts)
	}
}

func TestAdapterReconcileNoOpStillRearms(t *testing.T) {
	// Even a converged (no-drift) reconcile must re-arm: the CS463 does not reliably
	// auto-start inventory, so the daemon arms defensively on every startup.
	f := newMatchingFake(2) // converged: no drift
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2, EventID: "ignored"}, rec: f, ops: f}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if f.totalWrites() != 0 || f.heartbeatLists != 0 { // the heartbeat is its own step
		t.Fatalf("no-op reconcile must not write entities or touch the heartbeat, got %d writes, %d heartbeat lists", f.totalWrites(), f.heartbeatLists)
	}
	if len(f.enableSeq) != 2 || f.enableSeq[0] != false || f.enableSeq[1] != true {
		t.Fatalf("startup reconcile must always re-arm (disable, enable); got %v", f.enableSeq)
	}
}

// A profile made before the daemon set the fault-recovery settings gets them
// from the reconcile, on the antennas it already has.
func TestAdapterReconcileTurnsOnFaultRecovery(t *testing.T) {
	f := newMatchingFake(2)
	f.active = Profile{Attrs: map[string]string{"antenna_port": "2"}, Powers: map[int]float64{2: 25}}
	saved := filepath.Join(t.TempDir(), "OperationProfile")
	if err := os.WriteFile(saved, []byte(`[{"profileId":"`+NameProfile+`","enableAntenna":[false,true]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2, ProfileFile: saved}, rec: f, ops: f}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if err := a.EnsureFaultRecovery(context.Background()); err != nil {
		t.Fatalf("EnsureFaultRecovery: %v", err)
	}
	if a.cfg.EventID != NameEvent {
		t.Errorf("EventID = %q, want the event the reconcile armed", a.cfg.EventID)
	}
	if len(f.servletPorts) != 1 || f.servletPorts[0] != 2 {
		t.Errorf("profile written with antennas %v, want [2]", f.servletPorts)
	}
}

func TestAdapterReconcileRearmsWhenChanged(t *testing.T) {
	f := newMatchingFake(2)
	f.rows["event"][NameEvent]["operProfile_id"] = "SomeOtherProfile" // structural drift -> mod
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2, EventID: "ignored"}, rec: f, ops: f}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	// re-arm = disable then enable, on the golden event.
	if len(f.enableSeq) != 2 || f.enableSeq[0] != false || f.enableSeq[1] != true {
		t.Fatalf("changed reconcile must re-arm (disable, enable); got %v", f.enableSeq)
	}
}

func TestAdapterReconcileFailsOnMissingServer(t *testing.T) {
	f := newMatchingFake(2)
	delete(f.servers, NameMQTTServer)
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2}, rec: f, ops: f}
	if err := a.Reconcile(context.Background()); err == nil {
		t.Fatal("reconcile must fail when the hand-crafted CloudServer is absent")
	}
	if f.totalWrites() != 0 {
		t.Fatalf("must not write entities when verify fails, got %d", f.totalWrites())
	}
}

func TestAdapterReconcileBusyReader(t *testing.T) {
	f := newMatchingFake(2)
	f.holderIP = "192.168.50.9"
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2}, rec: f, ops: f}
	if err := a.Reconcile(context.Background()); err == nil {
		t.Fatal("reconcile must fail when the reader is busy (single-session lock)")
	}
}

func TestAdapterReconcileUnsupportedOps(t *testing.T) {
	// an adapter whose ops do not satisfy reconcileOps cannot reconcile.
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2}}
	if err := a.Reconcile(context.Background()); err == nil {
		t.Fatal("reconcile must error when rec is nil")
	}
}

func TestEnsureProfileArmsTheConfiguredAntenna(t *testing.T) {
	// A CS203X has no port 1: its internal antenna is port 4.
	f := newMatchingFake(2)
	delete(f.profiles, NameProfile)
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 4, DefaultAntenna: 4}, rec: f, ops: f}
	if err := a.ensureProfile(context.Background()); err != nil {
		t.Fatalf("ensureProfile: %v", err)
	}
	if f.createProfilePort != 4 {
		t.Errorf("profile created on port %d, want 4", f.createProfilePort)
	}
	if len(f.servletPorts) != 1 || f.servletPorts[0] != 4 {
		t.Errorf("servlet must enable only port 4, got %v", f.servletPorts)
	}
}

func TestReconcileTurnsADisabledHeartbeatBackOn(t *testing.T) {
	f := newMatchingFake(2)
	f.rows["heartbeat"][NameHeartbeat]["enable"] = "false"
	changed, err := reconcileHeartbeat(context.Background(), "sid", f)
	if err != nil || !changed {
		t.Fatalf("want changed=true, got changed=%v err=%v", changed, err)
	}
	if f.mods["heartbeat"] != 1 || f.totalWrites() != 1 {
		t.Fatalf("expected one heartbeat mod and nothing else, got mods=%v adds=%v", f.mods, f.adds)
	}
}

func TestAdapterReconcileWritesTheReadChainAndTheHeartbeat(t *testing.T) {
	f := newFakeReco()
	f.servers[NameMQTTServer] = EntityRow{"server_id": NameMQTTServer, "type": "MQTT"}
	f.profiles[NameProfile] = true
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2}, rec: f, ops: f}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if err := a.ReconcileHeartbeat(context.Background()); err != nil {
		t.Fatalf("ReconcileHeartbeat: %v", err)
	}
	// two data formats: the reads format and the heartbeat's own
	for k, want := range map[string]int{"dataformat": 2, "trigger": 1, "action": 1, "event": 1, "heartbeat": 1} {
		if f.adds[k] != want {
			t.Errorf("expected %d add(s) for %s, got %d", want, k, f.adds[k])
		}
	}
}

func TestAdapterReconcileHeartbeatRefusedKeepsReads(t *testing.T) {
	// A web user without the heartbeat right: the heartbeat list is refused.
	f := newFakeReco()
	f.servers[NameMQTTServer] = EntityRow{"server_id": NameMQTTServer, "type": "MQTT"}
	f.profiles[NameProfile] = true
	f.heartbeatListErr = errors.New("cs463: listHeartBeat failed: Error: No authorization access right!")
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2}, rec: f, ops: f}
	if err := a.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if err := a.ReconcileHeartbeat(context.Background()); err != nil {
		t.Fatalf("a refused heartbeat is logged, not returned (a retry cannot grant the right), got %v", err)
	}
	if len(f.enableSeq) != 2 || f.enableSeq[0] != false || f.enableSeq[1] != true {
		t.Fatalf("the event must still be re-armed (disable, enable); got %v", f.enableSeq)
	}
	for _, k := range []string{"trigger", "action", "event"} {
		if f.adds[k] != 1 {
			t.Errorf("read chain must still be written: expected one add for %s, got %d", k, f.adds[k])
		}
	}
	if f.adds["heartbeat"] != 0 || f.mods["heartbeat"] != 0 {
		t.Errorf("no heartbeat write expected after a refused list, got adds=%v mods=%v", f.adds, f.mods)
	}
}

func TestAdapterReconcileHeartbeatWriteRefusedKeepsReads(t *testing.T) {
	f := newMatchingFake(2)
	delete(f.rows["heartbeat"], NameHeartbeat) // absent, so the reconcile tries an add
	f.heartbeatAddErr = errors.New("cs463: addHeartBeat failed: Error: No authorization access right!")
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2}, rec: f, ops: f}
	if err := a.ReconcileHeartbeat(context.Background()); err != nil {
		t.Fatalf("a refused heartbeat write is logged, not returned, got %v", err)
	}
}

func TestAdapterReconcileHeartbeatTimeoutIsReturnedWithoutRearm(t *testing.T) {
	// The context ends during the heartbeat calls: not a refusal, so the caller
	// must see an error and retry, with inventory left alone. (The fake ignores ctx.)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := newMatchingFake(2)
	f.heartbeatListErr = ctx.Err()
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2}, rec: f, ops: f}
	if err := a.ReconcileHeartbeat(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("a heartbeat failure on a dead context must be returned, got %v", err)
	}
	if len(f.enableSeq) != 0 {
		t.Fatalf("the heartbeat step must never touch the event; got %v", f.enableSeq)
	}
}

func TestAdapterReconcileReadChainFailureSkipsHeartbeat(t *testing.T) {
	f := newMatchingFake(2)
	f.eventListErr = errors.New("boom")
	a := &Adapter{cfg: AdapterConfig{AntennaCount: 2}, rec: f, ops: f}
	err := a.Reconcile(context.Background())
	if err == nil || !errors.Is(err, f.eventListErr) {
		t.Fatalf("a read-chain failure must be returned, got %v", err)
	}
	if f.heartbeatLists != 0 || len(f.enableSeq) != 0 {
		t.Fatalf("nothing may follow a read-chain failure, got heartbeat lists=%d enableSeq=%v", f.heartbeatLists, f.enableSeq)
	}
}
