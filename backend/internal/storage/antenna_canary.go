package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/trakrf/platform/backend/internal/models/scandevice"
)

// canaryKey is one antenna reading one tag that belongs to a location.
type canaryKey struct{ scanPointID, tagID int }

// canaryTally sums one message's reads for a canaryKey.
type canaryTally struct {
	reads, rssiCount, rssiSum  int
	rssiMin, rssiMax, lastRSSI *int
}

// addCanary counts a read of a location's tag. An RSSI of 0 means the reader
// sent none (scanread.Read.RSSI).
func (r *PersistResult) addCanary(scanPointID, tagID, rssi int) {
	r.Dropped["canary"]++
	if r.canaries == nil {
		r.canaries = map[canaryKey]*canaryTally{}
	}
	k := canaryKey{scanPointID, tagID}
	t := r.canaries[k]
	if t == nil {
		t = &canaryTally{}
		r.canaries[k] = t
	}
	t.reads++
	if rssi == 0 {
		return
	}
	t.rssiCount++
	t.rssiSum += rssi
	t.lastRSSI = &rssi
	if t.rssiMin == nil || rssi < *t.rssiMin {
		t.rssiMin = &rssi
	}
	if t.rssiMax == nil || rssi > *t.rssiMax {
		t.rssiMax = &rssi
	}
}

// storeCanaries adds the message's canary reads to their minute rows.
func storeCanaries(ctx context.Context, tx pgx.Tx, orgID int, receivedAt time.Time, canaries map[canaryKey]*canaryTally) error {
	for k, t := range canaries {
		// LEAST and GREATEST skip NULLs, so a read without an RSSI changes none.
		_, err := tx.Exec(ctx, `
			INSERT INTO trakrf.antenna_canary_minutes AS m
			   (bucket, org_id, scan_point_id, tag_id, last_seen_at,
			    read_count, rssi_count, rssi_sum, rssi_min, rssi_max, last_rssi)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (org_id, scan_point_id, tag_id, bucket) DO UPDATE SET
			   last_seen_at = GREATEST(m.last_seen_at, EXCLUDED.last_seen_at),
			   read_count   = m.read_count + EXCLUDED.read_count,
			   rssi_count   = m.rssi_count + EXCLUDED.rssi_count,
			   rssi_sum     = m.rssi_sum + EXCLUDED.rssi_sum,
			   rssi_min     = LEAST(m.rssi_min, EXCLUDED.rssi_min),
			   rssi_max     = GREATEST(m.rssi_max, EXCLUDED.rssi_max),
			   last_rssi    = COALESCE(EXCLUDED.last_rssi, m.last_rssi)`,
			receivedAt.Truncate(time.Minute), orgID, k.scanPointID, k.tagID, receivedAt,
			t.reads, t.rssiCount, t.rssiSum, t.rssiMin, t.rssiMax, t.lastRSSI)
		if err != nil {
			return fmt.Errorf("store canary reads for scan point %d: %w", k.scanPointID, err)
		}
	}
	return nil
}

// ListAntennaSightings returns a device's live scan points, by antenna, each
// with the latest sighting of every location tag it read since the given time.
// A tag that has since left its location is left out.
func (s *Storage) ListAntennaSightings(ctx context.Context, orgID, scanDeviceID int, since time.Time) ([]scandevice.AntennaSightings, error) {
	out := []scandevice.AntennaSightings{}
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		// max(bucket) then a join, not DISTINCT ON: see ScanDeviceLocationIDsTx
		// for SkipScan under RLS on the Timescale version prod runs.
		rows, err := tx.Query(ctx, `
			WITH latest AS (
				SELECT m.scan_point_id, m.tag_id, max(m.bucket) AS bucket
				FROM trakrf.antenna_canary_minutes m
				JOIN trakrf.scan_points p ON p.id = m.scan_point_id AND p.org_id = m.org_id
				WHERE m.org_id = $1 AND p.scan_device_id = $2 AND p.deleted_at IS NULL
				  AND m.bucket >= $3
				GROUP BY m.scan_point_id, m.tag_id
			)
			SELECT p.id, COALESCE(p.antenna_port, 1), p.is_active, p.location_id,
			       s.tag_id, s.location_id, s.name, s.last_seen_at, s.last_rssi
			FROM trakrf.scan_points p
			LEFT JOIN (
				SELECT m.scan_point_id, m.tag_id, t.location_id, l.name, m.last_seen_at, m.last_rssi
				FROM latest
				JOIN trakrf.antenna_canary_minutes m USING (scan_point_id, tag_id, bucket)
				JOIN trakrf.tags t ON t.id = m.tag_id AND t.org_id = m.org_id AND t.deleted_at IS NULL
				JOIN trakrf.locations l ON l.id = t.location_id AND l.org_id = m.org_id AND l.deleted_at IS NULL
				WHERE m.org_id = $1 AND m.bucket >= $3
			) s ON s.scan_point_id = p.id
			WHERE p.org_id = $1 AND p.scan_device_id = $2 AND p.deleted_at IS NULL
			ORDER BY p.antenna_port, p.id, s.last_seen_at DESC`,
			orgID, scanDeviceID, since.Truncate(time.Minute))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a scandevice.AntennaSightings
			var tag, loc, rssi *int
			var name *string
			var seen *time.Time
			if err := rows.Scan(&a.ScanPointID, &a.AntennaPort, &a.Enabled, &a.LocationID, &tag, &loc, &name, &seen, &rssi); err != nil {
				return err
			}
			if n := len(out); n == 0 || out[n-1].ScanPointID != a.ScanPointID {
				out = append(out, a)
			}
			if tag != nil {
				last := &out[len(out)-1]
				last.Sightings = append(last.Sightings, scandevice.CanarySighting{
					TagID: *tag, LocationID: *loc, LocationName: *name, LastSeenAt: *seen, RSSI: rssi,
				})
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list antenna canaries: %w", err)
	}
	return out, nil
}
