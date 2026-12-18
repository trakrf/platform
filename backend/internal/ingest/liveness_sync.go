package ingest

import (
	"cmp"
	"context"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/liveness"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/storage"
)

// TrackLiveness wires device liveness to the subscriber and returns the tracker.
// Call it before Start. The tracker is paused until the broker connects, so a
// broker that is down at startup does not make every device silent. arm only
// schedules: the tracker calls it under its lock, so Expire must run on the
// timer's own goroutine.
func (s *Subscriber) TrackLiveness(log zerolog.Logger) *liveness.Tracker {
	report := NewLivenessReporter(log)
	var tracker *liveness.Tracker
	tracker = liveness.New(time.Now,
		func(d time.Duration, id int, gen uint64) {
			time.AfterFunc(d, func() { tracker.Expire(id, gen) })
		},
		report.OnChange,
	)
	tracker.Pause()
	syncLiveness := func() { report.Sync(tracker, s.registry.Routes(), s.cfg) }
	s.registry.SetOnReconcile(syncLiveness)
	// The first reconcile ran before this hook existed, so sync once now.
	syncLiveness()
	s.SetLiveness(tracker)
	return tracker
}

// resumeUnlessStopped resumes the tracker if c is open and Stop did not run.
// Stop and the lost handler pause under mu, so with the check under mu too, a
// connection handler that runs late cannot undo that pause. Holding mu here
// cannot deadlock: the tracker and its callbacks never take mu. Call it with mu
// held and only with a tracker set.
func (s *Subscriber) resumeUnlessStopped(c mqtt.Client) {
	if !s.stopped && c.IsConnectionOpen() {
		s.liveness.Resume(time.Now())
	}
}

// onConnect fires on the first connect and on every reconnect (paho runs it
// on its own goroutine).
func (s *Subscriber) onConnect(c mqtt.Client) {
	// TRA-922: subscribe to exactly the registered publish_topics, not a
	// static filter. Fires on initial connect AND every reconnect, so the
	// full set is (re)subscribed for free. Add/remove between connects is
	// handled incrementally by Subscribe/Unsubscribe via the registry.
	topics := s.registry.Topics()
	if len(topics) > 0 {
		filters := make(map[string]byte, len(topics))
		for _, t := range topics {
			filters[t] = 1
		}
		if tok := c.SubscribeMultiple(filters, s.handleMessage); !tok.WaitTimeout(brokerWaitTimeout) || tok.Error() != nil {
			// Resume anyway: paused timers would hide that no read arrives.
			s.log.Error().Err(cmp.Or(tok.Error(), context.DeadlineExceeded)).Int("count", len(topics)).Msg("bulk subscribe failed")
		} else {
			s.log.Info().Int("count", len(topics)).Msg("subscribed to registered topics")
		}
	} else {
		s.log.Info().Msg("connected; no registered topics to subscribe")
	}
	// After the subscribe, so the timers start when reads can arrive. Not if the
	// connection dropped again meanwhile: this handler can run late, and its
	// Resume would undo the lost handler's Pause.
	if s.liveness != nil {
		s.mu.Lock()
		s.resumeUnlessStopped(c)
		s.mu.Unlock()
	}
}

// onConnectionLost fires only for an unexpected loss; paho does not call it
// for a failed first connect or for Disconnect.
func (s *Subscriber) onConnectionLost(c mqtt.Client, err error) {
	if s.liveness != nil {
		s.mu.Lock()
		s.liveness.Pause()
		// Paho runs this handler and onConnect on separate goroutines, so a fast
		// reconnect can resume before this pause lands. If the connection is
		// open again, undo the pause. IsConnected would also be true while
		// reconnecting.
		s.resumeUnlessStopped(c)
		s.mu.Unlock()
	}
	s.log.Warn().Err(err).Msg("mqtt connection lost; auto-reconnecting")
}

// trackedDevices turns the tracked routes into devices, and gives each
// device's type by id (the tracker does not carry it).
func trackedDevices(routes []storage.ScanRoute, cfg Config) ([]liveness.Device, map[int]string) {
	devices := make([]liveness.Device, 0, len(routes))
	types := make(map[int]string, len(routes))
	for _, r := range routes {
		if rl := ruleFor(r, cfg); rl.Tracked {
			devices = append(devices, liveness.Device{
				ID: r.ScanDeviceID, OrgID: r.OrgID, Name: r.Name, OrgName: r.OrgName, Threshold: rl.Threshold,
			})
			types[r.ScanDeviceID] = r.DeviceType
		}
	}
	return devices, types
}

// heard tells the tracker of a message whose signal counts, before the org
// queue. It runs on the MQTT callback for every message: a gateway message or a
// CS463 read costs no decode, and only the tracker's lock can wait. The first
// heartbeat of an active reader starts its save; with no tracker, none is saved.
func (s *Subscriber) heard(route storage.ScanRoute, m message) {
	if s.liveness == nil {
		return
	}
	rl := ruleFor(route, s.cfg)
	if rl.Tracked && (!rl.HeartbeatOnly || isCS463Heartbeat(m.payload)) {
		s.liveness.Heard(route.ScanDeviceID, m.receivedAt)
		return
	}
	if route.IsActive && route.DeviceType == scandevice.DeviceTypeCS463 && route.FirstHeartbeatAt == nil && isCS463Heartbeat(m.payload) {
		s.markFirstHeartbeat(route, m)
	}
}

// markFirstHeartbeat saves a reader's first heartbeat at its arrival time, off
// the callback, then reconciles the registry: the reconcile hook syncs the
// tracker, so the reader is tracked now and not at the next periodic reconcile.
// One save runs for each reader at most; a heartbeat that comes meanwhile is
// dropped, and after a failure the next heartbeat tries again. None starts once
// stopped; one that runs on past Stop finishes, as an actor's item in hand does.
//
// ponytail: one goroutine and one full reconcile for each new reader, so a burst
// of new readers runs that many reconciles at once. Coalesce them if many
// readers come online together.
func (s *Subscriber) markFirstHeartbeat(route storage.ScanRoute, m message) {
	id := route.ScanDeviceID
	s.mu.Lock()
	if s.stopped || s.marking[id] {
		s.mu.Unlock()
		return
	}
	if s.marking == nil {
		s.marking = map[int]bool{}
	}
	s.marking[id] = true
	s.mu.Unlock()

	go func() {
		defer s.recoverMessage(m.topic)
		defer func() {
			s.mu.Lock()
			delete(s.marking, id)
			s.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.store.MarkFirstHeartbeat(ctx, route.OrgID, id, m.receivedAt); err != nil {
			s.log.Error().Err(err).Int("org_id", route.OrgID).Int("scan_device_id", id).Msg("first heartbeat save failed")
			return
		}
		if err := s.registry.Reconcile(ctx); err != nil {
			s.log.Warn().Err(err).Int("scan_device_id", id).Msg("reconcile after first heartbeat failed; the periodic reconcile tracks the reader")
		}
	}()
}
