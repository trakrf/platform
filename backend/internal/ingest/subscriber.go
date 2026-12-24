package ingest

import (
	"cmp"
	"context"
	"errors"
	"os"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/actor"
	"github.com/trakrf/platform/backend/internal/arbitration"
	"github.com/trakrf/platform/backend/internal/detection"
	"github.com/trakrf/platform/backend/internal/errtrack"
	"github.com/trakrf/platform/backend/internal/models/scanread"
	"github.com/trakrf/platform/backend/internal/presence"
	"github.com/trakrf/platform/backend/internal/services/topicroute"
	"github.com/trakrf/platform/backend/internal/storage"
)

// ReadEvaluator receives the membership-passing reads of each message so a
// downstream consumer (the TRA-901 geofence engine) can act on them. Defined
// here (not in geofence) so the subscriber depends on a local interface, not the
// engine — keeping ingest free of a geofence import. *geofence.Engine satisfies it.
type ReadEvaluator interface {
	Evaluate(ctx context.Context, orgID int, tagScanID int64, receivedAt time.Time, reads []storage.ResolvedRead)
}

// ReadPublisher receives every parsed read (before membership filtering) for
// live fan-out — the org-scoped SSE Live Reads feed (TRA-924). Unlike the
// geofence path it sees ALL reads, because Live Reads is a coverage diagnostic
// that must surface unknown EPCs too. Defined here so ingest depends on a local
// interface, not the readstream service. Optional; nil disables fan-out.
type ReadPublisher interface {
	Publish(orgID int, topic string, reads []scanread.Read)
}

// LiveObserver receives every committed scan for the live tier of the presence
// layer (ADR 0028). Observe must not block: it is called on the ingest path,
// after commit. *presence.Engine satisfies it.
type LiveObserver interface {
	Observe(presence.Observation)
}

// Liveness is told when the broker connection drops and returns, so device
// timers do not run while no message can arrive, and is told of each message
// whose signal counts. *liveness.Tracker satisfies it.
type Liveness interface {
	Heard(id int, now time.Time)
	Pause()
	Resume(now time.Time)
}

// scanStore is the storage surface the pipeline needs; *storage.Storage
// satisfies it. Narrowed so unit tests can drive a message without a database.
type scanStore interface {
	InsertRawTagScan(ctx context.Context, topic string, payload []byte) (int64, error)
	ResolveScanTopic(ctx context.Context, topic string) (storage.ScanRoute, bool, error)
	PersistReads(ctx context.Context, orgID, scanDeviceID int, tagScanID int64, receivedAt time.Time, reads []scanread.Read) (storage.PersistResult, error)
	PersistReadsDetect(ctx context.Context, orgID, scanDeviceID int, tagScanID int64, receivedAt time.Time, reads []scanread.Read, detect storage.DetectFunc) (storage.PersistResult, error)
	PersistReadsArbitrated(ctx context.Context, orgID, scanDeviceID int, tagScanID int64, receivedAt time.Time, reads []scanread.Read, arbitrate storage.ArbitrateFunc, detect storage.DetectFunc) (storage.PersistResult, error)
	MarkFirstHeartbeat(ctx context.Context, orgID, deviceID int, at time.Time) error
}

// Subscriber consumes MQTT reads and derives asset_scans (TRA-900). It is the
// observable replacement for the silent process_tag_scans trigger.
//
// Each org's messages run on that org's actor, in arrival order, so one slow
// org never delays another's (ADR 0028). The paho handler only routes and
// enqueues; it never takes a database connection, which is what lets paho's
// OrderMatters stay at its default without serialising every org.
type Subscriber struct {
	cfg       Config
	store     scanStore
	registry  *topicroute.Registry // routing map + subscription set (TRA-922)
	eval      ReadEvaluator        // optional; nil disables post-commit evaluation
	feed      ReadPublisher        // optional; nil disables live-feed fan-out
	newStages func() Stages        // optional; nil runs no detector and no arbiter
	arbCfg    arbitration.Config   // which device types the arbiter decides for
	live      LiveObserver         // optional; nil disables the live tier
	liveness  Liveness             // optional; nil leaves device timers alone
	mailbox   int                  // each mailbox's capacity; 0 means defaultMailbox
	maxLag    time.Duration        // oldest a message may be at dequeue; 0 means defaultMaxLag
	log       zerolog.Logger
	client    mqtt.Client

	mu       sync.Mutex
	orgs     map[int]*orgPipeline
	fallback *actor.Actor[message] // registry misses: audit, then resolve
	marking  map[int]bool          // readers whose first heartbeat is being saved
	stopped  bool
}

