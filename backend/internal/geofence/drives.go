package geofence

import (
	"context"
	"time"

	"github.com/trakrf/platform/backend/internal/models/outputdevice"
	"github.com/trakrf/platform/backend/internal/storage"
)

// Sending output-device drives and recording them in output_drives.

// drive turns a device on/off and records the drive as one output_drives row.
// It reports whether the drive succeeded. The presence age-out OFF uses it.
func (e *Engine) drive(ctx context.Context, orgID int, dev outputdevice.OutputDevice, on bool, offAfter int, at time.Time, cause storage.DriveCause, alarmID *int64) bool {
	row, ok := e.send(ctx, orgID, dev, on, offAfter, at, cause, alarmID)
	e.record(ctx, orgID, []storage.OutputDriveRow{row})
	return ok
}

// send turns a device on/off and returns the row that records it and whether
// it succeeded. It writes nothing: callers record their rows after all of
// their drives. A drive error is folded into the best-effort metric. at is the
// drive's driven_at: the read's receive time for a read-driven drive, the
// timer's fire time for an age-out OFF. alarmID names the fire an alarm or
// alarm_retry ON delivers, nil for every other cause.
func (e *Engine) send(ctx context.Context, orgID int, dev outputdevice.OutputDevice, on bool, offAfter int, at time.Time, cause storage.DriveCause, alarmID *int64) (storage.OutputDriveRow, bool) {
	start := time.Now()
	err := e.driver.Set(ctx, dev, on, offAfter)
	latency := time.Since(start)

	edge, result := "off", "ok"
	if on {
		edge = "on"
	}
	if !dev.ConfirmsDrives() {
		result = "sent"
	}
	if err != nil {
		result = "error"
		e.log.Error().Err(err).Int("org_id", orgID).Int("output_device_id", dev.ID).Bool("on", on).
			Str("cause", string(cause)).Msg("output device drive failed (best-effort)")
		metricFireErrors.Inc()
	}
	metricDrives.WithLabelValues(edge, result).Inc()

	return storage.OutputDriveRow{
		OutputDeviceID: dev.ID,
		AlarmEventID:   alarmID,
		On:             on,
		Cause:          cause,
		Err:            err,
		Unconfirmed:    !dev.ConfirmsDrives(),
		Latency:        latency,
		DrivenAt:       at,
	}, err == nil
}

// record writes drive rows in one call and tells presence which ONs were
// saved. A record error is logged and metriced and never changes what the
// drives did. On an error none count as saved, though some may be: a repeated
// row is better than a last row that is wrong.
func (e *Engine) record(ctx context.Context, orgID int, rows []storage.OutputDriveRow) {
	if len(rows) == 0 {
		return
	}
	if err := e.store.RecordOutputDrives(ctx, orgID, rows...); err != nil {
		e.log.Error().Err(err).Int("org_id", orgID).Int("rows", len(rows)).Msg("output_drives write failed")
		metricDriveWriteErrors.Inc()
		return
	}
	for _, row := range rows {
		if row.On {
			e.presence.saved(orgID, row.OutputDeviceID, row.DrivenAt, row.Err == nil)
		}
	}
}
