package storage

import (
	"context"
	stderrors "errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// The location-delete guard: how many live assets have their latest scan at a
// location. DELETE /locations/{id} refuses while the answer is not zero, so a
// delete cannot leave assets scanned into a soft-deleted location.
//
// Latest-scan-per-asset comes from the same two sources as the current-locations
// report (latestScansCTE): the asset_scan_latest CAGG, and the raw scans the
// CAGG has not materialized. The report splits them at a fixed five minutes ago,
// which is right only while the refresh policy keeps up. A guard must not depend
// on that, so it splits at the CAGG's own watermark: a stalled refresh makes the
// raw tail longer, never wrong.
//
// Reading latest-scan-per-asset off the raw hypertable for the whole org, as
// this guard used to, took 46s on preview (19M rows) against a 10s write
// timeout. This form took 0.11s there, and the same for every location.

// guardCutMarginMinutes is how far below the watermark the split sits. A scan
// row is its asset's row for a whole minute and is updated in place during it,
// so a bucket just under the watermark can still change after it was
// materialized: by a refresh that covered the open minute, or by a write that
// arrives late. Those minutes are read raw instead. Widening this costs read
// work; it is not the correctness boundary for anything older.
const guardCutMarginMinutes = 5

// guardCutQuery returns the split instant: the watermark less the margin.
//
// It is its own statement, run before the count, on purpose. The count's
// snapshot is then the later of the two, so every bucket below this watermark is
// visible to it. Read inside the count, a refresh committing mid-statement could
// hand back a watermark newer than the CAGG rows the statement sees.
//
// A CAGG with nothing materialized reports a watermark at the start of time;
// clamping to the epoch keeps the arithmetic in range and makes the tail read
// every scan, which is the right answer for that state.
var guardCutQuery = `
	SELECT GREATEST(
		_timescaledb_functions.to_timestamp(_timescaledb_functions.cagg_watermark(h.id)),
		TIMESTAMPTZ 'epoch'
	) - INTERVAL '` + strconv.Itoa(guardCutMarginMinutes) + ` minutes'
	FROM timescaledb_information.continuous_aggregates c
	JOIN _timescaledb_catalog.hypertable h
	  ON h.schema_name = c.materialization_hypertable_schema
	 AND h.table_name = c.materialization_hypertable_name
	WHERE c.view_schema = 'trakrf' AND c.view_name = 'asset_scan_latest'
`

// guardCountQuery counts the assets. $1 is org_id, $2 is location_id, $3 is the
// split from guardCutQuery.
//
// The two sources must not overlap here, unlike in the report. A minute row that
// changed location after it was materialized has the same timestamp in both, and
// last() would pick between the stale copy and the live one arbitrarily.
//
// The split is a bind parameter so the planner can drop older asset_scans
// chunks. As a subquery it cannot: the executor then sets up every chunk before
// discarding all but the newest, which measured 2.4s on preview (275 chunks).
var guardCountQuery = `
	WITH fresh_tail AS MATERIALIZED (
		SELECT
			s.asset_id,
			last(s.location_id, s.timestamp) AS location_id,
			max(s.timestamp)                 AS last_seen
		FROM trakrf.asset_scans s
		WHERE s.org_id = $1 AND s.timestamp >= $3
		GROUP BY s.asset_id
	),
	latest_scans AS (
		SELECT asset_id, last(location_id, last_seen) AS location_id
		FROM (
			SELECT
				asset_id,
				last(location_id, last_seen) AS location_id,
				max(last_seen)               AS last_seen
			FROM trakrf.asset_scan_latest
			WHERE org_id = $1 AND bucket < $3
			GROUP BY asset_id
			UNION ALL
			SELECT asset_id, location_id, last_seen FROM fresh_tail
		) per_source
		GROUP BY asset_id
	)
	SELECT COUNT(*)
	FROM trakrf.assets a
	JOIN latest_scans ls ON ls.asset_id = a.id
	WHERE a.org_id = $1 AND ls.location_id = $2 AND a.deleted_at IS NULL
`

// CountActiveAssetsAtLocation returns the number of non-deleted assets whose
// latest scan places them at the location.
//
// Two gaps remain, both narrow. A scan written with a timestamp more than the
// margin below the watermark is not seen until the next refresh. And a scan can
// land between this count and the delete that follows it.
func (s *Storage) CountActiveAssetsAtLocation(ctx context.Context, orgID, locationID int) (int, error) {
	var count int
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		// A NULL or missing cut means the CAGG was not found. Comparing against
		// NULL would read no rows from either source and report zero assets, so
		// refuse rather than let the delete through.
		var cut *time.Time
		if err := tx.QueryRow(ctx, guardCutQuery).Scan(&cut); err != nil {
			return fmt.Errorf("asset_scan_latest watermark: %w", err)
		}
		if cut == nil {
			return stderrors.New("asset_scan_latest watermark is null")
		}
		return tx.QueryRow(ctx, guardCountQuery, orgID, locationID, *cut).Scan(&count)
	})
	if err != nil {
		return 0, fmt.Errorf("failed to count assets at location: %w", err)
	}
	return count, nil
}