// NewSubscriber builds a subscriber. It does not connect; call Start. eval and
// feed may each be nil (no post-commit evaluation / no live-feed fan-out). The
// subscriber registers itself as the registry's SubscriptionManager so CRUD and
// the reconcile ticker drive its broker subscriptions (TRA-922).
func NewSubscriber(cfg Config, store *storage.Storage, registry *topicroute.Registry, eval ReadEvaluator, feed ReadPublisher, log *zerolog.Logger) *Subscriber {
	s := &Subscriber{cfg: cfg, store: store, registry: registry, eval: eval, feed: feed, log: log.With().Str("component", "ingest").Logger()}
	registry.SetManager(s)
	return s
}

// SetStages builds each org's stateful stages, once, when its actor starts:
// the detector runs inside each scan's transaction, and the arbiter stores the
// location it decides, not the reporting device's, for messages from the
// device types arbCfg enables. Call it before Start. Their state is in-memory,
// which is safe because the backend runs a single ingest consumer (one
// replica; a second would also double-write asset_scans until shared
// subscriptions land, TRA-907).
func (s *Subscriber) SetStages(newStages func() Stages, arbCfg arbitration.Config) {
	s.newStages, s.arbCfg = newStages, arbCfg
}

// SetPresence hands every committed scan to p, the live tier. Call it before
// Start.
func (s *Subscriber) SetPresence(p LiveObserver) { s.live = p }

// SetLiveness pauses l when the broker connection is lost and resumes it when
// the broker is connected. Call it before Start.
func (s *Subscriber) SetLiveness(l Liveness) { s.liveness = l }

// Subscribe adds a single topic to the live broker subscription (TRA-922).
// Called by the registry when a scan device is created/updated. While
// disconnected it is a no-op — OnConnect bulk-subscribes the full registry set
// on every (re)connect, which is the source of truth.
func (s *Subscriber) Subscribe(topic string) {
	if s.client == nil || !s.client.IsConnected() {
		return
	}
	if tok := s.client.Subscribe(topic, 1, s.handleMessage); !tok.WaitTimeout(brokerWaitTimeout) || tok.Error() != nil {
		s.log.Error().Err(cmp.Or(tok.Error(), context.DeadlineExceeded)).Str("topic", topic).Msg("subscribe failed")
		return
	}
	s.log.Info().Str("topic", topic).Msg("subscribed")
}

// Unsubscribe drops a single topic from the live broker subscription (TRA-922).
func (s *Subscriber) Unsubscribe(topic string) {
	if s.client == nil || !s.client.IsConnected() {
		return
	}
	if tok := s.client.Unsubscribe(topic); !tok.WaitTimeout(brokerWaitTimeout) || tok.Error() != nil {
		s.log.Error().Err(cmp.Or(tok.Error(), context.DeadlineExceeded)).Str("topic", topic).Msg("unsubscribe failed")
		return
	}
	s.log.Info().Str("topic", topic).Msg("unsubscribed")
}

// Start begins connecting in the background and returns immediately — it never
// blocks server startup on broker availability. ConnectRetry + AutoReconnect
// keep the client trying until the broker is reachable, then OnConnect
// (re)subscribes; every state change is logged. Messages run on the org actors
// until Stop.
func (s *Subscriber) Start() error {
	clientID := s.cfg.ClientID
	if host, _ := os.Hostname(); host != "" {
		clientID = clientID + "-" + host // unique per replica; avoid duplicate-id disconnect loops
	}

	opts := mqtt.NewClientOptions().
		AddBroker(s.cfg.URL).
		SetClientID(clientID).
		SetCleanSession(true).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(5 * time.Second).
		SetOnConnectHandler(s.onConnect).
		SetConnectionLostHandler(s.onConnectionLost)

	s.client = mqtt.NewClient(opts)
	// Do NOT wait on the connect token: with ConnectRetry the token only
	// completes once a connection succeeds, so waiting would hang serve.Run
	// whenever the broker is down at boot. The connection is established
	// asynchronously and self-heals.
	s.client.Connect()
	s.log.Info().Str("client_id", clientID).Msg("mqtt subscriber connecting")
	return nil
}

