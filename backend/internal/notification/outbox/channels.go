package outbox

import (
	"context"
	"fmt"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
)

// ByChannel sends each delivery through the adapter registered for its
// channel. A channel with no adapter fails permanently: no adapter will
// appear on a retry.
type ByChannel map[notificationdelivery.Channel]ChannelAdapter

var _ ChannelAdapter = ByChannel(nil)

func (b ByChannel) Send(ctx context.Context, cmd Command) (Result, error) {
	adapter, ok := b[cmd.Channel]
	if !ok || adapter == nil {
		return Result{}, unsupportedChannelError{channel: cmd.Channel}
	}
	return adapter.Send(ctx, cmd)
}

// unsupportedChannelError is recorded as last_error_kind channel_unsupported.
type unsupportedChannelError struct {
	channel notificationdelivery.Channel
}

func (e unsupportedChannelError) Error() string {
	return fmt.Sprintf("no notification adapter for channel %q", string(e.channel))
}

func (unsupportedChannelError) ErrorReason() string { return "channel_unsupported" }

// Unwrap lets ClassifyOutcome see a permanent failure.
func (unsupportedChannelError) Unwrap() error { return &ProviderError{Kind: ErrorPermanent} }
