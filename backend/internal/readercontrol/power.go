package readercontrol

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/trakrf/platform/backend/internal/readerrpc"
)

// PowerRefusedError is a Reader.Reboot or Reader.Shutdown the daemon refused
// before doing anything (CodePowerRefused): it is already going down, or an
// update is under way. Routine; the caller may try again later.
type PowerRefusedError struct{ Reason string }

func (e *PowerRefusedError) Error() string { return "power action refused: " + e.Reason }

// Power asks the reader to cleanly reboot or power off. method is
// readerrpc.MethodReboot or readerrpc.MethodShutdown; requestedBy lands in the
// reader's log. The reply acknowledges the request; the action follows InMs
// later, and the reader then goes offline.
func (c *Client) Power(ctx context.Context, base, method, requestedBy string) (readerrpc.PowerResult, error) {
	resp, err := c.call(ctx, base, method, readerrpc.PowerParams{RequestedBy: requestedBy})
	if err != nil {
		return readerrpc.PowerResult{}, err
	}
	if resp.Error != nil {
		if resp.Error.Code == readerrpc.CodePowerRefused {
			return readerrpc.PowerResult{}, &PowerRefusedError{Reason: resp.Error.Message}
		}
		return readerrpc.PowerResult{}, rpcErr(method, resp.Error)
	}
	var res readerrpc.PowerResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return readerrpc.PowerResult{}, fmt.Errorf("readercontrol: decode power result: %w", err)
	}
	return res, nil
}
