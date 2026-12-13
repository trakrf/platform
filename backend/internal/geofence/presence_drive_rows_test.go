package geofence

import (
	"context"
	"errors"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/trakrf/platform/backend/internal/models/outputdevice"
	"github.com/trakrf/platform/backend/internal/storage"
)

// What a presence output's re-ONs write to output_drives: a row only when the
// result changes or a failure lasts, and an alarm delivered on a retry names its fire.

func onDrives(t *testing.T, result storage.DriveResult) float64 {
	t.Helper()
	m := &dto.Metric{}
	if err := metricDrives.WithLabelValues("on", string(result)).Write(m); err != nil {
		t.Fatalf("read drives counter: %v", err)
	}
	return m.GetCounter().GetValue()
}

// evalEvery evaluates one read per refresh interval, starting at base.
func evalEvery(e *Engine, base time.Time, n int) {
	for i := range n {
		evalAt(e, int64(i+1), base.Add(time.Duration(i)*presenceRefreshEvery))
	}
}

// ok, ok, error, error, ok, ok: the edge row, the first failure and the
// recovery. The metric still counts every one.
func TestEvaluate_PresenceRefreshWritesARowOnlyWhenItsResultChanges(t *testing.T) {
	s := presenceStore()
	e := presenceEngine(t, &flakyDriver{fail: map[int]bool{2: true, 3: true}}, s)
	okBefore, errBefore := onDrives(t, storage.DriveResultReceived), onDrives(t, storage.DriveResultError)

	evalEvery(e, time.Unix(1000, 0), 6)

	drives := s.recordedDrives()
	if len(drives) != 3 {
		t.Fatalf("drive rows = %+v, want 3: the edge, the first failure, the recovery", drives)
	}
	if drives[0].Cause != storage.DriveCauseAlarm || drives[0].Err != nil {
		t.Errorf("row 0 = %+v, want the edge ON, ok", drives[0])
	}
	if drives[1].Cause != storage.DriveCauseRefresh || drives[1].Err == nil {
		t.Errorf("row 1 = %+v, want a failed refresh", drives[1])
	}
	if drives[2].Cause != storage.DriveCauseRefresh || drives[2].Err != nil || drives[2].AlarmEventID != nil {
		t.Errorf("row 2 = %+v, want the recovering refresh, ok, no alarm id", drives[2])
	}
	if got := onDrives(t, storage.DriveResultReceived) - okBefore; got != 4 {
		t.Errorf("ok ON drives counted = %v, want 4 (every drive, written or not)", got)
	}
	if got := onDrives(t, storage.DriveResultError) - errBefore; got != 2 {
		t.Errorf("failed ON drives counted = %v, want 2", got)
	}
}

// A broker-only output records "sent"; sent to sent is no change.
func TestEvaluate_PresenceSentRefreshWritesNoRow(t *testing.T) {
	s := &fakeStore{devices: []outputdevice.OutputDevice{dev(11, map[string]any{"mode": "presence"})}}
	s.devices[0].Transport = outputdevice.TransportMQTT
	if s.devices[0].ConfirmsDrives() {
		t.Fatal("test needs a transport that does not confirm drives")
	}
	e := presenceEngine(t, &fakeDriver{}, s)

	evalEvery(e, time.Unix(1000, 0), 3)

	if drives := s.recordedDrives(); len(drives) != 1 {
		t.Errorf("drive rows = %d, want only the edge ON", len(drives))
	}
}

// The edge ON fails, a retry fails again, the next lands: the alarm's rows are
// its failed ON and the retry that delivered it, both naming the fire. Then a
// failing refresh is a refresh again, with no alarm id.
func TestEvaluate_AlarmDeliveredOnARetryNamesItsFire(t *testing.T) {
	s := presenceStore()
	e := presenceEngine(t, &flakyDriver{fail: map[int]bool{0: true, 1: true, 4: true}}, s)

	evalEvery(e, time.Unix(1000, 0), 5)

	if len(s.rows) != 1 {
		t.Fatalf("alarm rows = %d, want 1", len(s.rows))
	}
	drives := s.recordedDrives()
	if len(drives) != 3 {
		t.Fatalf("drive rows = %+v, want 3: failed ON, delivering retry, failed refresh", drives)
	}
	if drives[0].Cause != storage.DriveCauseAlarm || drives[0].Err == nil || drives[0].AlarmEventID == nil {
		t.Errorf("row 0 = %+v, want the failed alarm ON naming its fire", drives[0])
	}
	if drives[1].Cause != storage.DriveCauseAlarmRetry || drives[1].Err != nil ||
		drives[1].AlarmEventID == nil || *drives[1].AlarmEventID != *drives[0].AlarmEventID {
		t.Errorf("row 1 = %+v, want the delivering alarm_retry naming the same fire", drives[1])
	}
	if drives[2].Cause != storage.DriveCauseRefresh || drives[2].Err == nil || drives[2].AlarmEventID != nil {
		t.Errorf("row 2 = %+v, want a failed refresh with no alarm id", drives[2])
	}
}

