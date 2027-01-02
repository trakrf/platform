//go:build integration

package locationmaps_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/presence"
	"github.com/trakrf/platform/backend/internal/testutil"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

// streamFrame is one SSE frame as the map client reads it.
type streamFrame struct{ event, data string }

// openStream connects to the map's stream over a real server (a recorder
// cannot stream) and returns its frames as they arrive.
// The channel closes when the stream ends. A zero expires means a token
// without an expiry.
func (f *fixture) openStream(site int, expires time.Time) (<-chan streamFrame, *http.Response) {
	f.t.Helper()
	orgID := f.orgID
	claims := &jwt.Claims{UserID: 1, Email: "maps@t.com", CurrentOrgID: &orgID}
	if !expires.IsZero() {
		claims.ExpiresAt = &gojwt.NumericDate{Time: expires}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.r.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserClaimsKey, claims)))
	}))
	ctx, cancel := context.WithCancel(context.Background())
	f.t.Cleanup(func() { cancel(); srv.Close() })
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/location-maps/%d/stream", srv.URL, site), nil)
	require.NoError(f.t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(f.t, err)
	frames := make(chan streamFrame, 16)
	go func() {
		defer close(frames)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		var fr streamFrame
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				fr.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				fr.data = strings.TrimPrefix(line, "data: ")
			case line == "" && fr.event != "":
				frames <- fr
				fr = streamFrame{}
			}
		}
	}()
	return frames, resp
}

func nextFrame(t *testing.T, frames <-chan streamFrame) streamFrame {
	t.Helper()
	select {
	case fr := <-frames:
		return fr
	case <-time.After(5 * time.Second):
		t.Fatal("no frame within 5s")
		return streamFrame{}
	}
}

type wireRecord struct {
	Kind        string `json:"kind"`
	AssetID     int    `json:"asset_id"`
	Source      string `json:"source"`
	LocationID  int    `json:"location_id"`
	Name        string `json:"name"`
	ExternalKey string `json:"external_key"`
	IsPerson    bool   `json:"is_person"`
}

func TestLocationMaps_Stream(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	site := f.location("SITE", nil)
	roomA := f.location("ROOM-A", &site)
	cupboard := f.location("CUPBOARD", &roomA)
	roomB := f.location("ROOM-B", &site)
	elsewhere := f.location("ELSEWHERE", nil)
	f.uploadPNG(site)

	badge := testutil.CreateTestAsset(t, f.db.AdminPool, f.orgID, "BADGE-1")
	_, err := f.db.AdminPool.Exec(ctx, `UPDATE trakrf.assets SET metadata = '{"person": "true"}' WHERE id = $1`, badge.ID)
	require.NoError(t, err)
	pallet := testutil.CreateTestAsset(t, f.db.AdminPool, f.orgID, "PALLET-1")
	outsider := testutil.CreateTestAsset(t, f.db.AdminPool, f.orgID, "OUT-1")
	scan := func(assetID, locID int, at time.Time) {
		_, err := f.db.AdminPool.Exec(ctx, `
			INSERT INTO trakrf.asset_scans (timestamp, org_id, asset_id, location_id) VALUES ($1, $2, $3, $4)`,
			at, f.orgID, assetID, locID)
		require.NoError(t, err)
	}
	now := time.Now()
	scan(badge.ID, roomA, now.Add(-time.Minute))
	scan(pallet.ID, cupboard, now.Add(-2*time.Minute))
	scan(outsider.ID, elsewhere, now.Add(-time.Minute))
	testutil.RefreshAssetScanLatest(t, f.db.AdminPool)

	rr := f.do(http.MethodGet, fmt.Sprintf("/api/v1/location-maps/%d/stream", roomB), nil, nil)
	require.Equal(t, http.StatusNotFound, rr.Code, "no map, no stream")

	frames, resp := f.openStream(site, time.Time{})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))

	// Nobody heard since the engine started: each stored room, confidence 0.
	fr := nextFrame(t, frames)
	require.Equal(t, "snapshot", fr.event)
	var snap struct {
		MapLocationID int          `json:"map_location_id"`
		Records       []wireRecord `json:"records"`
	}
	require.NoError(t, json.Unmarshal([]byte(fr.data), &snap))
	require.Equal(t, site, snap.MapLocationID)
	byAsset := map[int]wireRecord{}
	for _, r := range snap.Records {
		byAsset[r.AssetID] = r
	}
	require.Len(t, byAsset, 2, "the outsider is not in this map's subtree: %s", fr.data)
	require.Equal(t, wireRecord{Kind: "position", AssetID: badge.ID, Source: "stored", LocationID: roomA,
		Name: badge.Name, ExternalKey: "BADGE-1", IsPerson: true}, byAsset[badge.ID])
	require.Contains(t, fr.data, `"confidence":0`)
	require.Equal(t, cupboard, byAsset[pallet.ID].LocationID)
	require.False(t, byAsset[pallet.ID].IsPerson)

	// Changes follow, for this map's subtree only.
	feed := f.engine.Feed()
	feed.Publish(presence.Record{Kind: presence.KindPosition, OrgID: f.orgID, AssetID: outsider.ID,
		Source: presence.SourceRSSIArbiter, LocationID: elsewhere, Confidence: 1})
	feed.Publish(presence.Record{Kind: presence.KindPosition, OrgID: f.orgID, AssetID: badge.ID,
		Source: presence.SourceRSSIArbiter, LocationID: roomB, Confidence: 0.4, AlternateLocationID: &roomA})
	fr = nextFrame(t, frames)
	require.Equal(t, "record", fr.event)
	require.Contains(t, fr.data, fmt.Sprintf(`"alternate_location_id":%d`, roomA))
	var rec wireRecord
	require.NoError(t, json.Unmarshal([]byte(fr.data), &rec))
	require.Equal(t, badge.ID, rec.AssetID, "the outsider's record is not sent")
	require.Equal(t, roomB, rec.LocationID)
	require.Equal(t, "BADGE-1", rec.ExternalKey)

	feed.Publish(presence.Record{Kind: presence.KindNotHeard, OrgID: f.orgID, AssetID: pallet.ID,
		Source: presence.SourceFixedReader, LocationID: cupboard})
	fr = nextFrame(t, frames)
	require.NoError(t, json.Unmarshal([]byte(fr.data), &rec))
	require.Equal(t, "not_heard", rec.Kind)
	require.Equal(t, pallet.ID, rec.AssetID)
	require.Equal(t, "fixed_reader", rec.Source)
}

func TestLocationMaps_StreamEndsWhenTheTokenExpires(t *testing.T) {
	f := newFixture(t)
	site := f.location("SITE", nil)
	f.uploadPNG(site)

	frames, resp := f.openStream(site, time.Now().Add(300*time.Millisecond))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "snapshot", nextFrame(t, frames).event)
	select {
	case fr, open := <-frames:
		require.False(t, open, "got a frame, want the stream to end: %+v", fr)
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived its token")
	}
}
