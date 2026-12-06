package ingest

import (
	"context"
	"errors"
	"os"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/arbitration"
	"github.com/trakrf/platform/backend/internal/detection"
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

// scanStore is the storage surface handleMessage needs; *storage.Storage
// satisfies it. Narrowed so unit tests can drive a message without a database.
type scanStore interface {
	InsertRawTagScan(ctx context.Context, topic string, payload []byte) (int64, error)
	ResolveScanTopic(ctx context.Context, topic string) (storage.ScanRoute, bool, error)
	PersistReads(ctx context.Context, orgID, scanDeviceID int, tagScanID int64, receivedAt time.Time, reads []scanread.Read) (storage.PersistResult, error)
	PersistReadsDetect(ctx context.Context, orgID, scanDeviceID int, tagScanID int64, receivedAt time.Time, reads []scanread.Read, detect storage.DetectFunc) (storage.PersistResult, error)
	PersistReadsArbitrated(ctx context.Context, orgID, scanDeviceID int, tagScanID int64, receivedAt time.Time, reads []scanread.Read, arbitrate storage.ArbitrateFunc, detect storage.DetectFunc) (storage.PersistResult, error)
}

// Subscriber consumes MQTT reads and derives asset_scans (TRA-900). It is the
// observable replacement for the silent process_tag_scans trigger.
type Subscriber struct {
	cfg      Config
	store    scanStore
	registry *topicroute.Registry // routing map + subscription set (TRA-922)
	eval     ReadEvaluator        // optional; nil disables post-commit evaluation
	feed     ReadPublisher        // optional; nil disables live-feed fan-out
	detector *detection.Pipeline  // optional; nil disables in-transaction detection
	arbiter  *arbitration.Stage   // optional; nil stores every read as observed
	arbCfg   arbitration.Config   // which device types the arbiter decides for
	live     LiveObserver         // optional; nil disables the live tier
	log      zerolog.Logger
	client   mqtt.Client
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

// SetDetector runs d inside each scan's transaction. Call it before Start: the
// message handler reads it without a lock.
func (s *Subscriber) SetDetector(d *detection.Pipeline) { s.detector = d }

// SetArbiter stores the location a decides, not the reporting device's,
// for messages from the device types cfg enables. Call it before Start. The
// arbiter is in-memory, which is safe because the backend runs a single
// ingest consumer (one replica; a second would also double-write asset_scans
// until shared subscriptions land, TRA-907).
func (s *Subscriber) SetArbiter(a *arbitration.Stage, cfg arbitration.Config) {
	s.arbiter, s.arbCfg = a, cfg
}

// SetPresence hands every committed scan to p, the live tier. Call it before
// Start.
func (s *Subscriber) SetPresence(p LiveObserver) { s.live = p }

// Subscribe adds a single topic to the live broker subscription (TRA-922).
// Called by the registry when a scan device is created/updated. While
// disconnected it is a no-op — OnConnect bulk-subscribes the full registry set
// on every (re)connect, which is the source of truth.
func (s *Subscriber) Subscribe(topic string) {
	if s.client == nil || !s.client.IsConnected() {
		return
	}
	if tok := s.client.Subscribe(topic, 1, s.handleMessage); tok.Wait() && tok.Error() != nil {
		s.log.Error().Err(tok.Error()).Str("topic", topic).Msg("subscribe failed")
		return
	}
	s.log.Info().Str("topic", topic).Msg("subscribed")
}

// Unsubscribe drops a single topic from the live broker subscription (TRA-922).
func (s *Subscriber) Unsubscribe(topic string) {
	if s.client == nil || !s.client.IsConnected() {
		return
	}
	if tok := s.client.Unsubscribe(topic); tok.Wait() && tok.Error() != nil {
		s.log.Error().Err(tok.Error()).Str("topic", topic).Msg("unsubscribe failed")
		return
	}
	s.log.Info().Str("topic", topic).Msg("unsubscribed")
}

// Start begins connecting in the background and returns immediately — it never
// blocks server startup on broker availability. ConnectRetry + AutoReconnect
// keep the client trying until the broker is reachable, then OnConnect
// (re)subscribes; every state change is logged. Message handling runs on paho's
// goroutines until Stop.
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
		SetOnConnectHandler(func(c mqtt.Client) {
			// TRA-922: subscribe to exactly the registered publish_topics, not a
			// static filter. Fires on initial connect AND every reconnect, so the
			// full set is (re)subscribed for free. Add/remove between connects is
			// handled incrementally by Subscribe/Unsubscribe via the registry.
			topics := s.registry.Topics()
			if len(topics) == 0 {
				s.log.Info().Msg("connected; no registered topics to subscribe")
				return
			}
			filters := make(map[string]byte, len(topics))
			for _, t := range topics {
				filters[t] = 1
			}
			if tok := c.SubscribeMultiple(filters, s.handleMessage); tok.Wait() && tok.Error() != nil {
				s.log.Error().Err(tok.Error()).Int("count", len(topics)).Msg("bulk subscribe failed")
				return
			}
			s.log.Info().Int("count", len(topics)).Msg("subscribed to registered topics")
		}).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			s.log.Warn().Err(err).Msg("mqtt connection lost; auto-reconnecting")
		})

	s.client = mqtt.NewClient(opts)
	// Do NOT wait on the connect token: with ConnectRetry the token only
	// completes once a connection succeeds, so waiting would hang serve.Run
	// whenever the broker is down at boot. The connection is established
	// asynchronously and self-heals.
	s.client.Connect()
	s.log.Info().Str("client_id", clientID).Msg("mqtt subscriber connecting")
	return nil
}

