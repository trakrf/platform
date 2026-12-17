package ingest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/storage"
)

func TestRuleFor(t *testing.T) {
	cfg := Config{GatewayThreshold: 5 * time.Minute, ReaderThreshold: 90 * time.Second}
	seen := time.Now()
	gateway := rule{Tracked: true, Threshold: 5 * time.Minute}
	reader := rule{Tracked: true, HeartbeatOnly: true, Threshold: 90 * time.Second}

	tests := []struct {
		name  string
		route storage.ScanRoute
		want  rule
	}{
		{"inactive gateway", storage.ScanRoute{DeviceType: scandevice.DeviceTypeGLS10}, rule{}},
		{"inactive reader with heartbeat", storage.ScanRoute{DeviceType: scandevice.DeviceTypeCS463, FirstHeartbeatAt: &seen}, rule{}},
		{"gl_s10", storage.ScanRoute{DeviceType: scandevice.DeviceTypeGLS10, IsActive: true}, gateway},
		{"moko_mk107", storage.ScanRoute{DeviceType: scandevice.DeviceTypeMK107, IsActive: true}, gateway},
		{"esp32_ble_generic", storage.ScanRoute{DeviceType: scandevice.DeviceTypeESP32BLE, IsActive: true}, gateway},
		{"cs463 with first heartbeat", storage.ScanRoute{DeviceType: scandevice.DeviceTypeCS463, IsActive: true, FirstHeartbeatAt: &seen}, reader},
		{"cs463 without first heartbeat", storage.ScanRoute{DeviceType: scandevice.DeviceTypeCS463, IsActive: true}, rule{}},
		{"unknown type", storage.ScanRoute{DeviceType: scandevice.DeviceTypeCS108, IsActive: true}, rule{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ruleFor(tt.route, cfg))
		})
	}
}

func TestIsCS463Heartbeat(t *testing.T) {
	hb := loadFixture(t, "cs463_heartbeat.json")
	read := loadFixture(t, "cs463_read.json")
	multi := loadFixture(t, "cs463_read_multi.json")
	var doc map[string]any
	if err := json.Unmarshal(hb, &doc); err != nil {
		t.Fatal(err)
	}
	pretty, _ := json.MarshalIndent(doc, "", "  ")
	cat := func(a []byte, b string) []byte { return append(append([]byte{}, a...), b...) }

	tests := []struct {
		name    string
		payload []byte
		want    bool
	}{
		{"real heartbeat", hb, true},
		{"real read", read, false},
		{"real multi read", multi, false},
		{"flag false", []byte(`{"heartBeatFlag":false}`), false},
		{"bad json", []byte(`not json`), false},
		{"empty", []byte{}, false},
		{"nil", nil, false},
		{"space after colon", []byte(`{"heartBeatFlag": true}`), true},
		{"pretty printed", pretty, true},
		{"flag text in a string value", []byte(`{"rfidReaderName":"x \"heartBeatFlag\":true","heartBeatFlag":false}`), false},
		{"flag nested in tags", []byte(`{"tags":[{"heartBeatFlag":true}]}`), false},
		{"flag is string true", []byte(`{"heartBeatFlag":"true"}`), false},
		{"flag is 1", []byte(`{"heartBeatFlag":1}`), false},
		{"truncated heartbeat", hb[:len(hb)-1], false},
		{"heartbeat with trailing garbage", cat(hb, "xx"), false},
		{"read with trailing garbage", cat(read, "xx"), false},
		{"duplicate key false then true", []byte(`{"heartBeatFlag":false,"heartBeatFlag":true}`), true},
		{"duplicate key true then false", []byte(`{"heartBeatFlag":true,"heartBeatFlag":false}`), false},
		{"key in other case", []byte(`{"heartbeatflag":true}`), false},
		{"exact key then other case, decoder case rule", []byte(`{"heartBeatFlag":false,"HEARTBEATFLAG":true}`), true},
		{"flag true then wrong type", []byte(`{"heartBeatFlag":true,"heartBeatFlag":"x"}`), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isCS463Heartbeat(tt.payload))
		})
	}
}

// BenchmarkIsCS463Heartbeat shows why the byte check comes first: a read skips
// the decode, so its cost stays small even for a large message.
func BenchmarkIsCS463Heartbeat(b *testing.B) {
	// loadFixture takes *testing.T, so the benchmark reads the files itself.
	load := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join("..", "testutil", "fixtures", name))
		if err != nil {
			b.Fatal(err)
		}
		return data
	}
	var doc struct {
		Tags []json.RawMessage `json:"tags"`
	}
	if err := json.Unmarshal(load("cs463_read_multi.json"), &doc); err != nil {
		b.Fatal(err)
	}
	var tags []json.RawMessage
	for len(tags) < 50 {
		tags = append(tags, doc.Tags...)
	}
	large, err := json.Marshal(map[string]any{"sequenceNumber": 0, "rfidReaderName": "cs463-214", "numberOfTags": len(tags), "tags": tags})
	if err != nil {
		b.Fatal(err)
	}
	payloads := []struct {
		name string
		data []byte
	}{
		{"heartbeat", load("cs463_heartbeat.json")},
		{"read", load("cs463_read.json")},
		{"large_compact", large},
	}
	for _, p := range payloads {
		b.Run(p.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				isCS463Heartbeat(p.data)
			}
		})
	}
}
