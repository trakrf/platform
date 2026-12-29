package readerd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const multiServerCloudServer = `[
  {"serverId":"EMQX","type":"MQTT","path":"emqx.example.com","port":8883,"clientId":"cs463-999","username":"other","password":"OTHERPW","enableSSL":true,"serverCertFile":"emqx.pem","topic":"emqx/cs463-999/reads"},
  {"serverId":"TrakRF MQTT","type":"MQTT","path":"mqtt.preview.gke.trakrf.id","port":8883,"clientId":"cs463-212","username":"trakrf-mqtt","password":"PW with/special","enableSSL":true,"serverCertFile":"le-fullchain-plus-roots.pem","topic":"trakrf.id/cs463-212/reads"},
  {"serverId":"Some HTTP","type":"HTTP","path":"http.example.com","port":443}
]`

func TestParseCloudServer_PicksByServerID(t *testing.T) {
	bc, err := parseCloudServer([]byte(multiServerCloudServer), "TrakRF MQTT", "/opt/EmbeddedGlassFish/cert/CloudServer")
	if err != nil {
		t.Fatalf("parseCloudServer: %v", err)
	}

	// URL: mqtts (enableSSL true) with urlencoded creds.
	wantURL := "mqtts://trakrf-mqtt:PW%20with%2Fspecial@mqtt.preview.gke.trakrf.id:8883"
	if bc.URL != wantURL {
		t.Errorf("URL = %q, want %q", bc.URL, wantURL)
	}

	// BaseTopic: trailing /reads stripped.
	if bc.BaseTopic != "trakrf.id/cs463-212" {
		t.Errorf("BaseTopic = %q, want trakrf.id/cs463-212", bc.BaseTopic)
	}

	// RPCClientID must differ from the reader's own clientId.
	if bc.RPCClientID != "cs463-212-rpc" {
		t.Errorf("RPCClientID = %q, want cs463-212-rpc", bc.RPCClientID)
	}
	if bc.RPCClientID == "cs463-212" {
		t.Error("RPCClientID must differ from reader clientId")
	}

	// CACertPath: <certDir>/<serverId>/<serverCertFile>.
	wantCert := "/opt/EmbeddedGlassFish/cert/CloudServer/TrakRF MQTT/le-fullchain-plus-roots.pem"
	if bc.CACertPath != wantCert {
		t.Errorf("CACertPath = %q, want %q", bc.CACertPath, wantCert)
	}
}

func TestParseCloudServer_PlainMQTTWhenSSLDisabled(t *testing.T) {
	// A plaintext broker (the demo-box local Mosquitto) has enableSSL=false. Even
	// when a stale serverCertFile lingers in the entry, the daemon must NOT try to
	// load a CA cert — there is no TLS — or it fatals at startup.
	data := `[{"serverId":"TrakRF MQTT","type":"MQTT","path":"host","port":1883,"clientId":"c1","username":"u","password":"p","enableSSL":false,"serverCertFile":"x.pem","topic":"a/b/reads"}]`
	bc, err := parseCloudServer([]byte(data), "TrakRF MQTT", "/certs")
	if err != nil {
		t.Fatalf("parseCloudServer: %v", err)
	}
	if !strings.HasPrefix(bc.URL, "mqtt://") {
		t.Errorf("expected mqtt:// scheme, got %q", bc.URL)
	}
	if bc.CACertPath != "" {
		t.Errorf("CACertPath = %q, want empty (no TLS on a plaintext broker)", bc.CACertPath)
	}
}

func TestParseCloudServer_SSLWithoutCertFileUsesSystemRoots(t *testing.T) {
	// SSL enabled but no serverCertFile: connect over TLS using the system root
	// pool (empty CACertPath), not a bogus "<certDir>/<serverId>/" path.
	data := `[{"serverId":"TrakRF MQTT","type":"MQTT","path":"host","port":8883,"clientId":"c1","username":"u","password":"p","enableSSL":true,"serverCertFile":"","topic":"a/b/reads"}]`
	bc, err := parseCloudServer([]byte(data), "TrakRF MQTT", "/certs")
	if err != nil {
		t.Fatalf("parseCloudServer: %v", err)
	}
	if !strings.HasPrefix(bc.URL, "mqtts://") {
		t.Errorf("expected mqtts:// scheme, got %q", bc.URL)
	}
	if bc.CACertPath != "" {
		t.Errorf("CACertPath = %q, want empty (system roots)", bc.CACertPath)
	}
}

