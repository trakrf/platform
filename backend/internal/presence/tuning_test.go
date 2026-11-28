package presence

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/trakrf/platform/backend/internal/models/scandevice"
)

func sys() Tuning { return System(10*time.Second, 6) }

func TestSystem(t *testing.T) {
	s := sys()
	assert.Equal(t, 10*time.Second, s.Signal.Window)
	assert.Equal(t, 60*time.Second, s.AgeOut, "geofence's system age-out")
	assert.Equal(t, 3.0, s.UncertainLeadDB)
	assert.Equal(t, 6.0, s.ConfidentLeadDB)
	assert.Zero(t, s.Signal.OffsetDB)
	assert.Nil(t, s.Signal.FloorDBm)
}

func TestTechnology(t *testing.T) {
	for _, dt := range []string{scandevice.DeviceTypeGLS10, scandevice.DeviceTypeMK107, scandevice.DeviceTypeESP32BLE} {
		assert.Equal(t, TechBLE, Technology(dt), dt)
	}
	assert.Equal(t, TechUHF, Technology(scandevice.DeviceTypeCS463))
	assert.Equal(t, TechUHF, Technology(scandevice.DeviceTypeCS108))
}

func TestResolve_BLEKeepsTheSystemWindow(t *testing.T) {
	got := Resolve(sys(), TechBLE, Overrides{}, nil, Overrides{})
	assert.Equal(t, sys(), got, "BLE has no technology overrides: arbitration's env is the system tier")
}

func TestResolve_UHFWindowCoversAnAntennaCycle(t *testing.T) {
	assert.Equal(t, 5*time.Second, Resolve(sys(), TechUHF, Overrides{}, nil, Overrides{}).Signal.Window)
}

func TestResolve_Precedence(t *testing.T) {
	org := Overrides{AgeOutSeconds: ip(90), OffsetDB: ip(2), WindowSeconds: ip(20)}
	sp := Overrides{OffsetDB: ip(-4), FloorDBm: ip(-85), MinReads: ip(2)}
	loc := 45 * time.Second

	got := Resolve(sys(), TechBLE, org, nil, Overrides{})
	assert.Equal(t, 90*time.Second, got.AgeOut, "org beats technology and system")
	assert.Equal(t, 20*time.Second, got.Signal.Window)

	got = Resolve(sys(), TechBLE, org, &loc, Overrides{})
	assert.Equal(t, 45*time.Second, got.AgeOut, "a presence output's age-out beats the org")

	got = Resolve(sys(), TechBLE, org, &loc, sp)
	assert.Equal(t, -4, got.Signal.OffsetDB, "scan point beats org")
	assert.Equal(t, ip(-85), got.Signal.FloorDBm)
	assert.Equal(t, 2, got.Signal.MinReads)
	assert.Equal(t, 45*time.Second, got.AgeOut)

	got = Resolve(sys(), TechBLE, org, &loc, Overrides{AgeOutSeconds: ip(30)})
	assert.Equal(t, 30*time.Second, got.AgeOut, "scan point beats the location")
}

func TestResolve_IgnoresNonsense(t *testing.T) {
	bad := Overrides{WindowSeconds: ip(0), AgeOutSeconds: ip(-5), MinReads: ip(-1)}
	assert.Equal(t, sys(), Resolve(sys(), TechBLE, bad, nil, bad))
}

func TestParseOverrides(t *testing.T) {
	got := ParseOverrides([]byte(`{"offset_db": 6, "floor_dbm": -80, "min_reads": 2, "window_seconds": 15, "age_out_seconds": 120, "other": "x"}`))
	assert.Equal(t, Overrides{OffsetDB: ip(6), FloorDBm: ip(-80), MinReads: ip(2), WindowSeconds: ip(15), AgeOutSeconds: ip(120)}, got)

	assert.Equal(t, Overrides{}, ParseOverrides(nil))
	assert.Equal(t, Overrides{}, ParseOverrides([]byte(`null`)))
	assert.Equal(t, Overrides{}, ParseOverrides([]byte(`not json`)))
	assert.Equal(t, Overrides{}, ParseOverrides([]byte(`{"offset_db": 2.5}`)), "a fraction is not a whole dB")
}

func TestOverridesFromMetadata(t *testing.T) {
	md := map[string]any{"presence_defaults": map[string]any{"age_out_seconds": float64(75)}}
	assert.Equal(t, Overrides{AgeOutSeconds: ip(75)}, OverridesFromMetadata(md))
	assert.Equal(t, Overrides{}, OverridesFromMetadata(nil))
}
