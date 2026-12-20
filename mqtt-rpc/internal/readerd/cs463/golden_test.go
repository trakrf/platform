package cs463

import (
	"strings"
	"testing"
)

func cloneRow(r EntityRow) EntityRow {
	out := make(EntityRow, len(r))
	for k, v := range r {
		out[k] = v
	}
	return out
}

func TestGoldenEventParams(t *testing.T) {
	p := goldenEventParams()
	for k, want := range map[string]string{
		"event_id": NameEvent, "operProfile_id": NameProfile,
		"triggering_logic": NameTrigger, "resultant_action": NameAction,
		"exclusivity": "Non-exclusive", "duplicateEliminationWindow": "500",
		"antennaDifferentiation": "true", "enable": "true",
	} {
		if p.Get(k) != want {
			t.Errorf("event param %s = %q, want %q", k, p.Get(k), want)
		}
	}
}

func TestEventDrift(t *testing.T) {
	matching := EntityRow{
		"operProfile_id": NameProfile, "triggering_logic": NameTrigger,
		"resultant_action": NameAction, "exclusivity": "Non-exclusive",
		"duplicateEliminationWindow": "500", "antennaDifferentiation": "true", "enable": "true",
	}
	if eventDrift(matching) {
		t.Error("no drift expected when row matches golden")
	}
	// dedup/antDiff changes are customer-editable (TRA-1003): must NOT report drift.
	dedupChanged := cloneRow(matching)
	dedupChanged["duplicateEliminationWindow"] = "5000"
	if eventDrift(dedupChanged) {
		t.Error("no drift expected when only dedup window differs (customer-editable knob)")
	}
	antDiffChanged := cloneRow(matching)
	antDiffChanged["antennaDifferentiation"] = "false"
	if eventDrift(antDiffChanged) {
		t.Error("no drift expected when only antennaDifferentiation differs (customer-editable knob)")
	}
	// structural field changes must still report drift.
	wrongProfile := cloneRow(matching)
	wrongProfile["operProfile_id"] = "SomeOtherProfile"
	if !eventDrift(wrongProfile) {
		t.Error("drift expected when operProfile_id differs")
	}
	wrongTrigger := cloneRow(matching)
	wrongTrigger["triggering_logic"] = "SomeOtherTrigger"
	if !eventDrift(wrongTrigger) {
		t.Error("drift expected when triggering_logic differs")
	}
	disabled := cloneRow(matching)
	disabled["enable"] = "false"
	if !eventDrift(disabled) {
		t.Error("drift expected when enable=false")
	}
}

func TestGoldenDataFormatTrimmedNumeric(t *testing.T) {
	q := goldenDataFormatParams().Encode()
	for _, want := range []string{"RSSI_Number", "AntennaPort_Number", "TimeStampOfRead", "tagDataField"} {
		if !strings.Contains(q, want) {
			t.Errorf("golden data format missing %s in %s", want, q)
		}
	}
	if strings.Contains(q, "CapturePointName") || strings.Contains(q, "TimeZone") ||
		strings.Contains(q, "RFIDReaderName") {
		t.Errorf("trimmed format must drop CapturePointName/TimeZone/RFIDReaderName: %s", q)
	}
}

func TestDataFormatDrift(t *testing.T) {
	matching := EntityRow{
		"format": "JSON",
		"field1": "SequenceNumber", "label1": "sequenceNumber",
		"field2": "NumberOfTags", "label2": "numberOfTags",
		"field3": "TagDataList", "label3": "tags",
		"tagDataField1": "EPC", "tagDataLabel1": "epc",
		"tagDataField2": "TimeStampOfRead", "tagDataLabel2": "timeStampOfRead",
		"tagDataField3": "AntennaPort_Number", "tagDataLabel3": "antennaPort",
		"tagDataField4": "RSSI_Number", "tagDataLabel4": "rssi",
	}
	if dataFormatDrift(matching) {
		t.Error("no drift expected for golden-matching data format")
	}
	stringRSSI := cloneRow(matching)
	stringRSSI["tagDataField4"] = "RSSI" // string rssi instead of numeric
	if !dataFormatDrift(stringRSSI) {
		t.Error("drift expected when rssi field is not numeric RSSI_Number")
	}
	fat := cloneRow(matching)
	fat["tagDataField5"] = "CapturePointName"
	fat["tagDataLabel5"] = "capturePointName"
	if !dataFormatDrift(fat) {
		t.Error("drift expected when an extra (un-trimmed) tag field is present")
	}
}

func TestGoldenTriggerParams(t *testing.T) {
	p := goldenTriggerParams(4)
	if p.Get("mode") != "Trigger if RSSI larger than or equal to" {
		t.Errorf("trigger mode = %q, want RSSI gate", p.Get("mode"))
	}
	if p.Get("logic") != "-80" {
		t.Errorf("trigger logic (RSSI threshold) = %q, want -80", p.Get("logic"))
	}
	if p.Get("capturePoint") != "1,2,3,4" {
		t.Errorf("capturePoint = %q, want 1,2,3,4", p.Get("capturePoint"))
	}
}