func TestParseCloudServer_NotFound(t *testing.T) {
	_, err := parseCloudServer([]byte(multiServerCloudServer), "Nonexistent", "/certs")
	if err == nil {
		t.Fatal("expected error for missing serverId")
	}
}

const eventList = `[
  {"eventId":"HTTP","profileId":"X","enable":false},
  {"eventId":"MQTT","profileId":"TrakRF","enable":true},
  {"eventId":"Other","profileId":"Y","enable":false}
]`

func TestParseEnabledEvent(t *testing.T) {
	id, err := parseEnabledEvent([]byte(eventList))
	if err != nil {
		t.Fatalf("parseEnabledEvent: %v", err)
	}
	if id != "MQTT" {
		t.Errorf("eventId = %q, want MQTT", id)
	}
}

func TestParseEnabledEvent_NoneEnabled(t *testing.T) {
	data := `[{"eventId":"A","enable":false},{"eventId":"B","enable":false}]`
	_, err := parseEnabledEvent([]byte(data))
	if err == nil {
		t.Fatal("expected error when no event enabled")
	}
}

// brokerEnv sets the direct-broker envs so LoadConfig skips on-reader file reads.
func brokerEnv(t *testing.T) {
	t.Helper()
	t.Setenv("READERD_BROKER_URL", "mqtts://u:p@host:8883")
	t.Setenv("READERD_CA_CERT", "/x.pem")
	t.Setenv("READERD_BASE_TOPIC", "trakrf.id/r")
	t.Setenv("READERD_RPC_CLIENT_ID", "r-rpc")
	t.Setenv("READERD_EVENT_ID", "TrakRF mqtt-rpc Event")
}

// directBrokerEnv sets the direct-broker envs (so LoadConfig skips the on-reader
// CloudServer read) but leaves READERD_EVENT_ID UNSET, so EventID derivation goes
// through the EventList file path.
func directBrokerEnv(t *testing.T) {
	t.Helper()
	t.Setenv("READERD_BROKER_URL", "mqtts://u:p@host:8883")
	t.Setenv("READERD_CA_CERT", "/x.pem")
	t.Setenv("READERD_BASE_TOPIC", "trakrf.id/r")
	t.Setenv("READERD_RPC_CLIENT_ID", "r-rpc")
}

