package ingest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigEnabled(t *testing.T) {
	assert.False(t, Config{URL: ""}.Enabled())
	assert.True(t, Config{URL: "mqtts://x"}.Enabled())
}

func TestConfigFromEnvDefaults(t *testing.T) {
	t.Setenv("MQTT_URL", "mqtts://u:p@host:8883")
	t.Setenv("MQTT_CLIENT_ID", "")
	t.Setenv("DEVICE_GATEWAY_THRESHOLD", "")
	t.Setenv("DEVICE_READER_THRESHOLD", "")
	c, err := ConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, "mqtts://u:p@host:8883", c.URL)
	assert.Equal(t, "trakrf-subscriber", c.ClientID)
	assert.Equal(t, 5*time.Minute, c.GatewayThreshold)
	assert.Equal(t, 90*time.Second, c.ReaderThreshold)
}

func TestConfigFromEnvOverrides(t *testing.T) {
	t.Setenv("MQTT_URL", "mqtts://u:p@host:8883")
	t.Setenv("MQTT_CLIENT_ID", "custom-id")
	t.Setenv("DEVICE_GATEWAY_THRESHOLD", "7m")
	t.Setenv("DEVICE_READER_THRESHOLD", "45s")
	c, err := ConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, "custom-id", c.ClientID)
	assert.Equal(t, 7*time.Minute, c.GatewayThreshold)
	assert.Equal(t, 45*time.Second, c.ReaderThreshold)
}

func TestConfigFromEnvRejectsBadThreshold(t *testing.T) {
	for _, name := range []string{"DEVICE_GATEWAY_THRESHOLD", "DEVICE_READER_THRESHOLD"} {
		for _, bad := range []string{"soon", "5", "0s", "-1m"} {
			t.Run(name+"="+bad, func(t *testing.T) {
				t.Setenv(name, bad)
				_, err := ConfigFromEnv()
				require.Error(t, err)
				assert.Contains(t, err.Error(), name)
			})
		}
	}
}
