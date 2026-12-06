package presence

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	metricTuningLookupErrors = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "presence_tuning_lookup_errors_total",
		Help: "Presence tuning lookups that failed and kept the last good value, by tier.",
	}, []string{"tier"})
	metricMailboxDropped = promauto.NewCounter(prometheus.CounterOpts{
		Name: "presence_mailbox_dropped_total",
		Help: "Observations dropped, oldest first, because an org's presence mailbox was full.",
	})
	metricRecords = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "presence_records_total",
		Help: "Live records the presence engine produced, by kind, before the feed's throttle.",
	}, []string{"kind"})
	metricActors = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "presence_org_actors",
		Help: "Orgs with a running presence actor.",
	})
)
