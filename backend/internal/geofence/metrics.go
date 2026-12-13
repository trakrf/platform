package geofence

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Counters live on the default registry, which serve's /metrics handler exposes.
// They make every geofence decision observable alongside the ingest counters.
var (
	metricEvaluated = promauto.NewCounter(prometheus.CounterOpts{
		Name: "geofence_evaluated_total",
		Help: "Membership-passing reads evaluated by the geofence engine.",
	})

	metricFired = promauto.NewCounter(prometheus.CounterOpts{
		Name: "geofence_alarms_fired_total",
		Help: "Geofence boundary alarms detected and recorded (post-dedup), whether or not a device was reached, including reads whose output was already pulsing and was not driven. See geofence_alarms_undelivered_total.",
	})

	metricSuppressed = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "geofence_alarms_suppressed_total",
		Help: "Reads that did not fire, by reason.",
	}, []string{"reason"}) // no_rssi, no_location, rssi_below_threshold, latched, startup_grace, pulse_active

	metricFireErrors = promauto.NewCounter(prometheus.CounterOpts{
		Name: "geofence_fire_errors_total",
		Help: "Errors driving output devices or looking them up (best-effort; do not block ingestion).",
	})

	metricDrives = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "geofence_output_drives_total",
		Help: "Output-device drives sent by the geofence engine, by edge and result.",
	}, []string{"edge", "result"}) // edge: on|off; result: received|sent|error

	metricUndelivered = promauto.NewCounter(prometheus.CounterOpts{
		Name: "geofence_alarms_undelivered_total",
		Help: "Alarms whose every output-device drive returned an error when fired. A presence output retries a failed ON on a later read (the next read after one failure, a read at least 2 s on after more), and a retry that lands is recorded in output_drives as alarm_retry. A drive over the broker that published cleanly is not counted: the reader does not confirm it.",
	})

	metricDriveWriteErrors = promauto.NewCounter(prometheus.CounterOpts{
		Name: "geofence_drive_write_errors_total",
		Help: "Errors writing output_drives rows (best-effort; never delays a drive).",
	})

	metricEventWriteErrors = promauto.NewCounter(prometheus.CounterOpts{
		Name: "geofence_event_write_errors_total",
		Help: "Errors writing alarm_events rows (best-effort; do not block ingestion).",
	})
)
