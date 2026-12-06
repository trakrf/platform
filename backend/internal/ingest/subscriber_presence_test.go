package ingest

import (
	"errors"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/detection"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/presence"
	"github.com/trakrf/platform/backend/internal/storage"
)

var t0 = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func ip(v int) *int { return &v }

type observed struct {
	obs    []presence.Observation
	events *eventLog
}

func (o *observed) Observe(obs presence.Observation) {
	o.obs = append(o.obs, obs)
	if o.events != nil {
		o.events.add("observe")
	}
}

func TestHandleMessage_CommittedFixedReaderScanReachesTheLiveTier(t *testing.T) {
	store, events := &fakeScanStore{}, &eventLog{}
	log := zerolog.Nop()
	s := newDetectSubscriber(store, events)
	s.SetDetector(detection.NewPipeline(&log, events))
	live := &observed{events: events}
	s.SetPresence(live)

	s.handleMessage(nil, fakeMessage{})

	require.Len(t, live.obs, 1)
	o := live.obs[0]
	assert.Equal(t, 1, o.OrgID)
	assert.Equal(t, scandevice.DeviceTypeCS463, o.DeviceType)
	assert.Nil(t, o.Live, "not arbitrated: reads pass through")
	require.Len(t, o.Reads, 1)
	assert.Equal(t, 1, o.Reads[0].AssetID)
	assert.False(t, o.ReceivedAt.IsZero())
	assert.Equal(t, []string{"detect", "committed", "observe", "evaluate"}, events.events,
		"after commit and the outputs' drives, before best-effort evaluation")
}

func TestHandleMessage_CommittedGatewayScanCarriesTheArbitersLiveRoom(t *testing.T) {
	store, events := &fakeScanStore{deviceType: scandevice.DeviceTypeGLS10}, &eventLog{}
	s, _ := newArbitratedSubscriber(store, events)
	live := &observed{}
	s.SetPresence(live)

	s.handleMessage(nil, glMessage{})

	require.Len(t, live.obs, 1)
	o := live.obs[0]
	require.NotNil(t, o.Live)
	assert.Equal(t, 10, o.Live[1].LocationID)
	assert.Equal(t, map[int]int{1: 10}, o.Stored)
}

func TestHandleMessage_RolledBackScanNeverReachesTheLiveTier(t *testing.T) {
	for _, dt := range []string{scandevice.DeviceTypeCS463, scandevice.DeviceTypeGLS10} {
		store := &fakeScanStore{deviceType: dt, persistErr: errors.New("commit failed")}
		events := &eventLog{}
		log := zerolog.Nop()
		s, _ := newArbitratedSubscriber(store, events)
		s.SetDetector(detection.NewPipeline(&log, events))
		live := &observed{}
		s.SetPresence(live)

		if dt == scandevice.DeviceTypeGLS10 {
			s.handleMessage(nil, glMessage{})
		} else {
			s.handleMessage(nil, fakeMessage{})
		}
		assert.Empty(t, live.obs, dt)
	}
}

func TestObservation_StoredRoomsOfAnOrdinaryScan(t *testing.T) {
	loc, other := 4, 5
	res := storage.PersistResult{Resolved: []storage.ResolvedRead{
		{AssetID: 1, LocationID: &loc, Stored: true, RSSI: -50, PresenceTuning: []byte(`{"offset_db": 3}`)},
		{AssetID: 2, LocationID: &other, Stored: false, RSSI: -60},
	}}
	o := observation(storage.ScanRoute{OrgID: 9, DeviceType: scandevice.DeviceTypeCS463}, t0, res, nil)
	assert.Equal(t, map[int]int{1: 4}, o.Stored, "a conflict-dropped read stored nothing")
	assert.Equal(t, presence.Overrides{OffsetDB: ip(3)}, o.Reads[0].ScanPoint)
}