// Stop disconnects the client (idempotent).
func (s *Subscriber) Stop() {
	if s.client != nil && s.client.IsConnected() {
		s.client.Disconnect(250)
		s.log.Info().Msg("mqtt subscriber disconnected")
	}
}

// handleMessage is the per-message pipeline. It recovers from panics so one bad
// payload never kills ingestion, and it logs/metrics every outcome (no silent
// swallow, unlike the old trigger).
func (s *Subscriber) handleMessage(_ mqtt.Client, m mqtt.Message) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error().Interface("panic", r).Str("topic", m.Topic()).Msg("recovered from panic in handler")
			metricMessages.WithLabelValues("panic").Inc()
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	topic, payload := m.Topic(), m.Payload()
	receivedAt := time.Now() // server time wins over reader timeStampOfRead
	metricMessages.WithLabelValues("received").Inc()

	// 1. Always append to the audit log first (gives us tag_scan_id provenance).
	tagScanID, err := s.store.InsertRawTagScan(ctx, topic, payload)
	if err != nil {
		s.log.Error().Err(err).Str("topic", topic).Msg("audit insert failed")
		metricMessages.WithLabelValues("audit_error").Inc()
		return
	}

	// 2. Route topic -> org/device. Primary path is the in-memory registry (the
	// same set we subscribe to). A miss should not normally happen — we only
	// receive topics we subscribed to — so fall back to resolve_scan_topic
	// (SECURITY DEFINER) defensively, covering any Subscribe/registry race.
	route, found := s.registry.Lookup(topic)
	if !found {
		var err error
		route, found, err = s.store.ResolveScanTopic(ctx, topic)
		if err != nil {
			s.log.Error().Err(err).Str("topic", topic).Msg("topic resolution failed")
			metricMessages.WithLabelValues("resolve_error").Inc()
			return
		}
	}
	if !found {
		s.log.Debug().Str("topic", topic).Msg("unregistered topic; audit kept, no derivation")
		metricMessages.WithLabelValues("unregistered_topic").Inc()
		return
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
	res, err := s.persist(ctx, route, tagScanID, receivedAt, reads)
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
func (s *Subscriber) persist(ctx context.Context, route storage.ScanRoute, tagScanID int64, receivedAt time.Time, reads []scanread.Read) (storage.PersistResult, error) {
	if s.arbiter != nil && s.arbCfg.Enabled(route.DeviceType) {
		return s.persistArbitrated(ctx, route, tagScanID, receivedAt, reads)
	}
	if s.detector == nil {
		res, err := s.store.PersistReads(ctx, route.OrgID, route.ScanDeviceID, tagScanID, receivedAt, reads)
		if err == nil {
			s.observe(route, receivedAt, res, nil)
		}
		return res, err
	}
	run := s.detector.Begin()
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
func (s *Subscriber) persistArbitrated(ctx context.Context, route storage.ScanRoute, tagScanID int64, receivedAt time.Time, reads []scanread.Read) (storage.PersistResult, error) {
	arb := s.arbiter.Begin(route.DeviceType)
	var detect storage.DetectFunc
	var run *detection.Run
	if s.detector != nil {
		run = s.detector.Begin()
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
