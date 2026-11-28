package presence

import (
	"context"

	"github.com/trakrf/platform/backend/internal/models/report"
)

// storedSnapshotLimit bounds the stored locations one snapshot reads: the same
// bound the location map's presence query uses, far above what a floor plan can
// show.
const storedSnapshotLimit = 5000

// currentLocationLister is the current-locations report; *storage.Storage
// satisfies it.
type currentLocationLister interface {
	ListCurrentLocations(ctx context.Context, orgID int, filter report.CurrentLocationFilter) ([]report.CurrentLocationItem, error)
}

// StoredFromReports is a StoredSource over the current-locations report, the
// same source the reports and the polled map read.
type StoredFromReports struct{ Lister currentLocationLister }

func (s StoredFromReports) StoredLocations(ctx context.Context, orgID int) ([]StoredLocation, error) {
	items, err := s.Lister.ListCurrentLocations(ctx, orgID, report.CurrentLocationFilter{Limit: storedSnapshotLimit})
	if err != nil {
		return nil, err
	}
	out := make([]StoredLocation, 0, len(items))
	for _, it := range items {
		if it.LocationID == nil || it.AssetDeletedAt != nil {
			continue
		}
		out = append(out, StoredLocation{AssetID: it.AssetID, LocationID: *it.LocationID, At: it.LastSeen})
	}
	return out, nil
}
