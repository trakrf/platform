package notificationdelivery

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChannel_TargetsMember(t *testing.T) {
	cases := map[Channel]bool{
		ChannelEmail: false,
		ChannelSMS:   false,
		ChannelInApp: true,
		"":           false,
		"push":       false,
	}
	for c, want := range cases {
		require.Equal(t, want, c.TargetsMember(), "channel %q", c)
	}
}

// The database's channel CHECK on notification_deliveries (migration 000071)
// allows exactly these values; a new channel needs a migration as well.
func TestChannelValuesMatchSchema(t *testing.T) {
	got := []string{string(ChannelEmail), string(ChannelSMS), string(ChannelInApp)}
	require.Equal(t, []string{"email", "sms", "in_app"}, got)
}
