// Package clientip resolves the address of the person behind a request, for
// rate limiting and audit records.
//
// In production a request reaches the backend as
//
//	client → Cloudflare → GCP load balancer → Traefik → backend
//
// The load balancer keeps the source address (externalTrafficPolicy: Local),
// so the peer Traefik sees is a Cloudflare edge, and Traefik records that peer
// as the right-most X-Forwarded-For entry. Everything to its left was written
// by the caller and can be anything. Cloudflare puts the real client address in
// CF-Connecting-IP, which is only believable when that peer is Cloudflare: the
// public route admits only Cloudflare ranges, but the check here does not rely
// on that.
package clientip

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// HeaderCloudflare is the header Cloudflare sets to the connecting client's
// address.
const HeaderCloudflare = "CF-Connecting-IP"

// FromRequest returns the client address for r as a string with no port.
//
//  1. The peer is the TCP remote address. Only when that peer is private or
//     loopback (Traefik in the cluster, or a proxy in local dev) is the
//     right-most X-Forwarded-For entry taken as the peer instead.
//  2. When the peer is a Cloudflare edge and CF-Connecting-IP parses, that is
//     the client.
//  3. Otherwise the peer is the client.
func FromRequest(r *http.Request) string {
	peer, ok := remoteAddr(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr
	}
	if isInternal(peer) {
		if hop, ok := rightmostForwarded(r.Header.Values("X-Forwarded-For")); ok {
			peer = hop
		}
	}
	if isCloudflare(peer) {
		if c, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get(HeaderCloudflare))); err == nil {
			return c.Unmap().String()
		}
	}
	return peer.String()
}

func remoteAddr(s string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = s
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

// rightmostForwarded returns the last X-Forwarded-For entry across all header
// lines. A malformed last entry is not skipped past: anything to its left came
// from further away and is less trustworthy, not more.
func rightmostForwarded(values []string) (netip.Addr, bool) {
	if len(values) == 0 {
		return netip.Addr{}, false
	}
	last := values[len(values)-1]
	if i := strings.LastIndexByte(last, ','); i >= 0 {
		last = last[i+1:]
	}
	a, err := netip.ParseAddr(strings.TrimSpace(last))
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

func isInternal(a netip.Addr) bool {
	return a.IsPrivate() || a.IsLoopback()
}
