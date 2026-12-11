package presence

import (
	"encoding/json"
	"math"
	"time"

	"github.com/trakrf/platform/backend/internal/models/scandevice"
)

// Tuning is everything the layer uses for one scan point, after the tiers are
// collapsed (ADR 0028). Every value lives in a tier, never only in code.
type Tuning struct {
	Signal SignalTuning
	// AgeOut is how long a location may go unheard before the asset is no
	// longer heard there.
	AgeOut time.Duration
	// UncertainLeadDB: a live room leading the runner-up by less than this is
	// uncertain, and the record names the runner-up as the alternate.
	UncertainLeadDB float64
	// ConfidentLeadDB is the lead at which confidence reaches 1.
	ConfidentLeadDB float64
}

// Technologies. A device type maps to one; nothing else in the layer names one.
const (
	TechBLE = "ble"
	TechUHF = "uhf"
)

var bleDeviceTypes = map[string]bool{
	scandevice.DeviceTypeGLS10:    true,
	scandevice.DeviceTypeMK107:    true,
	scandevice.DeviceTypeESP32BLE: true,
}

// Technology returns the technology of a device type: BLE gateways, or UHF.
func Technology(deviceType string) string {
	if bleDeviceTypes[deviceType] {
		return TechBLE
	}
	return TechUHF
}

// systemAgeOut is geofence's system age-out (geofence.DefaultConfig LatchTTL),
// so a location with no output still ages out on the alarm's default.
const systemAgeOut = 60 * time.Second

// System is the system tier. window is arbitration's (ARBITRATION_WINDOW) and
// confidentLeadDB its margin: a lead the arbiter would act on is a confident one.
func System(window time.Duration, confidentLeadDB float64) Tuning {
	return Tuning{
		Signal:          SignalTuning{Window: window, MinReads: 1},
		AgeOut:          systemAgeOut,
		UncertainLeadDB: 3,
		ConfidentLeadDB: confidentLeadDB,
	}
}

// technologyDefaults is the technology tier. BLE has none: arbitration's
// environment config, the system tier, was tuned on BLE captures. UHF's window
// must cover a full antenna cycle, as crossing's 5 s window does.
var technologyDefaults = map[string]Overrides{
	TechUHF: {WindowSeconds: ip(5)},
}

func ip(v int) *int { return &v }

// Overrides is one tier's settings. A nil field leaves the tier below in place.
// JSON keys match the metadata objects that hold them: scan_points.metadata
// .presence and organizations.metadata.presence_defaults.
type Overrides struct {
	WindowSeconds *int
	MinReads      *int
	FloorDBm      *int
	OffsetDB      *int
	AgeOutSeconds *int
}

func (o Overrides) apply(t *Tuning) {
	if o.WindowSeconds != nil && *o.WindowSeconds > 0 {
		t.Signal.Window = time.Duration(*o.WindowSeconds) * time.Second
	}
	if o.MinReads != nil && *o.MinReads >= 1 {
		t.Signal.MinReads = *o.MinReads
	}
	if o.FloorDBm != nil {
		v := *o.FloorDBm
		t.Signal.FloorDBm = &v
	}
	if o.OffsetDB != nil {
		t.Signal.OffsetDB = *o.OffsetDB
	}
	if o.AgeOutSeconds != nil && *o.AgeOutSeconds > 0 {
		t.AgeOut = time.Duration(*o.AgeOutSeconds) * time.Second
	}
}

// Resolve collapses the tiers. Precedence, highest first: scan point, the
// location (the age-out of a presence-mode output there, nil if none), org,
// technology, system.
func Resolve(system Tuning, tech string, org Overrides, locationAgeOut *time.Duration, scanPoint Overrides) Tuning {
	t := system
	technologyDefaults[tech].apply(&t)
	org.apply(&t)
	if locationAgeOut != nil && *locationAgeOut > 0 {
		t.AgeOut = *locationAgeOut
	}
	scanPoint.apply(&t)
	return t
}

// ParseOverrides reads a tier from a JSON object (scan_points.metadata
// .presence). Anything malformed is ignored, field by field.
func ParseOverrides(raw []byte) Overrides {
	var m map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return Overrides{}
	}
	return overridesFromMap(m)
}

// OverridesFromMetadata reads the org tier from organizations.metadata.
func OverridesFromMetadata(metadata map[string]any) Overrides {
	m, _ := metadata["presence_defaults"].(map[string]any)
	return overridesFromMap(m)
}

func overridesFromMap(m map[string]any) Overrides {
	return Overrides{
		WindowSeconds: wholeNumber(m["window_seconds"]),
		MinReads:      wholeNumber(m["min_reads"]),
		FloorDBm:      wholeNumber(m["floor_dbm"]),
		OffsetDB:      wholeNumber(m["offset_db"]),
		AgeOutSeconds: wholeNumber(m["age_out_seconds"]),
	}
}

func wholeNumber(v any) *int {
	switch n := v.(type) {
	case float64:
		if n == math.Trunc(n) && math.Abs(n) < 1e9 {
			return ip(int(n))
		}
	case int:
		return ip(n)
	}
	return nil
}
