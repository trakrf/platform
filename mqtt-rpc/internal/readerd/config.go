package readerd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// Default on-reader file locations and identifiers. The reader's own EmbeddedGlassFish
// install owns these; the daemon auto-discovers its broker config from them so it
// shares one source of truth with the CloudServer connection the reader already uses.
const (
	defaultCloudServerFile = "/opt/EmbeddedGlassFish/config/CloudServer"
	defaultCertDir         = "/opt/EmbeddedGlassFish/cert/CloudServer"
	// defaultCloudServerID matches cs463.NameMQTTServer — the daemon both reads its
	// broker config from this pre-created entry and references it by name in the
	// golden chain. Existing readers provisioned under the old "TrakRF MQTT" name
	// must set READERD_CLOUDSERVER_ID until migrated.
	defaultCloudServerID = "TrakRF mqtt-rpc MQTT Server"
	// defaultEventID matches cs463.NameEvent — the golden event the startup
	// reconcile creates and arms. Used as the EventID fallback when a from-scratch
	// reader's EventList has no enabled event yet (see LoadConfig).
	defaultEventID      = "TrakRF mqtt-rpc Event"
	defaultAntennaCount = 4
)

// readerModel holds what differs between the CSL fixed readers the daemon runs
// on. Both run the same vendor software, which keeps one EventList per model on
// disk, and one file of profiles, and reads only its own.
type readerModel struct {
	eventListFile string
	profileFile   string
	// defaultAntenna is the port the first profile arms. A CS203X has ports 3
	// (external) and 4 (internal) and no port 1.
	defaultAntenna int
	// firstAntenna is the lowest port the reader has.
	firstAntenna int
}

// defaultModel keeps a reader installed before READERD_MODEL existed a CS463.
const defaultModel = "cs463"

var readerModels = map[string]readerModel{
	"cs463":  {eventListFile: "/opt/EmbeddedGlassFish/config/EventListCS463", profileFile: "/opt/EmbeddedGlassFish/config/OperationProfileCS463", defaultAntenna: 1, firstAntenna: 1},
	"cs203x": {eventListFile: "/opt/EmbeddedGlassFish/config/EventListCS203X", profileFile: "/opt/EmbeddedGlassFish/config/OperationProfileCS203X", defaultAntenna: 4, firstAntenna: 3},
}

// errNoEnabledEvent is returned by parseEnabledEvent when the EventList parses but
// contains no enabled event. LoadConfig treats this as recoverable (falls back to
// the golden event when reconcile is on) — distinct from a malformed-file error.
var errNoEnabledEvent = errors.New("readerd: no enabled event in EventList")

// BrokerConfig describes how the daemon connects to the MQTT broker for the RPC
// control channel.
type BrokerConfig struct {
	URL        string
	CACertPath string
	BaseTopic  string
	// ReadsTopic is the CloudServer entry's topic as the reader's app publishes
	// to it; its /reads suffix is optional.
	ReadsTopic  string
	RPCClientID string
}

// Config is the full daemon configuration.
type Config struct {
	Broker       BrokerConfig
	EventID      string
	AntennaCount int
	// DefaultAntenna is the port a newly created profile arms, from READERD_MODEL.
	DefaultAntenna int
	// FirstAntenna is the lowest port the reader has, from READERD_MODEL.
	FirstAntenna int
	// ProfileFile is the vendor's file of saved profiles, from READERD_MODEL.
	ProfileFile string
	// Reconcile, when true (default), runs the golden-config reconcile whenever
	// /API is healthy and the config is not yet applied (see Monitor).
	Reconcile bool
	// Version is the daemon build version, reported in capabilities and status.
	Version string
	// DaemonStarts is the count from CountStart, reported in status. 0 is not
	// known.
	DaemonStarts int
	// AutoRecover enables the wedge recovery actions (READERD_AUTO_RECOVERY,
	// default true). Off, the health monitor only reports. That suits a bench
	// that has to hold a wedge for diagnosis.
	AutoRecover bool
	// WedgeAfter is how long /API must stay unhealthy before it counts as
	// wedged (READERD_WEDGE_AFTER, a Go duration, at least minWedgeAfter).
	WedgeAfter time.Duration
	// CloudServer is where the broker config was discovered, for
	// CheckCloudServer. nil when READERD_BROKER_URL configured it directly.
	CloudServer *CloudServerSource
	// GpoDefaultOn is the on-time of a Gpo.Set ON that names no pulse
	// (READERD_GPO_DEFAULT_ON, a Go duration, default readerrpc.GpoDefaultOn,
	// at most readerrpc.GpoMaxOn).
	GpoDefaultOn time.Duration
	// CredentialSwitchTimeout is how long a new broker login has to answer an
	// rpc before the old one goes back (READERD_CRED_SWITCH_TIMEOUT, a Go
	// duration, default DefaultCredentialSwitchTimeout).
	CredentialSwitchTimeout time.Duration
}

