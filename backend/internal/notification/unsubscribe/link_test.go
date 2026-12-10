package unsubscribe

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func newLinks(t *testing.T, secret string) *Links {
	t.Helper()
	links, err := NewLinks("https://app.example.com", secret)
	require.NoError(t, err)
	return links
}

func TestToken_RoundTrips(t *testing.T) {
	links := newLinks(t, testSecret)
	orgID, deliveryID, ok := links.Verify(links.Token(42, 9007199254740993))
	require.True(t, ok)
	require.Equal(t, 42, orgID)
	require.Equal(t, int64(9007199254740993), deliveryID)
}

// A retry must send the same email byte for byte or the provider refuses it.
func TestToken_IsTheSameEveryTime(t *testing.T) {
	first := newLinks(t, testSecret).Token(42, 7)
	require.NotEmpty(t, first)
	require.Equal(t, first, newLinks(t, testSecret).Token(42, 7), "also after a restart")
	require.NotEqual(t, first, newLinks(t, testSecret).Token(42, 8))
	require.NotEqual(t, first, newLinks(t, testSecret).Token(43, 7))
}

func TestVerify_RejectsAnythingNotSignedByUs(t *testing.T) {
	links := newLinks(t, testSecret)
	token := links.Token(42, 7)
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3)
	for name, bad := range map[string]string{
		"empty":              "",
		"no signature":       parts[0] + "." + parts[1],
		"empty signature":    parts[0] + "." + parts[1] + ".",
		"another org":        "43." + parts[1] + "." + parts[2],
		"another delivery":   parts[0] + ".8." + parts[2],
		"moved separator":    "4.2" + parts[1] + "." + parts[2],
		"extra part":         token + ".x",
		"shortened":          token[:len(token)-4],
		"signed by another":  newLinks(t, strings.Repeat("z", 32)).Token(42, 7),
		"not base64":         parts[0] + "." + parts[1] + ".!!!",
		"very long":          strings.Repeat("9", 1<<16),
		"trailing line feed": token + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, ok := links.Verify(bad)
			require.False(t, ok)
		})
	}
}

func TestURLs(t *testing.T) {
	for _, base := range []string{"https://app.example.com", "https://app.example.com/"} {
		links, err := NewLinks(base, testSecret)
		require.NoError(t, err)
		token := links.Token(42, 7)

		require.Equal(t, "https://app.example.com/#unsubscribe?token="+token, links.PageURL(token))
		oneClick, err := url.Parse(links.OneClickURL(token))
		require.NoError(t, err)
		require.Equal(t, "app.example.com/api/v1/notifications/unsubscribe/one-click", oneClick.Host+oneClick.Path)
		require.Equal(t, token, oneClick.Query().Get("token"))
	}
}

func TestNewLinks_RejectsUnusableSettings(t *testing.T) {
	for name, tc := range map[string]struct{ base, secret string }{
		"no address":         {"", testSecret},
		"relative address":   {"/app", testSecret},
		"no host":            {"https://", testSecret},
		"not a web address":  {"ftp://app.example.com", testSecret},
		"address with path":  {"https://app.example.com/x", testSecret},
		"address with query": {"https://app.example.com?x=1", testSecret},
		"address with login": {"https://user:private@app.example.com", testSecret},
		"no secret":          {"https://app.example.com", ""},
		"short secret":       {"https://app.example.com", "private-short"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewLinks(tc.base, tc.secret)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "private")
		})
	}
}