// writeEventList writes a temp EventList file and points READERD_EVENTLIST_FILE at it.
func writeEventList(t *testing.T, body string) {
	t.Helper()
	evFile := filepath.Join(t.TempDir(), "EventList")
	if err := os.WriteFile(evFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("READERD_EVENTLIST_FILE", evFile)
}

func TestEventID_FallsBackToGoldenWhenNoneEnabledAndReconcileOn(t *testing.T) {
	// From-scratch reader: all events deleted, so the EventList has no enabled
	// event. The startup reconcile is about to create+arm the golden event, so
	// LoadConfig must fall back to the golden event name rather than fataling
	// before reconcile can run.
	directBrokerEnv(t)
	writeEventList(t, `[{"eventId":"MQTT","enable":false}]`)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.EventID != defaultEventID {
		t.Errorf("EventID = %q, want golden fallback %q", cfg.EventID, defaultEventID)
	}
}

func TestEventID_FallsBackWhenEventListEmptyAndReconcileOn(t *testing.T) {
	// An empty array is what a fully-wiped reader's EventList looks like.
	directBrokerEnv(t)
	writeEventList(t, `[]`)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.EventID != defaultEventID {
		t.Errorf("EventID = %q, want golden fallback %q", cfg.EventID, defaultEventID)
	}
}

func TestEventID_NoneEnabledReconcileOffStillErrors(t *testing.T) {
	// Without reconcile nothing creates the golden event, so the missing-event
	// error still stands — don't paper over it.
	directBrokerEnv(t)
	t.Setenv("READERD_RECONCILE", "false")
	writeEventList(t, `[{"eventId":"MQTT","enable":false}]`)
	if _, err := LoadConfig(); err == nil {
		t.Error("no enabled event with reconcile off must still error")
	}
}

func TestEventID_MalformedEventListStillErrors(t *testing.T) {
	// A corrupt EventList file is a real fault — never silently fall back to golden.
	directBrokerEnv(t)
	writeEventList(t, `not json`)
	if _, err := LoadConfig(); err == nil {
		t.Error("malformed EventList must error even with reconcile on")
	}
}

func TestReconcileDefaultsOn(t *testing.T) {
	brokerEnv(t)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.Reconcile {
		t.Error("Reconcile should default on")
	}
}

func TestReconcileCanDisable(t *testing.T) {
	brokerEnv(t)
	t.Setenv("READERD_RECONCILE", "false")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Reconcile {
		t.Error("READERD_RECONCILE=false must disable reconcile")
	}
}

func TestReconcileInvalidErrors(t *testing.T) {
	brokerEnv(t)
	t.Setenv("READERD_RECONCILE", "notabool")
	if _, err := LoadConfig(); err == nil {
		t.Error("invalid READERD_RECONCILE must error")
	}
}

func TestHealthDefaults(t *testing.T) {
	brokerEnv(t)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.AutoRecover {
		t.Error("auto-recovery must default on")
	}
	if cfg.WedgeAfter != DefaultHealthPolicy().WedgeAfter {
		t.Errorf("WedgeAfter = %s, want the policy default", cfg.WedgeAfter)
	}
}

func TestHealthOverrides(t *testing.T) {
	brokerEnv(t)
	t.Setenv("READERD_AUTO_RECOVERY", "false")
	t.Setenv("READERD_WEDGE_AFTER", "10m")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.AutoRecover {
		t.Error("READERD_AUTO_RECOVERY=false must disable recovery actions")
	}
	if cfg.WedgeAfter != 10*time.Minute {
		t.Errorf("WedgeAfter = %s, want 10m", cfg.WedgeAfter)
	}
}

func TestLoadConfig_DirectBrokerHasNoCloudServerToCheck(t *testing.T) {
	brokerEnv(t)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CloudServer != nil {
		t.Fatalf("CloudServer = %+v, want nil for a directly configured broker", cfg.CloudServer)
	}
	if got := CloudServerFault(cfg.CloudServer, time.Now()); got != "" {
		t.Fatalf("CloudServerFault(nil) = %q, want empty", got)
	}
}

func TestLoadConfig_DiscoveredBrokerRecordsItsCloudServer(t *testing.T) {
	cs := filepath.Join(t.TempDir(), "CloudServer")
	if err := os.WriteFile(cs, []byte(multiServerCloudServer), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("READERD_CLOUDSERVER_FILE", cs)
	t.Setenv("READERD_CLOUDSERVER_ID", "TrakRF MQTT")
	t.Setenv("READERD_CERT_DIR", "/certs")
	t.Setenv("READERD_EVENT_ID", "TrakRF mqtt-rpc Event")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	want := CloudServerSource{File: cs, ServerID: "TrakRF MQTT", CertDir: "/certs"}
	if cfg.CloudServer == nil || *cfg.CloudServer != want {
		t.Fatalf("CloudServer = %+v, want %+v", cfg.CloudServer, want)
	}
}

func TestHealthInvalidValuesError(t *testing.T) {
	for _, kv := range [][2]string{
		{"READERD_AUTO_RECOVERY", "maybe"},
		{"READERD_WEDGE_AFTER", "soon"},
		// Shorter than a boot takes to serve would flag every boot as wedged.
		{"READERD_WEDGE_AFTER", "2m"},
	} {
		t.Run(kv[0]+"="+kv[1], func(t *testing.T) {
			brokerEnv(t)
			t.Setenv(kv[0], kv[1])
			if _, err := LoadConfig(); err == nil {
				t.Errorf("%s=%s must error", kv[0], kv[1])
			}
		})
	}
}

// TRA-1138: an ON with no pulse gets this on-time. 30 s by default; it may be
// shortened, never raised past the 60 s hard cap.
func TestGpoDefaultOn(t *testing.T) {
	brokerEnv(t)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.GpoDefaultOn != 30*time.Second {
		t.Errorf("GpoDefaultOn = %s, want 30s", cfg.GpoDefaultOn)
	}

	t.Setenv("READERD_GPO_DEFAULT_ON", "20s")
	if cfg, err = LoadConfig(); err != nil || cfg.GpoDefaultOn != 20*time.Second {
		t.Errorf("READERD_GPO_DEFAULT_ON=20s gave %s, %v; want 20s", cfg.GpoDefaultOn, err)
	}
}

func TestGpoDefaultOnInvalidValuesError(t *testing.T) {
	for _, v := range []string{"soon", "0s", "-5s", "61s", "5m"} {
		t.Run(v, func(t *testing.T) {
			brokerEnv(t)
			t.Setenv("READERD_GPO_DEFAULT_ON", v)
			if _, err := LoadConfig(); err == nil {
				t.Errorf("READERD_GPO_DEFAULT_ON=%s must error", v)
			}
		})
	}
}

// The reader model decides which antenna the first profile arms and which
// EventList file the vendor app keeps live. A CS203X has ports 3 (external) and
// 4 (internal) and no port 1; the bench unit kept its events in EventListCS203X.
func TestModel_DefaultsToCS463(t *testing.T) {
	brokerEnv(t)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ProfileFile != "/opt/EmbeddedGlassFish/config/OperationProfileCS463" {
		t.Errorf("ProfileFile = %q", cfg.ProfileFile)
	}
	if cfg.DefaultAntenna != 1 || cfg.FirstAntenna != 1 {
		t.Errorf("DefaultAntenna = %d, FirstAntenna = %d, want 1 and 1 for a CS463", cfg.DefaultAntenna, cfg.FirstAntenna)
	}
	if got := readerModels["cs463"].eventListFile; got != "/opt/EmbeddedGlassFish/config/EventListCS463" {
		t.Errorf("cs463 EventList file = %q", got)
	}
}

func TestModel_CS203XArmsItsInternalAntenna(t *testing.T) {
	brokerEnv(t)
	t.Setenv("READERD_MODEL", "cs203x")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ProfileFile != "/opt/EmbeddedGlassFish/config/OperationProfileCS203X" {
		t.Errorf("ProfileFile = %q", cfg.ProfileFile)
	}
	if cfg.DefaultAntenna != 4 || cfg.FirstAntenna != 3 {
		t.Errorf("DefaultAntenna = %d, FirstAntenna = %d, want 4 and 3 for a CS203X", cfg.DefaultAntenna, cfg.FirstAntenna)
	}
	if got := readerModels["cs203x"].eventListFile; got != "/opt/EmbeddedGlassFish/config/EventListCS203X" {
		t.Errorf("cs203x EventList file = %q", got)
	}
}

func TestModel_EventListFileStillOverridable(t *testing.T) {
	directBrokerEnv(t)
	t.Setenv("READERD_MODEL", "cs203x")
	writeEventList(t, `[{"eventId":"Mine","enable":true}]`)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.EventID != "Mine" {
		t.Errorf("EventID = %q, want the override file's enabled event", cfg.EventID)
	}
}

func TestModel_UnknownIsRefused(t *testing.T) {
	brokerEnv(t)
	t.Setenv("READERD_MODEL", "cs999")
	_, err := LoadConfig()
	if err == nil {
		t.Fatal("an unknown READERD_MODEL must stop the daemon, not fall back to a CS463")
	}
	for _, want := range []string{"cs999", "cs463", "cs203x"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

// The count is the highest port number. A CS203X's two antennas are 3 and 4, so
// 2 would leave the daemon with no port to write.
func TestAntennaCount_BelowTheFirstPortErrors(t *testing.T) {
	brokerEnv(t)
	t.Setenv("READERD_MODEL", "cs203x")
	t.Setenv("READERD_ANTENNA_COUNT", "2")
	if _, err := LoadConfig(); err == nil {
		t.Error("an antenna count below the model's first port must error")
	}
}
