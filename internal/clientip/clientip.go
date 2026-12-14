// Package clientip resolves the address of the client of an HTTP request.
//
// The peer address of a connection is the client only when nothing sits in
// front of the server. Behind a reverse proxy it is the proxy's, so the
// address the proxy reports in X-Forwarded-For is used instead, but only when
// the peer is a proxy the operator listed (BALEIA_TRUSTED_PROXY_CIDRS).
package clientip

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

type ctxKey struct{}

// Resolver finds the client address of a request. The zero value trusts no
// proxy, so the client is always the peer.
type Resolver struct {
	trusted []netip.Prefix
}

// NewResolver trusts the proxies inside prefixes (see ParseCIDRs).
func NewResolver(prefixes []netip.Prefix) *Resolver {
	return &Resolver{trusted: prefixes}
}

// ParseCIDRs parses CIDR blocks, or single addresses, normalizing an
// IPv4-mapped IPv6 block (::ffff:10.0.0.0/104) to its IPv4 form so that it
// covers the address however the listener reports it.
func ParseCIDRs(in []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(in))
	for _, s := range in {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			addr, addrErr := netip.ParseAddr(s)
			if addrErr != nil {
				return nil, fmt.Errorf("%q is not a CIDR block or an IP address", s)
			}
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// Resolve is the client address of r: the peer's host, unless the peer is a
// trusted proxy, in which case it is the right-most X-Forwarded-For entry that
// is a valid address and not a trusted proxy itself. The walk goes from the
// right and skips trusted entries. An entry that cannot be read as an address
// (such as "unknown" or an obfuscated identifier) ends the walk: the chain
// cannot be followed past it, so the client is the peer. Entries to the left
// of the one returned are whatever the client sent and are never used. When
// the header has no such entry, the client is the peer.
func (res *Resolver) Resolve(r *http.Request) string {
	peer := peerHost(r.RemoteAddr)
	if res == nil || len(res.trusted) == 0 || !res.isTrusted(peer) {
		return peer
	}
	var entries []string
	for _, line := range r.Header.Values("X-Forwarded-For") {
		entries = append(entries, strings.Split(line, ",")...)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		addr, ok := parseEntry(entries[i])
		if !ok {
			return peer
		}
		if res.contains(addr) {
			continue
		}
		return addr.String()
	}
	return peer
}

// Middleware resolves the client address once and stores it in the request
// context, where Of finds it.
func (res *Resolver) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), ctxKey{}, res.Resolve(r))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Of is the client address of r as Middleware resolved it. Without the
// middleware it is the peer's host.
func Of(r *http.Request) string {
	if ip, ok := r.Context().Value(ctxKey{}).(string); ok {
		return ip
	}
	return peerHost(r.RemoteAddr)
}

func (res *Resolver) isTrusted(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && res.contains(addr)
}

func (res *Resolver) contains(addr netip.Addr) bool {
	// Prefix.Contains never matches an address with a zone.
	addr = addr.Unmap().WithZone("")
	for _, p := range res.trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// parseEntry reads one X-Forwarded-For entry: an address, or the host:port
// some proxies write.
func parseEntry(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap().WithZone(""), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	return netip.Addr{}, false
}

func peerHost(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil || host == "" {
		return remoteAddr
	}
	return host
}
