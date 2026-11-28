package locationmaps

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/presence"
)

func TestSubtreeFilter(t *testing.T) {
	f := newSubtreeFilter(map[int]bool{1: true, 3: true})
	pos := func(asset, loc int) presence.Record {
		return presence.Record{Kind: presence.KindPosition, AssetID: asset, LocationID: loc}
	}
	gone := func(asset, loc int) presence.Record {
		return presence.Record{Kind: presence.KindNotHeard, AssetID: asset, LocationID: loc}
	}

	require.False(t, f.forward(pos(10, 9)), "outside the subtree, never shown")
	require.True(t, f.forward(pos(10, 3)), "enters the subtree")
	require.True(t, f.forward(pos(10, 9)), "leaves it: sent once so the client drops it")
	require.False(t, f.forward(pos(10, 9)), "then quiet")

	require.True(t, f.forward(pos(11, 1)))
	require.True(t, f.forward(gone(11, 1)), "not_heard of a shown asset")
	require.False(t, f.forward(gone(12, 9)), "not_heard of an asset never shown")
}
