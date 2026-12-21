package middleware

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// TrustedProxies is the set of networks whose X-Forwarded-For we believe (the
// load balancer or nginx in front of the API). The zero value trusts nobody.
type TrustedProxies struct {
	prefixes []netip.Prefix
}

// ParseTrustedProxies parses CIDRs or bare IPs (a bare IP is a /32 or /128).
func ParseTrustedProxies(entries []string) (TrustedProxies, error) {
	var t TrustedProxies
	for _, raw := range entries {
		e := strings.TrimSpace(raw)
		if e == "" {
			continue
		}
		if strings.Contains(e, "/") {
			p, err := netip.ParsePrefix(e)
			if err != nil {
				return TrustedProxies{}, fmt.Errorf("invalid CIDR %q: %w", e, err)
			}
			t.prefixes = append(t.prefixes, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(e)
		if err != nil {
			return TrustedProxies{}, fmt.Errorf("invalid IP %q: %w", e, err)
		}
		a = a.Unmap()
		t.prefixes = append(t.prefixes, netip.PrefixFrom(a, a.BitLen()))
	}
	return t, nil
}

// Contains reports whether addr is a trusted proxy.
func (t TrustedProxies) Contains(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range t.prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Empty reports whether no proxy is trusted.
func (t TrustedProxies) Empty() bool { return len(t.prefixes) == 0 }

// ClientIP replaces chi's RealIP (H4). It rewrites r.RemoteAddr to the real
// client address so every consumer (login throttling, consent evidence,
// session records, access logs) sees the same value:
//
//   - If the direct peer is not a trusted proxy, the peer address is the
//     client. X-Forwarded-For, X-Real-IP and True-Client-IP are ignored, so a
//     client cannot choose its own IP.
//   - If the peer is trusted, X-Forwarded-For is read right to left, skipping
//     trusted hops; the first untrusted address is the client. Entries to the
//     left of it were written by the client and are never used.
//   - A trusted peer that sent no usable X-Forwarded-For may name the client
//     in X-Real-IP (nginx's convention). True-Client-IP is never used.
func ClientIP(trusted TrustedProxies) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ip := ResolveClientIP(r, trusted); ip != "" {
				r.RemoteAddr = ip
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ResolveClientIP returns the client address for r under the rules of
// ClientIP, or "" if RemoteAddr is unparseable.
func ResolveClientIP(r *http.Request, trusted TrustedProxies) string {
	peer, ok := parseHost(r.RemoteAddr)
	if !ok {
		return ""
	}
	if !trusted.Contains(peer) {
		return peer.String()
	}

	// The peer is our proxy. Walk X-Forwarded-For from the right.
	hops := forwardedFor(r.Header)
	lastTrusted := peer
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			// A malformed hop where we expected a proxy-written address: stop
			// and use the furthest hop we can vouch for.
			return lastTrusted.Unmap().String()
		}
		a = a.Unmap()
		if !trusted.Contains(a) {
			return a.String()
		}
		lastTrusted = a
	}
	if len(hops) > 0 {
		// Every hop is a trusted proxy (internal traffic): the left-most one.
		return lastTrusted.String()
	}
	if xr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
		return xr.Unmap().String()
	}
	return peer.String()
}

// forwardedFor flattens every X-Forwarded-For header line into one hop list.
func forwardedFor(h http.Header) []string {
	var hops []string
	for _, line := range h.Values("X-Forwarded-For") {
		for _, part := range strings.Split(line, ",") {
			if p := strings.TrimSpace(part); p != "" {
				hops = append(hops, p)
			}
		}
	}
	return hops
}

// parseHost parses "ip:port", "[ipv6]:port" or a bare IP.
func parseHost(remote string) (netip.Addr, bool) {
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}