// minWedgeAfter: a boot takes about 3 min to serve /API. A shorter grace would
// flag every boot as wedged.
const minWedgeAfter = 4 * time.Minute

// cloudServerEntry mirrors one object in the reader's CloudServer config array.
type cloudServerEntry struct {
	ServerID       string `json:"serverId"`
	Type           string `json:"type"`
	Path           string `json:"path"`
	Port           int    `json:"port"`
	ClientID       string `json:"clientId"`
	Username       string `json:"username"`
	Password       string `json:"password"`
	EnableSSL      bool   `json:"enableSSL"`
	ServerCertFile string `json:"serverCertFile"`
	Topic          string `json:"topic"`
}

// eventEntry mirrors one object in the reader's EventList config array.
type eventEntry struct {
	EventID string `json:"eventId"`
	Enable  bool   `json:"enable"`
}

// parseCloudServer selects the MQTT server identified by serverID from the reader's
// CloudServer config JSON and derives the broker connection from it. certDir is the
// base directory under which per-server CA certs live.
func parseCloudServer(data []byte, serverID, certDir string) (BrokerConfig, error) {
	var entries []cloudServerEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return BrokerConfig{}, fmt.Errorf("readerd: parse CloudServer: %w", err)
	}

	for _, e := range entries {
		if e.ServerID != serverID || e.Type != "MQTT" {
			continue
		}

		scheme := "mqtt"
		// CA cert only applies to a TLS broker that names an explicit cert file.
		// A plaintext broker (enableSSL=false — e.g. the demo-box local Mosquitto)
		// has no TLS, and a TLS broker with no serverCertFile uses the system root
		// pool; in both cases CACertPath stays empty so the daemon does not try to
		// load a (bogus) cert path and fatal at startup.
		caCertPath := ""
		if e.EnableSSL {
			scheme = "mqtts"
			if e.ServerCertFile != "" {
				caCertPath = filepath.Join(certDir, e.ServerID, e.ServerCertFile)
			}
		}
		u := &url.URL{
			Scheme: scheme,
			User:   url.UserPassword(e.Username, e.Password),
			Host:   e.Path + ":" + strconv.Itoa(e.Port),
		}

		baseTopic := strings.TrimSuffix(e.Topic, "/reads")

		return BrokerConfig{
			URL:         u.String(),
			CACertPath:  caCertPath,
			BaseTopic:   baseTopic,
			ReadsTopic:  e.Topic,
			RPCClientID: e.ClientID + "-rpc",
		}, nil
	}

	return BrokerConfig{}, fmt.Errorf("readerd: no MQTT CloudServer entry with serverId %q", serverID)
}

// parseEnabledEvent returns the eventId of the single enabled event in the reader's
// EventList config JSON.
func parseEnabledEvent(data []byte) (string, error) {
	var entries []eventEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return "", fmt.Errorf("readerd: parse EventList: %w", err)
	}
	for _, e := range entries {
		if e.Enable {
			return e.EventID, nil
		}
	}
	return "", errNoEnabledEvent
}

