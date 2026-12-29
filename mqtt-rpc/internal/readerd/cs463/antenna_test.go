package cs463

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

func fault(port int) readerrpc.AntennaFault {
	return readerrpc.AntennaFault{Antenna: port, Code: "0309", Detail: "Reverse Power Too High", ReflectedDBm: 31.7, ThresholdDBm: 24}
}

// faultRig is a reader whose saved profile takes what the daemon writes to it.
// As on the real one, a faulted antenna is missing from the running profile and
// back in it once the event is stopped.
type faultRig struct {
	f     *fakeOps
	a     *Adapter
	saved string // the vendor's own profile file

	settingSticks bool
}

func newFaultRig(t *testing.T, statePath, ports string, powers map[int]float64) *faultRig {
	t.Helper()
	p := profile(NameProfile, ports, powers)
	p.Attrs["reconfigAntennaPortError"] = "true"
	f := &fakeOps{profiles: []Profile{p}}
	r := &faultRig{f: f, settingSticks: true, saved: filepath.Join(t.TempDir(), "OperationProfile")}
	r.save(t, parseAntennaPorts(ports))
	f.onSet = func() {
		for port, pw := range f.setPowers {
			p.Powers[port] = pw
		}
		p.Attrs["antenna_port"] = joinPorts(f.setPorts)
		if r.settingSticks { // the form always sends both
			p.Attrs["reconfigAntennaPortError"], p.Attrs["retryErrorAntennaPortTime"] = "true", "0"
		}
		r.save(t, f.setPorts)
	}
	r.a = NewAdapter(f, AdapterConfig{AntennaCount: 4, EventID: "evt1", PowerStatePath: statePath, ProfileFile: r.saved})
	return r
}

