package locationmaps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/trakrf/platform/backend/internal/middleware"
	modelerrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/presence"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

// heartbeatInterval keeps an idle stream alive through proxies, as the other
// SSE handlers do.
const heartbeatInterval = 20 * time.Second

// liveRecord is a position record with the asset fields the map shows. Ids are
// the same surrogate ids the rest of this internal surface uses.
type liveRecord struct {
	presence.Record
	Name        string `json:"name"`
	ExternalKey string `json:"external_key"`
	IsPerson    bool   `json:"is_person"`
}

type assetInfo struct {
	name, externalKey string
	person            bool
}

// subtreeFilter decides which records a map's stream sends: those in the map's
// subtree, plus the next record of an asset last shown there, so the client
// sees it leave.
type subtreeFilter struct {
	in    map[int]bool
	shown map[int]bool
}

func newSubtreeFilter(in map[int]bool) *subtreeFilter {
	return &subtreeFilter{in: in, shown: map[int]bool{}}
}

func (f *subtreeFilter) forward(r presence.Record) bool {
	in := f.in[r.LocationID]
	send := in || f.shown[r.AssetID]
	if in && r.Kind == presence.KindPosition {
		f.shown[r.AssetID] = true
	} else {
		delete(f.shown, r.AssetID)
	}
	return send
}

// Stream sends the map's live position records over SSE: a `snapshot` frame
// of every asset in the map's subtree on connect, then a `record` frame per
// change from the presence feed. The client rolls records up to pinned zones.
// It ends when the caller's login token expires. A reconnect takes a fresh
// snapshot; there is no replay.
func (h *Handler) Stream(w http.ResponseWriter, r *http.Request) {
	orgID, locationID, reqID, ok := h.request(w, r)
	if !ok {
		return
	}
	if h.live == nil {
		httputil.WriteJSONError(w, r, http.StatusServiceUnavailable, modelerrors.ErrInternal, "live presence is not running", reqID)
		return
	}
	ctx := r.Context()
	m, err := h.store.GetLocationMap(ctx, orgID, locationID)
	if err != nil {
		internalError(w, r, err, reqID)
		return
	}
	if m == nil {
		httputil.Respond404(w, r, "this location has no map", reqID)
		return
	}
	desc, err := h.store.GetDescendants(ctx, orgID, locationID)
	if err != nil {
		internalError(w, r, err, reqID)
		return
	}
	in := map[int]bool{locationID: true}
	for _, d := range desc {
		if d.DeletedAt == nil {
			in[d.ID] = true
		}
	}
	filter := newSubtreeFilter(in)

	// Subscribe before the snapshot, so a change racing it is not lost; the
	// client applies records in order over the snapshot.
	ch, cancel := h.live.Feed().Subscribe(orgID)
	defer cancel()
	snap, err := h.live.Snapshot(ctx, orgID)
	if err != nil {
		internalError(w, r, err, reqID)
		return
	}
	var first []presence.Record
	for _, rec := range snap {
		if filter.forward(rec) && rec.Kind == presence.KindPosition {
			first = append(first, rec)
		}
	}
	info := map[int]assetInfo{}
	if err := h.lookupAssets(ctx, orgID, first, info); err != nil {
		internalError(w, r, err, reqID)
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{}) // long-lived: lift the server's WriteTimeout
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	records := make([]liveRecord, 0, len(first))
	for _, rec := range first {
		records = append(records, enrich(rec, info))
	}
	if err := writeFrame(w, rc, "snapshot", map[string]any{"map_location_id": locationID, "records": records}); err != nil {
		return
	}

	ctx, stop := middleware.StreamContext(r)
	defer stop()
	hb := time.NewTicker(heartbeatInterval)
	defer hb.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-hb.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case rec := <-ch:
			if !filter.forward(rec) {
				continue
			}
			if _, known := info[rec.AssetID]; !known {
				// A lookup failure is not worth the stream: send the record nameless.
				_ = h.lookupAssets(ctx, orgID, []presence.Record{rec}, info)
			}
			if err := writeFrame(w, rc, "record", enrich(rec, info)); err != nil {
				return
			}
		}
	}
}

// lookupAssets adds the name, external key and person flag of each record's
// asset to info.
func (h *Handler) lookupAssets(ctx context.Context, orgID int, recs []presence.Record, info map[int]assetInfo) error {
	if len(recs) == 0 {
		return nil
	}
	ids := make([]int, 0, len(recs))
	for _, r := range recs {
		ids = append(ids, r.AssetID)
	}
	assets, err := h.store.GetAssetsByIDs(ctx, orgID, ids)
	if err != nil {
		return err
	}
	people, err := h.store.ListPersonAssetIDs(ctx, orgID)
	if err != nil {
		return err
	}
	person := make(map[int]bool, len(people))
	for _, id := range people {
		person[id] = true
	}
	for _, a := range assets {
		info[a.ID] = assetInfo{name: a.Name, externalKey: a.ExternalKey, person: person[a.ID]}
	}
	return nil
}

func enrich(rec presence.Record, info map[int]assetInfo) liveRecord {
	a := info[rec.AssetID]
	return liveRecord{Record: rec, Name: a.name, ExternalKey: a.externalKey, IsPerson: a.person}
}

func writeFrame(w http.ResponseWriter, rc *http.ResponseController, event string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	return rc.Flush()
}