func TestTriggerDrift(t *testing.T) {
	// list returns capture_point concatenated ("1234"); golden builds "1,2,3,4".
	matching := EntityRow{
		"mode": "Trigger if RSSI larger than or equal to", "logic": "-80", "capture_point": "1234",
	}
	if triggerDrift(matching, 4) {
		t.Error("no drift expected when mode + threshold + capture_point match (normalized)")
	}
	wrongMode := cloneRow(matching)
	wrongMode["mode"] = "Read Any Tags (any ID, 1 trigger per tag)"
	if !triggerDrift(wrongMode, 4) {
		t.Error("drift expected when trigger mode differs")
	}
	wrongThresh := cloneRow(matching)
	wrongThresh["logic"] = "-65"
	if !triggerDrift(wrongThresh, 4) {
		t.Error("drift expected when RSSI threshold differs")
	}
	missingAnt := cloneRow(matching)
	missingAnt["capture_point"] = "123"
	if !triggerDrift(missingAnt, 4) {
		t.Error("drift expected when capture_point misses an antenna")
	}
}

func TestActionDrift(t *testing.T) {
	matching := EntityRow{
		"server_id": NameMQTTServer, "data_format_id": NameDataFormat,
		"transport": "MQTT", "action_mode": "Low Latency Alert to Server",
	}
	if actionDrift(matching) {
		t.Error("no drift expected for golden-matching action")
	}
	// enum form of action_mode should also be accepted
	enumForm := cloneRow(matching)
	enumForm["action_mode"] = "LOW_LATENCY_ALERT_TO_SERVER"
	if actionDrift(enumForm) {
		t.Error("enum action_mode form should not be treated as drift")
	}
	wrongServer := cloneRow(matching)
	wrongServer["server_id"] = "Some Other Server"
	if !actionDrift(wrongServer) {
		t.Error("drift expected when server_id differs")
	}
}

func TestGoldenHeartbeatParams(t *testing.T) {
	p := goldenHeartbeatParams()
	for k, want := range map[string]string{
		"heart_beat_id": "TrakRF mqtt-rpc Heartbeat", "type": "MQTT", "interval": "30",
		"server_id": NameMQTTServer, "data_format_id": "TrakRF mqtt-rpc Heartbeat Format",
		"enableReset": "false", "enable": "true",
	} {
		if p.Get(k) != want {
			t.Errorf("heartbeat param %s = %q, want %q", k, p.Get(k), want)
		}
	}
}

func TestHeartbeatFormatDrift(t *testing.T) {
	matching := EntityRow{"format": "JSON"}
	q := goldenHeartbeatFormatParams()
	for k := range q {
		if strings.HasPrefix(k, "field") || strings.HasPrefix(k, "label") {
			matching[k] = q.Get(k)
		}
	}
	if len(matching) != 15 {
		t.Fatalf("want 7 field/label pairs plus format, got %d keys", len(matching))
	}
	if heartbeatFormatDrift(matching) {
		t.Error("no drift expected for the golden heartbeat format")
	}
	// A tag list makes the app publish the heartbeat as a read with one empty tag.
	withTags := cloneRow(matching)
	withTags["tagDataField1"], withTags["tagDataLabel1"] = "EPC", "epc"
	if !heartbeatFormatDrift(withTags) {
		t.Error("drift expected when the heartbeat format has a tag list")
	}
	extra := cloneRow(matching)
	extra["field8"], extra["label8"] = "TagDataList", "tags"
	if !heartbeatFormatDrift(extra) {
		t.Error("drift expected when an eighth field is present")
	}
	renamed := cloneRow(matching)
	renamed["label4"] = "heartbeat"
	if !heartbeatFormatDrift(renamed) {
		t.Error("drift expected when a label differs")
	}
}

func TestHeartbeatDrift(t *testing.T) {
	matching := EntityRow{
		"type": "MQTT", "interval": "30", "address": "", "server_id": NameMQTTServer,
		"data_format_id": NameHeartbeatFormat, "enableReset": "false", "resetPort": "ethernet",
		"tryBeforeReset": "5", "enable": "true",
	}
	for _, tc := range []struct {
		name, key, val string
		drift          bool
	}{
		{"matching", "type", "MQTT", false},
		{"type ignores case", "type", "mqtt", false},
		{"enable ignores case", "enable", "TRUE", false},
		{"type", "type", "ICMP", true},
		{"server", "server_id", "Some Other Server", true},
		{"format", "data_format_id", "Example Heart Beat Data Format", true},
		{"reads format", "data_format_id", NameDataFormat, true},
		{"disabled", "enable", "false", true},
		{"interval 60", "interval", "60", true},
		{"interval with no alert in reach", "interval", "999999999", true},
		{"address", "address", "192.0.2.1", false},
		{"enableReset", "enableReset", "true", false},
		{"resetPort", "resetPort", "wifi", false},
		{"tryBeforeReset", "tryBeforeReset", "9", false},
	} {
		row := cloneRow(matching)
		row[tc.key] = tc.val
		if got := heartbeatDrift(row); got != tc.drift {
			t.Errorf("%s: %s=%q drift = %v, want %v", tc.name, tc.key, tc.val, got, tc.drift)
		}
	}
}
