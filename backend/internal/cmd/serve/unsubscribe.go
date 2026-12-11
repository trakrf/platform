package serve

import (
	"time"

	"github.com/go-chi/chi/v5"

	unsubscribehandler "github.com/trakrf/platform/backend/internal/handlers/unsubscribe"
	"github.com/trakrf/platform/backend/internal/notification"
	"github.com/trakrf/platform/backend/internal/notification/unsubscribe"
	"github.com/trakrf/platform/backend/internal/ratelimit"
)

// newUnsubscribeRoutes mounts the public unsubscribe endpoints. links is nil
// when alert email is off, and then nothing is mounted.
func newUnsubscribeRoutes(links *unsubscribe.Links, store unsubscribehandler.Store) notification.RouteRegistrar {
	if links == nil {
		return noRoutes{}
	}
	// Per email, not per caller. A person needs a few requests; this stops one
	// leaked link being used to hammer the database.
	limiter := ratelimit.NewLimiter(ratelimit.Config{
		RatePerMinute: 10,
		Burst:         20,
		IdleTTL:       time.Hour,
		SweepInterval: 10 * time.Minute,
	})
	return unsubscribehandler.NewHandler(links, store, limiter)
}

type noRoutes struct{}

func (noRoutes) RegisterRoutes(chi.Router) {}