// Stop disconnects the client, then stops every actor, dropping what is
// queued: reads are QoS 0, and nothing replays them. Idempotent. It pauses the
// device timers first: paho does not call the connection-lost handler for
// Disconnect, and a timer must not log a device silent while the disconnect
// waits or after the subscriber is gone.
func (s *Subscriber) Stop() {
	s.mu.Lock()
	s.stopped = true // with the pause, under mu: see resumeUnlessStopped
	if s.liveness != nil {
		s.liveness.Pause()
	}
	s.mu.Unlock()
	if s.client != nil && s.client.IsConnected() {
		s.client.Disconnect(250)
		s.log.Info().Msg("mqtt subscriber disconnected")
	}
	s.stopActors()
}

// handleMessage routes a message to its org's actor. It runs on paho's one
// ordered goroutine for every org, so it must never block: no database, no
// waiting on a full mailbox. A topic the registry does not know goes to the
// fallback, which can afford the database lookup.
func (s *Subscriber) handleMessage(_ mqtt.Client, m mqtt.Message) {
	metricMessages.WithLabelValues("received").Inc()
	// Server time wins over reader timeStampOfRead, and it is the arrival time:
	// time spent queued must not shift what the reads are judged at.
	msg := message{topic: m.Topic(), payload: m.Payload(), receivedAt: time.Now()}
	// A registry miss detours through the fallback before reaching its org, so a
	// later message for that org which hits the registry can overtake it. Misses
	// only happen in the Subscribe/registry race, so this is accepted. A miss is
	// not heard: its route is known only after the fallback's database lookup.
	if route, ok := s.registry.Lookup(msg.topic); ok {
		s.heard(route, msg)
		s.enqueue(job{message: msg, route: route})
		return
	}
	if fb := s.fallbackActor(); fb != nil {
		fb.Submit(msg)
	}
}

// recoverMessage keeps one bad payload from killing the actor running it.
func (s *Subscriber) recoverMessage(topic string) {
	if r := recover(); r != nil {
		s.log.Error().Interface("panic", r).Str("topic", topic).Msg("recovered from panic in handler")
		metricMessages.WithLabelValues("panic").Inc()
		errtrack.CapturePanic(context.Background(), "ingest.message", r, map[string]string{"topic": topic})
	}
}

// audit appends the message to the audit log, which gives every derived row
// its tag_scan_id provenance.
func (s *Subscriber) audit(ctx context.Context, m message) (int64, bool) {
	tagScanID, err := s.store.InsertRawTagScan(ctx, m.topic, m.payload)
	if err != nil {
		s.log.Error().Err(err).Str("topic", m.topic).Msg("audit insert failed")
		metricMessages.WithLabelValues("audit_error").Inc()
		return 0, false
	}
	return tagScanID, true
}

// resolve routes a message the registry missed, on the fallback actor. A miss
// should not normally happen — we only receive topics we subscribed to — so
// resolve_scan_topic (SECURITY DEFINER) covers any Subscribe/registry race.
// The audit row is written first either way, so an unregistered topic is kept.
func (s *Subscriber) resolve(m message) (job, bool) {
	defer s.recoverMessage(m.topic)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tagScanID, ok := s.audit(ctx, m)
	if !ok {
		return job{}, false
	}
	route, found, err := s.store.ResolveScanTopic(ctx, m.topic)
	if err != nil {
		s.log.Error().Err(err).Str("topic", m.topic).Msg("topic resolution failed")
		metricMessages.WithLabelValues("resolve_error").Inc()
		return job{}, false
	}
	if !found {
		s.log.Debug().Str("topic", m.topic).Msg("unregistered topic; audit kept, no derivation")
		metricMessages.WithLabelValues("unregistered_topic").Inc()
		return job{}, false
	}
	return job{message: m, route: route, tagScanID: tagScanID}, true
}

