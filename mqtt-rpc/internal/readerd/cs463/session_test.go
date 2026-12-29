package cs463

import (
	"context"
	"errors"
	"testing"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

func TestRPCsReportBusyWhileTheSessionIsHeld(t *testing.T) {
	a := NewAdapter(&fakeOps{}, AdapterConfig{AntennaCount: 4})
	dwell := 100 // a request with nothing to set is refused before the lock
	_ = a.WithSession(func() error {
		_, e1 := a.GetOperProfile(context.Background(), true)
		_, e2 := a.SetOperProfile(context.Background(), readerrpc.ReaderConfig{DwellMs: &dwell}, true)
		_, e3 := a.GetStatus(context.Background())
		for _, err := range []error{e1, e2, e3} {
			var be *readerrpc.BusyError
			if !errors.As(err, &be) {
				t.Errorf("err = %v, want busy", err)
			}
		}
		return nil
	})
}