// A fire's drive rows are written after every device has been driven, so a
// slow database never delays the next device.
func TestEvaluate_DriveRowsAreWrittenAfterEveryDevice(t *testing.T) {
	s := &fakeStore{devices: []outputdevice.OutputDevice{dev(1, nil), dev(2, nil)}}
	d := &fakeDriver{}
	var onsAtRecord []int
	s.onRecord = func([]storage.OutputDriveRow) { onsAtRecord = append(onsAtRecord, d.onCount()) }
	e := newTestEngine(Config{RSSIThreshold: -65, LatchTTL: time.Minute}, s, d)
	defer e.Stop()

	e.Evaluate(context.Background(), 42, 9, time.Unix(1000, 0), []storage.ResolvedRead{read("EPC1", -50)})

	if len(onsAtRecord) != 1 || onsAtRecord[0] != 2 {
		t.Errorf("ON drives seen at each record = %v, want one record after both ONs", onsAtRecord)
	}
	if got := len(s.recordedDrives()); got != 2 {
		t.Errorf("drive rows = %d, want 2", got)
	}
}

// alarm_retry is per output. The horn's ON lands and the strobe's fails: the
// strobe's retry is its own alarm_retry naming the fire, and the horn, already
// delivered, is not retried.
func TestEvaluate_AlarmRetryIsPerOutput(t *testing.T) {
	s := &fakeStore{devices: []outputdevice.OutputDevice{
		dev(11, map[string]any{"mode": "presence"}), // horn
		dev(12, map[string]any{"mode": "presence"}), // strobe
	}}
	d := &flakyDriver{fail: map[int]bool{1: true}}
	e := presenceEngine(t, d, s)

	base := time.Unix(1000, 0)
	evalAt(e, 1, base)
	evalAt(e, 2, base.Add(presenceRetryEvery))

	ons := d.onCalls()
	if len(ons) != 3 || ons[2].dev.ID != 12 {
		t.Fatalf("ONs = %+v, want horn, strobe, then the strobe's retry only", ons)
	}
	drives := s.recordedDrives()
	if len(drives) != 3 {
		t.Fatalf("drive rows = %+v, want 3", drives)
	}
	retry := drives[2]
	if retry.OutputDeviceID != 12 || retry.Cause != storage.DriveCauseAlarmRetry || retry.Err != nil ||
		retry.AlarmEventID == nil || *retry.AlarmEventID != *drives[0].AlarmEventID {
		t.Errorf("row 2 = %+v, want the strobe's delivering alarm_retry naming the fire", retry)
	}
}

// A lost write is tried again on the next re-ON, so the last row never keeps
// saying error for an output that has recovered.
func TestEvaluate_ALostRecoveryRowIsWrittenOnTheNextRefresh(t *testing.T) {
	s := presenceStore()
	e := presenceEngine(t, &flakyDriver{fail: map[int]bool{1: true}}, s)
	base := time.Unix(1000, 0)
	evalAt(e, 1, base)                             // edge ON, ok
	evalAt(e, 2, base.Add(presenceRefreshEvery))   // refresh fails
	recovery := base.Add(2 * presenceRefreshEvery) // recovers, but the write fails
	s.driveErr = errors.New("database unavailable")
	evalAt(e, 3, recovery)
	s.driveErr = nil
	evalAt(e, 4, recovery.Add(presenceRefreshEvery))   // the row is tried again
	evalAt(e, 5, recovery.Add(2*presenceRefreshEvery)) // saved: no change

	drives := s.recordedDrives()
	if len(drives) != 3 {
		t.Fatalf("drive rows = %+v, want 3: the edge, the failure, the late recovery", drives)
	}
	if drives[2].Err != nil {
		t.Errorf("last row = %+v, want ok", drives[2])
	}
}

// An output that stays broken is recorded again every presenceFailureRowEvery,
// so the rows show how long it was down; its other retries write nothing.
func TestEvaluate_ALastingFailureIsRecordedEveryFewMinutes(t *testing.T) {
	s := presenceStore()
	d := &flakyDriver{fail: map[int]bool{}}
	for i := 1; i < 1000; i++ {
		d.fail[i] = true
	}
	e := presenceEngine(t, d, s)
	base := time.Unix(1000, 0)
	evalAt(e, 1, base)
	down := base.Add(presenceRefreshEvery)
	for i := 0; down.Add(time.Duration(i)*presenceRetryEvery).Sub(down) <= 2*presenceFailureRowEvery; i++ {
		evalAt(e, int64(i+2), down.Add(time.Duration(i)*presenceRetryEvery))
	}

	drives := s.recordedDrives()
	if len(drives) != 4 {
		t.Fatalf("drive rows = %d, want 4: the edge, the first failure, two repeats", len(drives))
	}
	for i, at := range []time.Time{down, down.Add(presenceFailureRowEvery), down.Add(2 * presenceFailureRowEvery)} {
		if row := drives[i+1]; row.Err == nil || !row.DrivenAt.Equal(at) {
			t.Errorf("row %d = %+v, want a failure at %v", i+1, row, at)
		}
	}
}