// derive is the per-message pipeline, on the org's actor with that org's
// stages. It logs/metrics every outcome (no silent swallow, unlike the old
// trigger).
func (s *Subscriber) derive(st Stages, j job) {
	defer s.recoverMessage(j.topic)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	topic, payload, route, receivedAt, tagScanID := j.topic, j.payload, j.route, j.receivedAt, j.tagScanID
	// 1–2. A registry hit is audited here; the fallback audited and routed a miss.
	if tagScanID == 0 {
		var ok bool
		if tagScanID, ok = s.audit(ctx, j.message); !ok {
			return
		}
	}

	// 3. Parse by registered device type.
	reads, err := Parse(route.DeviceType, payload)
	if errors.Is(err, ErrUnsupportedDevice) {
		s.log.Debug().Str("topic", topic).Str("device_type", route.DeviceType).Msg("unsupported device type; deferred")
		metricMessages.WithLabelValues("unsupported_device").Inc()
		return
	}
	if err != nil {
		s.log.Error().Err(err).Str("topic", topic).Msg("parse failed")
		metricMessages.WithLabelValues("parse_error").Inc()
		return
	}
	metricReadsParsed.Add(float64(len(reads)))

	// 3b. Live-feed fan-out (TRA-924): hand the full parsed set to the org-scoped
	// SSE feed before membership filtering — Live Reads is a coverage diagnostic
	// and must surface unknown EPCs too. Best-effort and non-blocking (the
	// broadcaster drops for slow clients); never affects derivation.
	if s.feed != nil {
		s.feed.Publish(route.OrgID, topic, reads)
	}

	// 4. Derive asset_scans under org context (RLS-correct), with detection in the
	// same transaction.
	res, err := s.persist(ctx, st, route, tagScanID, receivedAt, reads)
	if err != nil {
		// The raw message is already durable in tag_scans (audit row above), so a
		// transient failure here loses only the derivation, which is reproducible
		// from the audit log. Replay/backfill is owned by the cutover work (TRA-907).
		s.log.Error().Err(err).Str("topic", topic).Int("org_id", route.OrgID).Int64("tag_scan_id", tagScanID).Msg("derivation failed")
		metricMessages.WithLabelValues("derive_error").Inc()
		return
	}
	metricAssetScansInserted.Add(float64(res.Inserted))
	metricAssetScansUpdated.Add(float64(res.Updated))
	for reason, n := range res.Dropped {
		metricReadsDropped.WithLabelValues(reason).Add(float64(n))
	}

	// 5. Post-commit evaluation. Best-effort and outside the derivation
	// transaction: a slow or failed consumer must never lose a scan. Only the
	// membership-passing reads are handed off.
	if s.eval != nil && len(res.Resolved) > 0 {
		s.eval.Evaluate(ctx, route.OrgID, tagScanID, receivedAt, res.Resolved)
	}

	s.logMessageProcessed(topic, route.OrgID, res, len(reads))
}

// persist derives the message's asset_scans. With a detector, its stages write
// inside the same transaction, and the outcome is reported to them before persist
// returns: outputs drive here, after commit and before post-commit evaluation.
func (s *Subscriber) persist(ctx context.Context, st Stages, route storage.ScanRoute, tagScanID int64, receivedAt time.Time, reads []scanread.Read) (storage.PersistResult, error) {
	if st.Arbiter != nil && s.arbCfg.Enabled(route.DeviceType) {
		return s.persistArbitrated(ctx, st, route, tagScanID, receivedAt, reads)
	}
	if st.Detector == nil {
		res, err := s.store.PersistReads(ctx, route.OrgID, route.ScanDeviceID, tagScanID, receivedAt, reads)
		if err == nil {
			s.observe(route, receivedAt, res, nil)
		}
		return res, err
	}
	run := st.Detector.Begin()
	// A deferred check, so a panic that escapes the scan transaction still reports
	// the rollback. committed is set before Committed runs: a panic in a drive must
	// not undo a scan that did commit.
	committed := false
	defer func() {
		if !committed {
			run.RolledBack()
		}
	}()
	res, err := s.store.PersistReadsDetect(ctx, route.OrgID, route.ScanDeviceID, tagScanID, receivedAt, reads, run.Detect)
	if err != nil {
		return res, err
	}
	committed = true
	run.Committed()
	s.observe(route, receivedAt, res, nil)
	return res, nil
}

