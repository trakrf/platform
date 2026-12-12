package serve

import (
	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/arbitration"
	"github.com/trakrf/platform/backend/internal/assetevent"
	"github.com/trakrf/platform/backend/internal/crossing"
	"github.com/trakrf/platform/backend/internal/detection"
	"github.com/trakrf/platform/backend/internal/geofence"
	"github.com/trakrf/platform/backend/internal/ingest"
	"github.com/trakrf/platform/backend/internal/presence"
	"github.com/trakrf/platform/backend/internal/storage"
)

// orgStageDeps is what every org's stages share. The geofence engine is among
// them: its state is locked per org, and the simulator drives it too.
type orgStageDeps struct {
	log            *zerolog.Logger
	geofence       *geofence.Engine
	store          *storage.Storage
	recorder       *detection.Recorder
	arbCfg         arbitration.Config
	presenceSystem presence.Tuning
	presenceTuning *presence.TuningSource
	crossingCfg    crossing.Config
}

// newOrgStages builds one org's stateful stages (TRA-1420). Each org's ingest
// actor calls it, so the crossing tracker's and the arbiter's state belong to
// that actor alone; everything else it builds must be fresh per call too.
//
// Geofence runs first, so the relay decision is not behind the other writes.
func newOrgStages(d orgStageDeps) ingest.Stages {
	arbStage := arbitration.NewStage(arbitration.New(d.arbCfg), d.store)
	arbStage.SetTuning(d.presenceSystem, d.presenceTuning)
	return ingest.Stages{
		Detector: detection.NewPipeline(d.log,
			d.geofence.Stage(d.store, d.recorder),
			assetevent.NewMoveStage(d.store, d.recorder),
			crossing.NewStage(crossing.NewTracker(d.crossingCfg), d.store, d.recorder),
		),
		Arbiter: arbStage,
	}
}
