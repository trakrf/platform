package ingest

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Counters live on the default registry, which serve's /metrics handler exposes.
// They replace the old trigger's silent EXCEPTION WHEN OTHERS with observable
// outcomes for every message and every dropped read.
var (
	metricMessages = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ingest_messages_total",
		Help: "MQTT messages received by the in-backend subscriber, by result.",
	}, []string{"result"}) // received, unregistered_topic, unsupported_device, parse_error, panic, audit_error, resolve_error, derive_error

	metricReadsParsed = promauto.NewCounter(prometheus.CounterOpts{
		Name: "ingest_reads_parsed_total",
		Help: "Tag reads parsed from MQTT payloads.",
	})

	metricAssetScansInserted = promauto.NewCounter(prometheus.CounterOpts{
		Name: "ingest_asset_scans_inserted_total",
		Help: "asset_scans rows inserted by the subscriber.",
	})

	metricAssetScansUpdated = promauto.NewCounter(prometheus.CounterOpts{
		Name: "ingest_asset_scans_updated_total",
		Help: "asset_scans minute rows moved to a new location by zone arbitration.",
	})

	metricMailboxDropped = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ingest_mailbox_dropped_total",
		Help: "MQTT messages dropped unhandled, by mailbox, org and reason.",
	}, []string{"mailbox", "org_id", "reason"}) // mailbox: org, fallback (org_id empty); reason: overflow (full, oldest first), stale (queued past maxLag)

	metricMailboxLag = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "ingest_mailbox_lag_seconds",
		Help:    "Time from a message's arrival to its dequeue, by mailbox and org.",
		Buckets: []float64{.01, .05, .1, .5, 1, 2, 5, 10, 30, 60},
	}, []string{"mailbox", "org_id"})

	metricReadsDropped = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ingest_reads_dropped_total",
		Help: "Parsed reads dropped during derivation, by reason.",
	}, []string{"reason"}) // no_scan_point, no_asset, canary (a location's tag), conflict, arbitration_hold
)

// One series of each for every tracked device; removed when the device stops
// being tracked. Names live only on device_info, so a rename does not start a
// new device_silent series; join them on device_id.
var (
	metricDeviceSilent = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "device_silent",
		Help: "1 when a tracked device has gone silent, 0 when not.",
	}, []string{"org_id", "device_id", "device_type"})

	metricDeviceInfo = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "device_info",
		Help: "Always 1: the current names of a tracked device and its org.",
	}, []string{"org_id", "device_id", "device_type", "org_name", "device_name"})
)
