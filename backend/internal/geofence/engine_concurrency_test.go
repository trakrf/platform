package geofence

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/trakrf/platform/backend/internal/models/outputdevice"
	"github.com/trakrf/platform/backend/internal/storage"
)

// Every org's ingest actor drives this one engine at once (ADR 0028), so its
// state must be safe across orgs. Run under -race: the assertions only show
// that both orgs got through, the race detector shows they did not collide.
func TestEngine_OrgsEvaluateConcurrently(t *testing.T) {
	s := &fakeStore{devices: []outputdevice.OutputDevice{
		dev(11, map[string]any{"auto_off_seconds": float64(1)}), // egress: latch and pulse guard
		dev(12, map[string]any{"mode": "presence"}),
	}}
	d := &fakeDriver{}
	e := newTestEngine(Config{RSSIThreshold: -65, LatchTTL: time.Minute}, s, d)
	defer e.Stop()

	var wg sync.WaitGroup
	for _, org := range []int{1, 2} {
		wg.Go(func() {
			for i := range 200 {
				e.Evaluate(context.Background(), org, int64(i), time.Unix(1000+int64(i), 0),
					[]storage.ResolvedRead{read(fmt.Sprintf("EPC%d", i%7), -50)})
			}
		})
	}
	wg.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, org := range []int{1, 2} {
		if !slices.Contains(s.driveOrgs, org) {
			t.Fatalf("org %d never drove an output; drives by org: %v", org, s.driveOrgs)
		}
	}
}
