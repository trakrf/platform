package ingest

import (
	"fmt"
	"os"
	"time"
)

// Config controls the MQTT subscriber. An empty URL disables it entirely
// (keeps local dev, tests, and pre-cutover prod inert).
type Config struct {
	URL      string // mqtts://user:pass@host:port  (MQTT_URL)
	ClientID string // base client id (MQTT_CLIENT_ID); subscriber appends a per-process suffix

	// Silence after which a device counts as offline (Go durations, above zero).
	GatewayThreshold time.Duration // DEVICE_GATEWAY_THRESHOLD, default 5m
	ReaderThreshold  time.Duration // DEVICE_READER_THRESHOLD, default 90s
}

// brokerWaitTimeout bounds a subscribe or unsubscribe: paho can leave its token
// open forever. A single-topic caller holds the registry lock, and the bulk
// subscribe on connect must not hold back the liveness Resume.
var brokerWaitTimeout = 10 * time.Second

// Enabled reports whether the subscriber should start.
func (c Config) Enabled() bool { return c.URL != "" }

// ConfigFromEnv reads the MQTT subscriber config from the environment.
//
// TRA-922: MQTT_TOPIC is retired. The subscriber no longer uses a static
// subscription filter — it subscribes to exactly the registered publish_topics
// (data-driven, via the topicroute registry), so there is no topic to configure.
//
// A threshold that does not parse as a duration, or is 0 or less, is an error.
func ConfigFromEnv() (Config, error) {
	c := Config{
		URL:      os.Getenv("MQTT_URL"),
		ClientID: os.Getenv("MQTT_CLIENT_ID"),
	}
	if c.ClientID == "" {
		c.ClientID = "trakrf-subscriber"
	}
	var err error
	if c.GatewayThreshold, err = thresholdFromEnv("DEVICE_GATEWAY_THRESHOLD", 5*time.Minute); err != nil {
		return Config{}, err
	}
	if c.ReaderThreshold, err = thresholdFromEnv("DEVICE_READER_THRESHOLD", 90*time.Second); err != nil {
		return Config{}, err
	}
	return c, nil
}

func thresholdFromEnv(name string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s %q: %w", name, v, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s %q: must be greater than zero", name, v)
	}
	return d, nil
}
