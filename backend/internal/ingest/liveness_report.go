package ingest

import (
	"strconv"
	"sync"

	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/liveness"
	"github.com/trakrf/platform/backend/internal/storage"
)

// reportEntry is what the reporter knows about one tracked device: the label
// values of its metricDeviceSilent series and whether it is silent.
type reportEntry struct {
	labels [5]string // org_id, org_name, device_id, device_name, device_type
	silent bool
}

// LivenessReporter shows the tracker's state as the device_silent gauge and
// log lines. It keeps its own copy of each device's labels, because an event
// does not carry the device type and a sync sends no event.
//
// Lock order is tracker lock, then mu. OnChange runs under the tracker's lock
// and takes mu; nothing may call the tracker while holding mu.
type LivenessReporter struct {
	mu   sync.Mutex
	devs map[int]*reportEntry
	log  zerolog.Logger
}

func NewLivenessReporter(log zerolog.Logger) *LivenessReporter {
	return &LivenessReporter{devs: map[int]*reportEntry{}, log: log}
}

func (e *reportEntry) set() {
	v := 0.0
	if e.silent {
		v = 1
	}
	metricDeviceSilent.WithLabelValues(e.labels[:]...).Set(v)
}

// OnChange is the tracker's onChange callback. An unknown device is ignored.
func (r *LivenessReporter) OnChange(ev liveness.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.devs[ev.Device.ID]
	if !ok {
		return
	}
	e.silent = ev.Silent
	e.set()
	l := r.log.Info()
	msg := "device heard again"
	if ev.Silent {
		l, msg = r.log.Warn(), "device silent"
	}
	l.Int("org_id", ev.Device.OrgID).Str("org_name", ev.Device.OrgName).
		Int("device_id", ev.Device.ID).Str("device_name", ev.Device.Name).Msg(msg)
}

// Sync makes the tracker and the gauge follow the tracked routes. The order
// keeps an event from being lost or from bringing back a removed series:
// entries are added or relabelled first, then the tracker syncs without mu,
// then the entries of removed devices go.
func (r *LivenessReporter) Sync(t *liveness.Tracker, routes []storage.ScanRoute, cfg Config) {
	devices, types := trackedDevices(routes, cfg)

	r.mu.Lock()
	for _, d := range devices {
		labels := [5]string{strconv.Itoa(d.OrgID), d.OrgName, strconv.Itoa(d.ID), d.Name, types[d.ID]}
		e, ok := r.devs[d.ID]
		if !ok {
			e = &reportEntry{labels: labels}
			r.devs[d.ID] = e
		} else if e.labels != labels {
			metricDeviceSilent.DeleteLabelValues(e.labels[:]...)
			e.labels = labels
		} else {
			continue
		}
		e.set() // a new device is at 0; a relabelled one keeps its state
	}
	r.mu.Unlock()

	t.Sync(devices)

	keep := make(map[int]bool, len(devices))
	for _, d := range devices {
		keep[d.ID] = true
	}
	r.mu.Lock()
	for id, e := range r.devs {
		if !keep[id] {
			metricDeviceSilent.DeleteLabelValues(e.labels[:]...)
			delete(r.devs, id)
		}
	}
	r.mu.Unlock()
}
