package presence

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/report"
)

type fakeLister struct {
	items  []report.CurrentLocationItem
	filter report.CurrentLocationFilter
}

func (f *fakeLister) ListCurrentLocations(_ context.Context, _ int, filter report.CurrentLocationFilter) ([]report.CurrentLocationItem, error) {
	f.filter = filter
	return f.items, nil
}

func TestStoredFromReports(t *testing.T) {
	gone := at(0)
	l := &fakeLister{items: []report.CurrentLocationItem{
		{AssetID: 1, LocationID: ip(5), LastSeen: at(1000)},
		{AssetID: 2, LocationID: nil, LastSeen: at(2000)},
		{AssetID: 3, LocationID: ip(6), LastSeen: at(3000), AssetDeletedAt: &gone},
	}}
	got, err := StoredFromReports{Lister: l}.StoredLocations(context.Background(), 7)
	require.NoError(t, err)
	assert.Equal(t, []StoredLocation{{AssetID: 1, LocationID: 5, At: at(1000)}}, got, "no room or a deleted asset: nothing to show")
	assert.Equal(t, storedSnapshotLimit, l.filter.Limit)
}
