package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// DriveCause says what drove an output device. The values match the
// output_drives.cause check.
type DriveCause string

const (
	DriveCauseAlarm      DriveCause = "alarm"       // the ON a geofence fire sent
	DriveCauseAlarmRetry DriveCause = "alarm_retry" // a presence output's re-ON while its own ON for the fire has not landed
	DriveCauseRefresh    DriveCause = "refresh"     // a held presence output's re-ON
	DriveCauseAgeOut     DriveCause = "age_out"     // a presence output's OFF on age-out
	DriveCauseTest       DriveCause = "test"        // the test action's ON and OFF
	DriveCauseReset      DriveCause = "reset"       // the reset action's OFF
	DriveCauseDelete     DriveCause = "delete"      // the OFF sent before a delete
)

// DriveResult says how a drive went. The values match the output_drives.result
// check.
type DriveResult string

const (
	DriveResultReceived DriveResult = "received" // the device answered without an error; not proof a horn sounded
	DriveResultSent     DriveResult = "sent"     // handed to the MQTT broker, unconfirmed
	DriveResultError    DriveResult = "error"    // the drive failed
)

// maxDriveErrorBytes caps the stored error text, so a transport that returns
// a whole response body cannot bloat the table.
const maxDriveErrorBytes = 1000

// recordDriveTimeout bounds the write of one call's drive rows. The write is detached
// from the caller's context, so this is the only bound it has.
const recordDriveTimeout = 5 * time.Second

// OutputDriveRow is one drive to record: Err nil means it worked.
type OutputDriveRow struct {
	OutputDeviceID int
	AlarmEventID   *int64 // the fire this ON delivered; nil for every other cause
	On             bool
	Cause          DriveCause
	Err            error
	// Unconfirmed marks a transport that only hands the drive off (the MQTT
	// broker) and never hears from the device: a drive that sent cleanly is
	// recorded as sent, not received. A failure is an error either way.
	Unconfirmed bool
	Latency     time.Duration
	DrivenAt    time.Time
}

// Result says how the drive went.
func (r OutputDriveRow) Result() DriveResult {
	switch {
	case r.Err != nil:
		return DriveResultError
	case r.Unconfirmed:
		return DriveResultSent
	default:
		return DriveResultReceived
	}
}

// OutputDrive is one recorded drive, as read back.
type OutputDrive struct {
	ID             int64
	OutputDeviceID int
	AlarmEventID   *int64
	Edge           string // on | off
	Cause          string
	Result         DriveResult
	Error          *string
	LatencyMs      int
	DrivenAt       time.Time
}

// RecordOutputDrives writes drive rows under org context (RLS), in one
// transaction with a savepoint per row: a row the database rejects costs only
// itself, and its error is returned after the others are written. Callers write a call's rows after all of its drives, so a slow
// database never delays the next device, and treat the write as best-effort:
// a failure here is logged and never changes what the drives did. The write is
// detached from ctx's cancellation, because the drives have already happened:
// an HTTP client hanging up after a test fire must not erase the record of it.
func (s *Storage) RecordOutputDrives(ctx context.Context, orgID int, rows ...OutputDriveRow) error {
	if len(rows) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordDriveTimeout)
	defer cancel()

	var rejected []error
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		for _, row := range rows {
			edge := "off"
			if row.On {
				edge = "on"
			}
			var errText *string
			if row.Err != nil {
				t := cleanDriveError(row.Err.Error())
				errText = &t
			}
			sp, err := tx.Begin(ctx) // a savepoint
			if err != nil {
				return err
			}
			if _, err := sp.Exec(ctx,
				`INSERT INTO trakrf.output_drives
				   (org_id, output_device_id, alarm_event_id, edge, cause, result, error, latency_ms, driven_at)
				 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
				orgID, row.OutputDeviceID, row.AlarmEventID, edge, string(row.Cause), string(row.Result()), errText,
				max(0, row.Latency.Milliseconds()), row.DrivenAt,
			); err != nil {
				rejected = append(rejected, fmt.Errorf("insert output_drive for device %d: %w", row.OutputDeviceID, err))
				if err := sp.Rollback(ctx); err != nil {
					return err
				}
				continue
			}
			if err := sp.Commit(ctx); err != nil {
				return err
			}
		}
		return nil
	})
	return errors.Join(append(rejected, err)...)
}

// ListOutputDrives reads one output device's most recent drives, newest
// first: the per-output activity log.
func (s *Storage) ListOutputDrives(ctx context.Context, orgID, outputDeviceID, limit int) ([]OutputDrive, error) {
	var out []OutputDrive
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, output_device_id, alarm_event_id, edge, cause, result, error, latency_ms, driven_at
			   FROM trakrf.output_drives
			  WHERE org_id = $1 AND output_device_id = $2
			  ORDER BY driven_at DESC, id DESC
			  LIMIT $3`,
			orgID, outputDeviceID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d OutputDrive
			if err := rows.Scan(&d.ID, &d.OutputDeviceID, &d.AlarmEventID, &d.Edge, &d.Cause,
				&d.Result, &d.Error, &d.LatencyMs, &d.DrivenAt); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("list output drives: %w", err)
	}
	return out, nil
}

// cleanDriveError drops NUL and replaces invalid UTF-8, both of which Postgres
// rejects in text, and caps s at maxDriveErrorBytes without splitting a rune.
func cleanDriveError(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
	if len(s) <= maxDriveErrorBytes {
		return s
	}
	cut := maxDriveErrorBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