// LoadConfig builds the daemon Config from environment variables, falling back to
// auto-discovery from the reader's own EmbeddedGlassFish config files when the
// broker is not specified directly.
func LoadConfig() (Config, error) {
	var cfg Config

	// Model first: an unknown one must stop the daemon rather than run a CS203X
	// as a CS463, which arms an antenna it does not have and reports healthy.
	modelName := envOr("READERD_MODEL", defaultModel)
	model, ok := readerModels[modelName]
	if !ok {
		return Config{}, fmt.Errorf("readerd: unknown READERD_MODEL %q (want cs463 or cs203x)", modelName)
	}
	cfg.DefaultAntenna = model.defaultAntenna
	cfg.FirstAntenna = model.firstAntenna
	cfg.ProfileFile = model.profileFile

	// Broker: explicit env wins; else auto-discover from the reader's CloudServer.
	if directURL := os.Getenv("READERD_BROKER_URL"); directURL != "" {
		cfg.Broker = BrokerConfig{
			URL:         directURL,
			CACertPath:  os.Getenv("READERD_CA_CERT"),
			BaseTopic:   os.Getenv("READERD_BASE_TOPIC"),
			RPCClientID: os.Getenv("READERD_RPC_CLIENT_ID"),
		}
	} else {
		csFile := envOr("READERD_CLOUDSERVER_FILE", defaultCloudServerFile)
		serverID := envOr("READERD_CLOUDSERVER_ID", defaultCloudServerID)
		certDir := envOr("READERD_CERT_DIR", defaultCertDir)

		data, err := os.ReadFile(csFile)
		if err != nil {
			return Config{}, fmt.Errorf("readerd: read CloudServer file: %w", err)
		}
		bc, err := parseCloudServer(data, serverID, certDir)
		if err != nil {
			return Config{}, err
		}
		cfg.Broker = bc
		cfg.CloudServer = &CloudServerSource{File: csFile, ServerID: serverID, CertDir: certDir}
	}

	// Reconcile golden config on startup (default on). Determined before EventID
	// because the EventID fallback depends on whether reconcile will run.
	cfg.Reconcile = true
	if v := os.Getenv("READERD_RECONCILE"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("readerd: invalid READERD_RECONCILE %q: %w", v, err)
		}
		cfg.Reconcile = b
	}

	// EventID: explicit env wins; else the enabled event in the EventList. On a
	// from-scratch reader (all events deleted) the EventList has no enabled event
	// yet, but the startup reconcile is about to create+arm the golden event — so
	// fall back to its name rather than fataling before reconcile can run. Without
	// reconcile nothing creates the event, so the missing-event error still stands;
	// a malformed EventList is always fatal (never silently papered over).
	if ev := os.Getenv("READERD_EVENT_ID"); ev != "" {
		cfg.EventID = ev
	} else {
		evFile := envOr("READERD_EVENTLIST_FILE", model.eventListFile)
		data, err := os.ReadFile(evFile)
		if err != nil {
			return Config{}, fmt.Errorf("readerd: read EventList file: %w", err)
		}
		ev, err := parseEnabledEvent(data)
		switch {
		case errors.Is(err, errNoEnabledEvent) && cfg.Reconcile:
			ev = defaultEventID
		case err != nil:
			return Config{}, err
		}
		cfg.EventID = ev
	}

	cfg.AutoRecover = true
	if v := os.Getenv("READERD_AUTO_RECOVERY"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("readerd: invalid READERD_AUTO_RECOVERY %q: %w", v, err)
		}
		cfg.AutoRecover = b
	}
	cfg.WedgeAfter = DefaultHealthPolicy().WedgeAfter
	if v := os.Getenv("READERD_WEDGE_AFTER"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("readerd: invalid READERD_WEDGE_AFTER %q: %w", v, err)
		}
		if d < minWedgeAfter {
			return Config{}, fmt.Errorf("readerd: READERD_WEDGE_AFTER %s is shorter than a boot takes to serve (minimum %s)", d, minWedgeAfter)
		}
		cfg.WedgeAfter = d
	}
	cfg.GpoDefaultOn = readerrpc.GpoDefaultOn
	if v := os.Getenv("READERD_GPO_DEFAULT_ON"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("readerd: invalid READERD_GPO_DEFAULT_ON %q: %w", v, err)
		}
		if d <= 0 || d > readerrpc.GpoMaxOn {
			return Config{}, fmt.Errorf("readerd: READERD_GPO_DEFAULT_ON %s must be above 0 and at most the %s hard cap", d, readerrpc.GpoMaxOn)
		}
		cfg.GpoDefaultOn = d
	}

	if v := os.Getenv("READERD_CRED_SWITCH_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("readerd: invalid READERD_CRED_SWITCH_TIMEOUT %q: want a positive Go duration", v)
		}
		cfg.CredentialSwitchTimeout = d
	}

	// AntennaCount.
	cfg.AntennaCount = defaultAntennaCount
	if v := os.Getenv("READERD_ANTENNA_COUNT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("readerd: invalid READERD_ANTENNA_COUNT %q: %w", v, err)
		}
		cfg.AntennaCount = n
	}
	if cfg.AntennaCount < cfg.FirstAntenna {
		return Config{}, fmt.Errorf("readerd: READERD_ANTENNA_COUNT %d is below this model's first antenna port (%d); it is the highest port number", cfg.AntennaCount, cfg.FirstAntenna)
	}

	return cfg, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
