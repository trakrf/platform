package readercontrol

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/trakrf/platform/backend/internal/readerrpc"
)

func TestPower_SendsTheMethodAndWhoAskedAndDecodesTheAck(t *testing.T) {
	c, cp := newTestClient()
	type out struct {
		res readerrpc.PowerResult
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := c.Power(context.Background(), "trakrf.id/cs463-212", readerrpc.MethodShutdown, "ops@example.com")
		done <- out{res, err}
	}()

	req := waitForRequest(t, cp)
	if req.Method != readerrpc.MethodShutdown {
		t.Fatalf("method = %q", req.Method)
	}
	var sent readerrpc.PowerParams
	if err := json.Unmarshal(req.Params, &sent); err != nil || sent.RequestedBy != "ops@example.com" {
		t.Fatalf("params = %+v (%v)", sent, err)
	}
	result, _ := json.Marshal(readerrpc.PowerResult{Action: "shutdown", InMs: 2000})
	b, _ := readerrpc.Response{ID: req.ID, Dst: req.Src, Result: result}.Marshal()
	c.deliver(b)

	select {
	case o := <-done:
		if o.err != nil {
			t.Fatal(o.err)
		}
		if o.res != (readerrpc.PowerResult{Action: "shutdown", InMs: 2000}) {
			t.Fatalf("result = %+v", o.res)
		}
	case <-time.After(time.Second):
		t.Fatal("Power did not return")
	}
}

func TestPower_RefusedMapsToTypedError(t *testing.T) {
	c, cp := newTestClient()
	errc := make(chan error, 1)
	go func() {
		_, err := c.Power(context.Background(), "trakrf.id/cs463-212", readerrpc.MethodReboot, "")
		errc <- err
	}()
	req := waitForRequest(t, cp)
	b, _ := readerrpc.Response{ID: req.ID, Dst: req.Src, Error: &readerrpc.RPCError{
		Code: readerrpc.CodePowerRefused, Message: "already going down: reboot",
	}}.Marshal()
	c.deliver(b)

	select {
	case err := <-errc:
		var pe *PowerRefusedError
		if !errors.As(err, &pe) {
			t.Fatalf("want *PowerRefusedError, got %v", err)
		}
		if pe.Reason != "already going down: reboot" {
			t.Fatalf("reason = %q", pe.Reason)
		}
	case <-time.After(time.Second):
		t.Fatal("Power did not return")
	}
}

// The daemon's literal; a drift here turns a routine refusal into a 502.
func TestCodePowerRefusedValue(t *testing.T) {
	if readerrpc.CodePowerRefused != -33003 {
		t.Fatalf("CodePowerRefused = %d", readerrpc.CodePowerRefused)
	}
}
