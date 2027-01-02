package readerd

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

type retained struct {
	topic string
	doc   readerrpc.StatusDoc
}

func captureRetained(t *testing.T, d *Daemon) *[]retained {
	t.Helper()
	var got []retained
	d.publishRetained = func(topic string, b []byte) error {
		var doc readerrpc.StatusDoc
		require.NoError(t, json.Unmarshal(b, &doc))
		got = append(got, retained{topic, doc})
		return nil
	}
	return &got
}

func TestSetHealth_PublishesRetainedStatusWithHealth(t *testing.T) {
	d := newTestDaemon(&fakeAdapter{})
	got := captureRetained(t, d)

	d.SetHealth(readerrpc.Health{API: readerrpc.APIDegraded, Wedged: true})

	require.Len(t, *got, 1)
	assert.Equal(t, "trakrf.id/cs463-212/status", (*got)[0].topic)
	doc := (*got)[0].doc
	assert.True(t, doc.Online)
	require.NotNil(t, doc.Health)
	assert.True(t, doc.Health.Wedged)
	assert.Equal(t, readerrpc.APIDegraded, doc.Health.API)

	// A reconnect republishes the same health, not a bare online flag.
	var online readerrpc.StatusDoc
	require.NoError(t, json.Unmarshal(d.onlinePayload(), &online))
	require.NotNil(t, online.Health)
	assert.True(t, online.Health.Wedged)
}

// systemctl reboot SIGTERMs the daemon, and Stop republishes the offline
// document. That must not overwrite the reason the reboot was announced with.
func TestOfflinePayload_KeepsReason(t *testing.T) {
	d := newTestDaemon(&fakeAdapter{})
	got := captureRetained(t, d)

	d.GoingDown(readerrpc.StatusReasonAutoRecovery)
	require.Len(t, *got, 1)
	assert.False(t, (*got)[0].doc.Online)
	assert.Equal(t, readerrpc.StatusReasonAutoRecovery, (*got)[0].doc.Reason)

	var stop readerrpc.StatusDoc
	require.NoError(t, json.Unmarshal(d.offlinePayload(), &stop))
	assert.False(t, stop.Online)
	assert.Equal(t, readerrpc.StatusReasonAutoRecovery, stop.Reason)

	// Health that changes on the way down stays offline.
	d.SetHealth(readerrpc.Health{API: readerrpc.APIDegraded})
	assert.False(t, (*got)[len(*got)-1].doc.Online)
}

// A daemon in a restart loop shows from outside: each new process publishes a
// higher count. A count the reader could not keep is left out, not sent as 0.
func TestStatusDoc_CarriesDaemonStarts(t *testing.T) {
	d := newTestDaemon(&fakeAdapter{})
	assert.NotContains(t, string(d.onlinePayload()), "daemon_starts")

	d.cfg.DaemonStarts = 3
	var doc readerrpc.StatusDoc
	require.NoError(t, json.Unmarshal(d.onlinePayload(), &doc))
	assert.Equal(t, 3, doc.DaemonStarts)
	assert.Contains(t, string(d.offlinePayload()), `"daemon_starts":3`)
}

func TestLastWillIsPlainOffline(t *testing.T) {
	assert.JSONEq(t, `{"online":false}`, string(lastWillPayload()))
}