// persistArbitrated is persist for an arbitrated device type. The arbiter's
// decision commits only with the scan; detection, when configured, runs in the
// same transaction exactly as on the ordinary path.
func (s *Subscriber) persistArbitrated(ctx context.Context, st Stages, route storage.ScanRoute, tagScanID int64, receivedAt time.Time, reads []scanread.Read) (storage.PersistResult, error) {
	arb := st.Arbiter.Begin(route.DeviceType)
	var detect storage.DetectFunc
	var run *detection.Run
	if st.Detector != nil {
		run = st.Detector.Begin()
		detect = run.Detect
	}
	committed := false
	defer func() {
		if !committed && run != nil {
			run.RolledBack()
		}
	}()
	res, err := s.store.PersistReadsArbitrated(ctx, route.OrgID, route.ScanDeviceID, tagScanID, receivedAt, reads, arb.Arbitrate, detect)
	if err != nil {
		return res, err
	}
	committed = true
	arb.Committed()
	if run != nil {
		run.Committed()
	}
	s.observe(route, receivedAt, res, arb)
	return res, nil
}

// observe hands a committed scan to the live tier. Never call it for a scan
// that rolled back: the live tier would run ahead of the database.
func (s *Subscriber) observe(route storage.ScanRoute, receivedAt time.Time, res storage.PersistResult, arb *arbitration.Run) {
	if s.live == nil || len(res.Resolved) == 0 {
		return
	}
	s.live.Observe(observation(route, receivedAt, res, arb))
}

// observation is what the live tier sees of a committed scan. For an
// arbitrated scan, the live room and stored room are the arbiter's; otherwise
// each read passes through and a stored read names the stored room.
func observation(route storage.ScanRoute, receivedAt time.Time, res storage.PersistResult, arb *arbitration.Run) presence.Observation {
	o := presence.Observation{
		OrgID:      route.OrgID,
		DeviceType: route.DeviceType,
		ReceivedAt: receivedAt,
		Reads:      make([]presence.ObservedRead, 0, len(res.Resolved)),
	}
	if arb != nil {
		o.Live, o.Stored = arb.Live(), arb.Stored()
	} else {
		o.Stored = map[int]int{}
	}
	for _, rd := range res.Resolved {
		o.Reads = append(o.Reads, presence.ObservedRead{
			AssetID:     rd.AssetID,
			ScanPointID: rd.ScanPointID,
			LocationID:  rd.LocationID,
			RSSI:        rd.RSSI,
			ReaderAt:    rd.ReaderTimestamp,
			ScanPoint:   presence.ParseOverrides(rd.PresenceTuning),
		})
		if arb == nil && rd.Stored && rd.LocationID != nil {
			o.Stored[rd.AssetID] = *rd.LocationID
		}
	}
	return o
}

// logMessageProcessed emits the per-message processing summary. It is Debug, not
// Info, by design (TRA-974): at real read volume (~1-2 msg/sec/topic across many
// readers) an Info line per message is a log firehose — pure cost and noise.
// Silent in normal operation, recoverable via LOG_LEVEL=debug when troubleshooting.
// No observability is lost: the parsed/inserted/dropped counts are exported as
// Prometheus metrics (metricReadsParsed, metricAssetScansInserted, metricReadsDropped).
func (s *Subscriber) logMessageProcessed(topic string, orgID int, res storage.PersistResult, parsed int) {
	s.log.Debug().
		Str("topic", topic).Int("org_id", orgID).
		Int("parsed", parsed).Int("inserted", res.Inserted).
		Interface("dropped", res.Dropped).
		Msg("ingest message processed")
}
