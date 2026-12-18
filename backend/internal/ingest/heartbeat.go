package ingest

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/storage"
)

// rule says how liveness treats one device. The zero value is "not tracked".
type rule struct {
	Tracked       bool
	HeartbeatOnly bool // false: any message counts as a signal
	Threshold     time.Duration
}

// ruleFor maps a registry route to its liveness rule. A device type that has
// no rule here is not tracked.
func ruleFor(r storage.ScanRoute, cfg Config) rule {
	if !r.IsActive {
		return rule{}
	}
	switch r.DeviceType {
	case scandevice.DeviceTypeGLS10, scandevice.DeviceTypeMK107, scandevice.DeviceTypeESP32BLE:
		return rule{Tracked: true, Threshold: cfg.GatewayThreshold}
	case scandevice.DeviceTypeCS463:
		if r.FirstHeartbeatAt == nil {
			return rule{}
		}
		return rule{Tracked: true, HeartbeatOnly: true, Threshold: cfg.ReaderThreshold}
	}
	return rule{}
}

// isCS463Heartbeat reports whether a CS463 payload is a heartbeat: valid JSON
// whose heartBeatFlag is true. It runs on the MQTT callback for every CS463
// message, so a cheap byte search comes first. A read has no heartBeatFlag
// bytes and skips the decode. Known limit: a key written with a JSON Unicode
// escape is not seen as a heartbeat. The byte search is case-sensitive but the
// decoder matches keys without regard to case, so a flag key in another case
// counts only if the bytes heartBeatFlag also appear somewhere in the payload.
// If the exact key and a key in another case are both present, the later one
// wins.
func isCS463Heartbeat(payload []byte) bool {
	if !bytes.Contains(payload, []byte("heartBeatFlag")) {
		return false
	}
	var m struct {
		Flag bool `json:"heartBeatFlag"`
	}
	return json.Unmarshal(payload, &m) == nil && m.Flag
}
