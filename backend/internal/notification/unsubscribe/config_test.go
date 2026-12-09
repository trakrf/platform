package unsubscribe

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLinksFromEnv(t *testing.T) {
	secret := strings.Repeat("s", 32)
	for _, tc := range []struct {
		name, url, secret, wantErr string
		emailOn, wantLinks         bool
	}{
		{name: "alert email off needs neither", emailOn: false},
		{name: "alert email off ignores bad values", url: "nope", secret: "short", emailOn: false},
		{name: "both set", url: "https://app.example.com", secret: secret, emailOn: true, wantLinks: true},
		{name: "no public address", secret: secret, emailOn: true, wantErr: "NOTIFICATION_PUBLIC_URL"},
		{name: "no secret", url: "https://app.example.com", emailOn: true, wantErr: "NOTIFICATION_UNSUBSCRIBE_SECRET"},
		{name: "bad public address", url: "app.example.com/x", secret: secret, emailOn: true, wantErr: "public address"},
		{name: "short secret", url: "https://app.example.com", secret: "private-short", emailOn: true, wantErr: "at least 32"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NOTIFICATION_PUBLIC_URL", tc.url)
			t.Setenv("NOTIFICATION_UNSUBSCRIBE_SECRET", tc.secret)
			links, err := LinksFromEnv(tc.emailOn)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.NotContains(t, err.Error(), "private-short")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantLinks, links != nil)
			if links != nil {
				require.Equal(t, "https://app.example.com/#unsubscribe?token=x", links.PageURL("x"))
			}
		})
	}
}
