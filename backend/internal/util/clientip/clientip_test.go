package clientip

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFromRequest(t *testing.T) {
	const traefik = "10.8.0.12:41234"
	const cfEdge = "162.158.10.20"

	cases := []struct {
		name   string
		remote string
		xff    []string
		cf     string
		want   string
	}{
		{
			name:   "cloudflare route: real client from CF-Connecting-IP",
			remote: traefik, xff: []string{cfEdge}, cf: "203.0.113.7",
			want: "203.0.113.7",
		},
		{
			name:   "caller-supplied XFF entries left of the Traefik hop are ignored",
			remote: traefik, xff: []string{"1.2.3.4, " + cfEdge}, cf: "203.0.113.7",
			want: "203.0.113.7",
		},
		{
			name:   "CF-Connecting-IP from a non-Cloudflare peer is ignored",
			remote: traefik, xff: []string{"198.51.100.9"}, cf: "1.2.3.4",
			want: "198.51.100.9",
		},
		{
			name:   "spoofed left-most XFF does not win",
			remote: traefik, xff: []string{"1.2.3.4, 198.51.100.9"},
			want: "198.51.100.9",
		},
		{
			name:   "XFF split across header lines uses the last line",
			remote: traefik, xff: []string{"1.2.3.4", "198.51.100.9"},
			want: "198.51.100.9",
		},
		{
			name:   "public peer: XFF and CF header are both ignored",
			remote: "198.51.100.9:5555", xff: []string{"1.2.3.4"}, cf: "1.2.3.4",
			want: "198.51.100.9",
		},
		{
			name:   "Cloudflare connecting directly",
			remote: cfEdge + ":443", cf: "2001:db8::1",
			want: "2001:db8::1",
		},
		{
			name:   "garbage CF header falls back to the edge",
			remote: traefik, xff: []string{cfEdge}, cf: "not-an-ip",
			want: cfEdge,
		},
		{
			name:   "garbage XFF falls back to the peer",
			remote: traefik, xff: []string{"nonsense"},
			want: "10.8.0.12",
		},
		{
			name:   "no proxy, no headers",
			remote: "127.0.0.1:9999",
			want:   "127.0.0.1",
		},
		{
			name:   "IPv6 Cloudflare edge",
			remote: "[fd00::5]:80", xff: []string{"2606:4700::1"}, cf: "203.0.113.8",
			want: "203.0.113.8",
		},
		{
			name:   "IPv4-mapped IPv6 is normalised",
			remote: traefik, xff: []string{"::ffff:198.51.100.9"},
			want: "198.51.100.9",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/v1/auth/signup", nil)
			r.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if tc.cf != "" {
				r.Header.Set(HeaderCloudflare, tc.cf)
			}
			require.Equal(t, tc.want, FromRequest(r))
		})
	}
}