func (r *faultRig) save(t *testing.T, ports []int) {
	t.Helper()
	on := make([]bool, 16)
	for _, p := range ports {
		on[p-1] = true
	}
	b, _ := json.Marshal([]map[string]any{{"profileId": "Default Profile", "enableAntenna": []bool{true}}, {"profileId": NameProfile, "enableAntenna": on}})
	if err := os.WriteFile(r.saved, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// trip faults an antenna: listed, and out of the running profile.
func (r *faultRig) trip(ports ...int) {
	on := enabledSet(r.f.profiles[0])
	for _, p := range ports {
		r.f.faults = append(r.f.faults, fault(p))
		delete(on, p)
	}
	r.f.running = joinPorts(sortedEnabledPorts(on))
}

func (r *faultRig) lower(t *testing.T) []readerrpc.PowerReduction {
	t.Helper()
	got, err := r.a.RecoverAntennas(context.Background(), map[int]int{1: 2, 2: 2, 3: 2, 4: 2})
	if err != nil {
		t.Fatalf("RecoverAntennas: %v", err)
	}
	return got
}

func (r *faultRig) check(t *testing.T) ([]readerrpc.AntennaFault, []readerrpc.PowerReduction) {
	t.Helper()
	faults, reduced, err := r.a.CheckAntennas(context.Background())
	if err != nil {
		t.Fatalf("CheckAntennas: %v", err)
	}
	return faults, reduced
}

// The body is a bench CS203X's own reply, web application 1.4.92.
func TestGetReaderError_ParsesTheReadersReply(t *testing.T) {
	body := `<?xml version="1.0" encoding="UTF-8" standalone="no"?><CSL><Command>getReaderError</Command><readerError antennaPort="3" desc="Reverse Power Too High – may be antenna mismatch" error_code="0309" reflected_power="31.7dBm" reflected_power_threshold="24.0dBm" time="1798315225"/></CSL>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()
	c := New(srv.URL, "u", "p", 0)
	got, err := c.GetReaderError(context.Background(), "s")
	want := []readerrpc.AntennaFault{{Antenna: 3, Code: "0309", Detail: "Reverse Power Too High – may be antenna mismatch", ReflectedDBm: 31.7, ThresholdDBm: 24}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}

	body = `<CSL><Command>getReaderError</Command></CSL>`
	if got, err := c.GetReaderError(context.Background(), "s"); err != nil || len(got) != 0 {
		t.Errorf("no fault: got %+v, %v", got, err)
	}
	body = `<CSL><Command>getReaderError</Command><Error code="-1" msg="no right"/></CSL>`
	if _, err := c.GetReaderError(context.Background(), "s"); err == nil {
		t.Error("an <Error> reply must be an error, not a clean list")
	}
}

// saved is what the operator set, running what the reader reports. Web
// application 1.3.23 keeps a port on the fault list after it recovers or is
// turned off, so the list alone does not say that an antenna is faulted.
func TestGetStatus_AntennaFaults(t *testing.T) {
	cases := []struct {
		name, saved, running, reconfig string
		listed                         []int
		reading                        bool
		reported                       int
	}{
		{"the only antenna", "4", "", "true", []int{4}, false, 1},
		{"one of two, the reader carries on", "3,4", "4", "true", []int{3}, true, 1},
		{"every antenna", "3,4", "", "true", []int{3, 4}, false, 2},
		{"one of two, the reader stops", "3,4", "3,4", "false", []int{3}, false, 1},
		{"recovered, still listed", "3,4", "3,4", "true", []int{3}, true, 0},
		{"turned off, still listed", "4", "4", "true", []int{3}, true, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newFaultRig(t, "", c.saved, nil)
			r.f.profiles[0].Attrs["reconfigAntennaPortError"] = c.reconfig
			r.trip(c.listed...)
			r.f.running = c.running
			st, err := r.a.GetStatus(context.Background())
			if err != nil {
				t.Fatalf("GetStatus: %v", err)
			}
			if st.Reading != c.reading || len(st.AntennaFaults) != c.reported {
				t.Errorf("reading=%v faults=%+v, want reading=%v and %d reported", st.Reading, st.AntennaFaults, c.reading, c.reported)
			}
		})
	}
}

// Without the vendor's file the fault is still reported, never dropped.
func TestCheckAntennas_NoSavedProfileFile(t *testing.T) {
	r := newFaultRig(t, "", "1,2,4", nil)
	r.trip(2)
	if err := os.Remove(r.saved); err != nil {
		t.Fatal(err)
	}
	if faults, _ := r.check(t); len(faults) != 1 {
		t.Errorf("faults = %+v, want antenna 2 reported", faults)
	}
}

func TestLowerPower_StepsToTheFloorAndStops(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.trip(4)
	for _, want := range []float64{27, 24, 21, 20} {
		got := r.lower(t)
		if !reflect.DeepEqual(got, []readerrpc.PowerReduction{{Antenna: 4, RequestedDBm: 30, AppliedDBm: want}}) {
			t.Fatalf("got %+v, want 30 lowered to %.0f", got, want)
		}
	}
	arms := len(r.f.enableSeq)
	r.f.setPorts = nil
	if got := r.lower(t); got[0].AppliedDBm != 20 || r.f.setPorts != nil || len(r.f.enableSeq) != arms {
		t.Errorf("at the floor: %+v, wrote %v, events %v; want it left off, so the others are not paused", got, r.f.setPorts, r.f.enableSeq)
	}
}

// The vendor's own retry is off, so a brief fault needs the daemon to try the
// antenna again, at the power it had.
func TestRecoverAntennas_FirstTryKeepsThePower(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.trip(4)
	got, err := r.a.RecoverAntennas(context.Background(), map[int]int{4: 1})
	if err != nil || len(got) != 0 || r.f.setPorts != nil || !reflect.DeepEqual(r.f.enableSeq, []bool{false, true}) {
		t.Errorf("got %+v, %v, wrote %v, events %v; want only the event restarted", got, err, r.f.setPorts, r.f.enableSeq)
	}

	r = newFaultRig(t, "", "4", map[int]float64{4: 30})
	if _, err := r.a.RecoverAntennas(context.Background(), map[int]int{4: 1}); err != nil || r.f.enableSeq != nil {
		t.Errorf("no fault: %v, events %v; want reads left alone", err, r.f.enableSeq)
	}
}

func TestLowerPower_OnlyTheFaultedAntenna(t *testing.T) {
	r := newFaultRig(t, "", "1,4", map[int]float64{1: 30, 2: 30, 4: 28})
	r.trip(1, 4)
	r.f.faults[0].Code = "0316" // not a power fault: lowering power cannot help
	got := r.lower(t)
	if len(got) != 1 || got[0].Antenna != 4 || got[0].AppliedDBm != 25 {
		t.Errorf("got %+v, want only antenna 4 lowered to 25", got)
	}
	if r.f.setPowers[1] != 30 || r.f.setPowers[2] != 30 {
		t.Errorf("wrote %v, want antennas 1 and 2 left at 30", r.f.setPowers)
	}
}

// The running profile leaves a faulted antenna out. A settings change made
// meanwhile writes the whole profile, and must not turn that antenna off for good.
func TestSetOperProfile_KeepsAFaultedAntennaEnabled(t *testing.T) {
	r := newFaultRig(t, "", "1,2,4", map[int]float64{1: 15, 2: 30, 4: 16})
	r.trip(2)
	dwell := 300
	if _, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{DwellMs: &dwell}, false); err != nil {
		t.Fatalf("SetOperProfile: %v", err)
	}
	if !reflect.DeepEqual(r.f.setPorts, []int{1, 2, 4}) {
		t.Errorf("wrote antennas %v, want 1, 2 and 4", r.f.setPorts)
	}
	cfg, err := r.a.GetOperProfile(context.Background(), false)
	if err != nil || !cfg.Antennas[1].Enabled {
		t.Errorf("GetOperProfile: %+v, %v; want antenna 2 shown enabled", cfg.Antennas, err)
	}
}

func TestSetOperProfile_TurningAFaultedAntennaOffSticks(t *testing.T) {
	r := newFaultRig(t, "", "1,2,4", map[int]float64{1: 15, 2: 30, 4: 16})
	r.trip(2)
	off := readerrpc.ReaderConfig{Antennas: []readerrpc.AntennaConfig{{Antenna: 2, PowerDBm: 30}}}
	if _, err := r.a.SetOperProfile(context.Background(), off, false); err != nil {
		t.Fatalf("SetOperProfile: %v", err)
	}
	r.f.setPorts = nil
	r.a = NewAdapter(r.f, r.a.cfg) // a restart must not bring it back either
	if faults, _ := r.check(t); len(faults) != 0 {
		t.Errorf("faults = %+v, want none for an antenna that is off", faults)
	}
	r.lower(t)
	if r.f.setPorts != nil {
		t.Errorf("wrote antennas %v after antenna 2 was turned off", r.f.setPorts)
	}
}

// The event is stopped for the write, so every way out has to start it again: a
// refused power change must not leave the reader silent.
func TestSetOperProfile_AFailedWriteStillRearms(t *testing.T) {
	for name, fail := range map[string]func(*faultRig){
		"form login":   func(r *faultRig) { r.f.loginServletEr = errors.New("html") },
		"write":        func(r *faultRig) { r.f.setErr = errors.New("html") },
		"did not take": func(r *faultRig) { r.f.onSet = nil },
	} {
		t.Run(name, func(t *testing.T) {
			r := newFaultRig(t, "", "4", map[int]float64{4: 30})
			fail(r)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := r.a.SetOperProfile(ctx, readerrpc.ReaderConfig{
				Antennas: []readerrpc.AntennaConfig{{Antenna: 4, Enabled: true, PowerDBm: 25}}}, false)
			if err == nil {
				t.Fatal("want an error")
			}
			if !reflect.DeepEqual(r.f.enableSeq, []bool{false, false, true}) {
				t.Errorf("event calls %v, want stopped, then a full restart", r.f.enableSeq)
			}
			if !slices.Contains(r.f.callOrder, "LogoutServlet") {
				t.Error("the web session was left open; it holds the only login slot")
			}
		})
	}
}

func TestPowerReduction_SurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery", "power.json")
	r := newFaultRig(t, path, "4", map[int]float64{4: 30})
	r.trip(4)
	r.lower(t)

	again := newFaultRig(t, path, "4", map[int]float64{4: 27})
	if _, reduced := again.check(t); len(reduced) != 1 || reduced[0].RequestedDBm != 30 {
		t.Errorf("after a restart: %+v, want antenna 4 still reported as lowered from 30", reduced)
	}
}

func TestPowerReduction_AnOperatorsSettingWins(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.trip(4)
	r.lower(t)
	_, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 4, Enabled: true, PowerDBm: 25}}}, false)
	if err != nil {
		t.Fatalf("SetOperProfile: %v", err)
	}
	if _, reduced := r.check(t); len(reduced) != 0 {
		t.Errorf("reduced = %+v, want none: the operator set this power", reduced)
	}
}

func TestPowerReduction_FollowsThePowerTheReaderHas(t *testing.T) {
	for _, c := range []struct {
		name  string
		power float64
		want  []readerrpc.PowerReduction
	}{
		{"raised back in the vendor UI", 30, nil},
		{"lowered further in the vendor UI", 15, nil},
		{"a step that never landed", 27, []readerrpc.PowerReduction{{Antenna: 4, RequestedDBm: 30, AppliedDBm: 27}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newFaultRig(t, "", "4", map[int]float64{4: c.power})
			r.a.reduced = []readerrpc.PowerReduction{{Antenna: 4, RequestedDBm: 30, AppliedDBm: 24}}
			if _, got := r.check(t); !reflect.DeepEqual(got, c.want) {
				t.Errorf("reduced = %+v, want %+v", got, c.want)
			}
		})
	}
}

// A reader installed before this has reconfigure off. Turning it on leaves power
// and antennas alone.
func TestEnsureFaultRecovery(t *testing.T) {
	r := newFaultRig(t, "", "1,4", map[int]float64{1: 5, 4: 16}) // 5: below what an RPC may set, but the vendor UI may
	r.f.profiles[0].Attrs["reconfigAntennaPortError"] = "false"
	r.check(t)
	if r.f.setPorts != nil {
		t.Fatal("a check must not write the profile")
	}
	if err := r.a.EnsureFaultRecovery(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.f.setPorts, []int{1, 4}) || r.f.setPowers[1] != 5 || r.f.setPowers[4] != 16 {
		t.Fatalf("wrote ports %v powers %v, want 1 and 4 at 5 and 16", r.f.setPorts, r.f.setPowers)
	}

	r.f.profiles[0].Attrs["reconfigAntennaPortError"] = "true"
	r.f.profiles[0].Attrs["retryErrorAntennaPortTime"] = "0"
	r.f.setPorts = nil
	if err := r.a.EnsureFaultRecovery(context.Background()); err != nil || r.f.setPorts != nil {
		t.Errorf("%v, wrote %v; a profile that already has both settings must not be written", err, r.f.setPorts)
	}
}

// Without the vendor's file an antenna that is off but still listed looks
// faulted. Turning the setting on must not turn that antenna on as well.
func TestEnsureFaultRecovery_LeavesAnAntennaOff(t *testing.T) {
	r := newFaultRig(t, "", "1", map[int]float64{1: 15, 2: 30})
	r.f.profiles[0].Attrs["reconfigAntennaPortError"] = "false"
	r.trip(2)
	if err := r.a.EnsureFaultRecovery(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.f.setPorts, []int{1}) {
		t.Errorf("wrote antennas %v, want only 1", r.f.setPorts)
	}

	// Without the vendor's file a write would clear filters it cannot see.
	r.f.profiles[0].Attrs["reconfigAntennaPortError"] = "false"
	r.f.setPorts = nil
	if err := os.Remove(r.saved); err != nil {
		t.Fatal(err)
	}
	if err := r.a.EnsureFaultRecovery(context.Background()); err == nil || r.f.setPorts != nil {
		t.Errorf("%v, wrote %v; want an error and nothing written", err, r.f.setPorts)
	}
}

// The form can say it worked and not store the setting. Taken as done, one bad
// antenna would silence every antenna with nobody told.
func TestEnsureFaultRecovery_ChecksThatItTook(t *testing.T) {
	r := newFaultRig(t, "", "1", map[int]float64{1: 15})
	r.f.profiles[0].Attrs["reconfigAntennaPortError"] = "false"
	r.settingSticks = false
	if err := r.a.EnsureFaultRecovery(context.Background()); err == nil {
		t.Error("want an error")
	}
}

// The form clears what it is not sent, so a write sends back what the profile has.
func TestSetOperProfile_KeepsTheProfilesFilters(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.f.onSet = nil
	b := `[{"profileId":"` + NameProfile + `","enableAntenna":[false,false,false,true],"preFilterIdList":["E2018","B4"],"postFilterId":"P1","nonContinuousInventory":true}]`
	if err := os.WriteFile(r.saved, []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
	dwell := 300
	if _, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{DwellMs: &dwell}, false); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"preFilterId1": "E2018", "preFilterId2": "B4", "preFilterId3": "", "postFilterId": "P1", "nonContinuousInventory": "true"} {
		if got := r.f.setFields[k]; got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

// Alarm commands queue behind an RPC, so one that meets a hung vendor app answers
// at its deadline and cleans up after that.
func TestSetOperProfile_AnswersAtItsDeadline(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	release := make(chan struct{})
	r.f.setErr = errors.New("hung")
	r.f.onServletLogin = func() { <-release }
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		dwell := 300
		_, err := r.a.SetOperProfile(ctx, readerrpc.ReaderConfig{DwellMs: &dwell}, false)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("want an error")
		}
	case <-time.After(2 * time.Second):
		t.Error("still waiting for the vendor app")
	}
	close(release)
	r.a.Close() // waits for the cleanup
	if !reflect.DeepEqual(r.f.enableSeq, []bool{false, false, true}) {
		t.Errorf("events %v, want the event started again", r.f.enableSeq)
	}
}

// The web server passes on a request the daemon gave up on, so a stop that timed
// out can land after the restart. Nobody else would start the event then.
func TestCheckAntennas_AStopThatLandsLate(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.f.noActive = true
	if _, _, err := r.a.CheckAntennas(context.Background()); err == nil || r.f.enableSeq != nil {
		t.Errorf("%v, events %v; an event someone else stopped is theirs", err, r.f.enableSeq)
	}
	r.f.noActive = false
	r.f.disableErr = errors.New("timeout")
	dwell := 300
	if _, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{DwellMs: &dwell}, false); err == nil {
		t.Fatal("want an error")
	}
	r.f.disableErr = nil
	r.check(t)
	r.f.noActive, r.f.enableSeq = true, nil
	r.check(t)
	if !reflect.DeepEqual(r.f.enableSeq, []bool{false, true}) {
		t.Errorf("events %v, want it started again", r.f.enableSeq)
	}
}

// An error the reader does not tie to an antenna stays listed until its app
// restarts. It is reported, but pausing every antenna for it cannot help.
func TestRecoverAntennas_IgnoresAnErrorWithNoAntenna(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.f.faults, r.f.running = []readerrpc.AntennaFault{{Code: "0316"}}, "4"
	if faults, _ := r.check(t); len(faults) != 1 {
		t.Errorf("faults = %+v, want it reported", faults)
	}
	if _, err := r.a.RecoverAntennas(context.Background(), map[int]int{0: 1}); err != nil || r.f.enableSeq != nil {
		t.Errorf("%v, events %v; want reads left alone", err, r.f.enableSeq)
	}
}

// A fault that just began gets its try at the same power, whatever else is
// faulted; one that is left off is still tried now and then.
func TestRecoverAntennas_CountsEachAntenna(t *testing.T) {
	r := newFaultRig(t, "", "1,3", map[int]float64{1: 20, 3: 30})
	r.trip(1, 3)
	if got, err := r.a.RecoverAntennas(context.Background(), map[int]int{1: 50, 3: 1}); err != nil || len(got) != 0 || len(r.f.enableSeq) != 2 {
		t.Errorf("got %+v, %v, events %v; want antenna 3 tried again at 30", got, err, r.f.enableSeq)
	}

	r = newFaultRig(t, "", "1,3", map[int]float64{1: 20, 3: 30})
	r.trip(1)
	if _, err := r.a.RecoverAntennas(context.Background(), map[int]int{1: slowRetryPolls}); err != nil || len(r.f.enableSeq) != 2 {
		t.Errorf("%v, events %v; want the antenna at the floor tried again", err, r.f.enableSeq)
	}
}

// Which antennas are meant to be on is not known then, and a step would turn
// one on that the operator turned off.
func TestRecoverAntennas_DoesNotLowerBlind(t *testing.T) {
	r := newFaultRig(t, "", "1,2", map[int]float64{1: 30, 2: 30})
	r.trip(2)
	if err := os.Remove(r.saved); err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.RecoverAntennas(context.Background(), map[int]int{2: 2}); err == nil || r.f.setPorts != nil {
		t.Errorf("err %v, wrote %v; want an error and nothing written", err, r.f.setPorts)
	}
}

// READERD_RECONCILE=false pins the reader's config, and a profile that is not
// ours is an operator's: a write would also clear its filters.
func TestRecoverAntennas_LeavesAPinnedOrForeignProfile(t *testing.T) {
	r := newFaultRig(t, "", "1,2", map[int]float64{1: 30, 2: 30})
	r.a.cfg.Pinned = true
	r.f.profiles[0].Attrs["reconfigAntennaPortError"] = "false"
	r.trip(2)
	if _, err := r.a.RecoverAntennas(context.Background(), map[int]int{2: 2}); err == nil || r.f.setPorts != nil {
		t.Errorf("pinned: %v, wrote %v; want the reason and nothing written", err, r.f.setPorts)
	}
	// With the setting on, a pinned reader still gets its tries, never a lower power.
	r = newFaultRig(t, "", "1,2", map[int]float64{1: 30, 2: 30})
	r.a.cfg.Pinned = true
	r.trip(2)
	for _, n := range []int{1, 2, slowRetryPolls} {
		if got, err := r.a.RecoverAntennas(context.Background(), map[int]int{2: n}); err != nil || len(got) != 0 || r.f.setPorts != nil {
			t.Errorf("pinned, check %d: %+v, %v, wrote %v; want no write", n, got, err, r.f.setPorts)
		}
	}
	if len(r.f.enableSeq) != 4 {
		t.Errorf("events %v, want two tries", r.f.enableSeq)
	}

	for _, reconfig := range []string{"false", "true"} {
		r = newFaultRig(t, "", "1,2", map[int]float64{1: 30, 2: 30})
		r.f.profiles[0].ID = "Default Profile"
		r.f.profiles[0].Attrs["reconfigAntennaPortError"] = reconfig
		r.trip(1)
		if faults, _ := r.check(t); len(faults) != 1 {
			t.Errorf("faults = %+v, want it reported", faults)
		}
		if _, err := r.a.RecoverAntennas(context.Background(), map[int]int{1: 2}); err == nil || r.f.setPorts != nil || r.f.enableSeq != nil {
			t.Errorf("foreign, reconfigure %s: %v, wrote %v, events %v; want the reason, and it left alone", reconfig, err, r.f.setPorts, r.f.enableSeq)
		}
	}
}

// Another profile being active for a while says nothing about the antenna that
// was lowered in ours.
func TestPowerReduction_KeptWhileAnotherProfileIsActive(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	want := []readerrpc.PowerReduction{{Antenna: 4, RequestedDBm: 30, AppliedDBm: 27}}
	r.a.reduced = want
	r.f.profiles[0].ID = "Default Profile"
	r.check(t)
	if _, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 4, Enabled: true, PowerDBm: 25}}}, false); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.a.reduced, want) {
		t.Errorf("reduced = %+v, want %+v", r.a.reduced, want)
	}
}

// Someone can take the reader's only login slot while the daemon has the event
// stopped. Waiting for them would leave the reader silent.
func TestSetOperProfile_ForcesItsWayBackToStartTheEvent(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.f.setErr = errors.New("html")
	r.f.onServletLogin = func() { r.f.holderIP = "192.0.2.9" }
	_, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 4, Enabled: true, PowerDBm: 25}}}, false)
	if err == nil || !r.f.forced || !reflect.DeepEqual(r.f.enableSeq, []bool{false, false, true}) {
		t.Errorf("err %v, forced %v, events %v; want the write's error and the event started", err, r.f.forced, r.f.enableSeq)
	}

	r = newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.f.holderIP = "192.0.2.9"
	if _, _, err := r.a.CheckAntennas(context.Background()); err == nil || r.f.forced {
		t.Errorf("err %v, forced %v; a running reader must not log anyone out", err, r.f.forced)
	}
}

// Writing the event with enable=true can leave it armed but silent. Only a stop
// and a start after that write is known to make it read.
func TestSetOperProfile_RestartsTheEventAfterWritingIt(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	dwell, dedup := 300, 700
	if _, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{DwellMs: &dwell, DedupWindowMs: &dedup}, false); err != nil {
		t.Fatal(err)
	}
	i := slices.Index(r.f.callOrder, "ModEvent")
	if i < 0 || !slices.Equal(r.f.callOrder[i+1:], []string{"EnableEvent(false)", "EnableEvent(true)", "Logout"}) {
		t.Errorf("calls %v, want a stop and a start after ModEvent", r.f.callOrder)
	}
}

// A change that fails after the event was written leaves it armed but silent, also
// when only the event was changed. A bare start would not help.
func TestSetOperProfile_AFailureAfterWritingTheEventRestartsIt(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	dedup := 700
	r.f.modEventErr = errors.New("timeout")
	if _, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{DedupWindowMs: &dedup}, false); err == nil {
		t.Fatal("want an error")
	}
	if !reflect.DeepEqual(r.f.enableSeq, []bool{false, true}) {
		t.Errorf("event calls %v, want a full restart", r.f.enableSeq)
	}
}

// 1.3.23 keeps listing an antenna that was turned off. Without the vendor's file
// it cannot be told from a faulted one, and the settings panel would turn it on.
func TestGetOperProfile_DoesNotGuessWhichAntennasAreOn(t *testing.T) {
	r := newFaultRig(t, "", "1", map[int]float64{1: 30, 2: 30})
	r.trip(2)
	if cfg, err := r.a.GetOperProfile(context.Background(), false); err != nil || cfg.Antennas[1].Enabled {
		t.Errorf("got %+v, %v; want antenna 2 off", cfg.Antennas, err)
	}
	if err := os.Remove(r.saved); err != nil {
		t.Fatal(err)
	}
	if cfg, err := r.a.GetOperProfile(context.Background(), false); err == nil {
		t.Errorf("got %+v, want an error", cfg.Antennas)
	}
	r.f.running = "1,2" // listed, but running: nothing to guess
	if _, err := r.a.GetOperProfile(context.Background(), false); err != nil {
		t.Errorf("every listed antenna runs: %v", err)
	}
}

// The settings panel sends back what it read, so an antenna wrongly shown as off
// would be turned off for good.
func TestGetOperProfile_NoFaultListKeepsAFaultedAntennaOn(t *testing.T) {
	r := newFaultRig(t, "", "1,2", map[int]float64{1: 30, 2: 30})
	r.trip(2)
	r.f.faultErr = errors.New("timeout")
	if cfg, err := r.a.GetOperProfile(context.Background(), false); err != nil || !cfg.Antennas[0].Enabled || !cfg.Antennas[1].Enabled || cfg.Antennas[2].Enabled {
		t.Errorf("got %+v, %v; want 1 and 2 on", cfg.Antennas, err)
	}
	if err := os.Remove(r.saved); err != nil {
		t.Fatal(err)
	}
	if cfg, err := r.a.GetOperProfile(context.Background(), false); err == nil {
		t.Errorf("got %+v, want an error: which antennas are on is not known", cfg.Antennas)
	}
}

// With reconfigure off the list cannot be trusted and every antenna stops, so
// the setting is turned on first and the power left alone.
func TestRecoverAntennas_TurnsReconfigureOnFirst(t *testing.T) {
	r := newFaultRig(t, "", "1,2", map[int]float64{1: 30, 2: 30})
	r.f.profiles[0].Attrs["reconfigAntennaPortError"] = "false"
	r.trip(2)
	r.f.running = "1,2"
	if got, err := r.a.RecoverAntennas(context.Background(), map[int]int{2: 5}); err != nil || len(got) != 0 || r.f.setPowers[2] != 30 {
		t.Errorf("got %+v, %v, wrote %v; want both antennas written at 30", got, err, r.f.setPowers)
	}
}

// A stopped event leaves the reader silent, so a start that failed is tried
// again on the next check, and until then nothing reports a healthy reader.
func TestCheckAntennas_StartsAnEventThatStayedStopped(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.f.enableEr = errors.New("timeout")
	r.f.setErr = errors.New("timeout")
	if _, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{
		Antennas: []readerrpc.AntennaConfig{{Antenna: 4, Enabled: true, PowerDBm: 25}}}, false); err == nil {
		t.Fatal("want an error")
	}
	if _, _, err := r.a.CheckAntennas(context.Background()); err == nil {
		t.Error("the check passed with the event still stopped")
	}
	r.f.enableEr, r.f.enableSeq = nil, nil
	r.check(t)
	if !reflect.DeepEqual(r.f.enableSeq, []bool{false, true}) {
		t.Errorf("event calls %v, want it restarted", r.f.enableSeq)
	}
	r.check(t)
	if len(r.f.enableSeq) != 2 {
		t.Errorf("event calls %v, want it left alone once it runs", r.f.enableSeq)
	}
}

// The platform's settings panel sends every antenna with the power it read.
func TestPowerReduction_KeptWhenTheSamePowerIsSentBack(t *testing.T) {
	r := newFaultRig(t, "", "2,4", map[int]float64{2: 30, 4: 30})
	r.trip(2)
	r.lower(t)
	r.f.faults = nil
	if _, err := r.a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{Antennas: []readerrpc.AntennaConfig{
		{Antenna: 2, Enabled: true, PowerDBm: 27}, {Antenna: 4, Enabled: true, PowerDBm: 25}}}, false); err != nil {
		t.Fatalf("SetOperProfile: %v", err)
	}
	if _, reduced := r.check(t); len(reduced) != 1 || reduced[0].RequestedDBm != 30 {
		t.Errorf("reduced = %+v, want antenna 2 still shown as lowered from 30", reduced)
	}
}

func TestGetOperProfile_WorksWithoutTheFaultList(t *testing.T) {
	r := newFaultRig(t, "", "4", map[int]float64{4: 30})
	r.f.faultErr = errors.New("no right")
	if cfg, err := r.a.GetOperProfile(context.Background(), false); err != nil || !cfg.Antennas[3].Enabled {
		t.Errorf("got %+v, %v; want the settings", cfg.Antennas, err)
	}
	if _, err := r.a.GetStatus(context.Background()); err == nil {
		t.Error("GetStatus must not say reading when it cannot know")
	}
}

// The daemon may hold the session for a while. An RPC gives up early, because
// alarm commands queue behind it.
func TestLockSession_GivesUpEarly(t *testing.T) {
	r := newFaultRig(t, "", "4", nil)
	r.a.sessionMu.Lock()
	start := time.Now()
	if _, err := r.a.GetStatus(context.Background()); err == nil || time.Since(start) > 2*sessionWait {
		t.Errorf("err %v after %v, want busy within %v", err, time.Since(start), sessionWait)
	}
}
