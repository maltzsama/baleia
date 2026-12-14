package clientip

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func resolver(t *testing.T, cidrs ...string) *Resolver {
	t.Helper()
	prefixes, err := ParseCIDRs(cidrs)
	if err != nil {
		t.Fatal(err)
	}
	return NewResolver(prefixes)
}

func request(remote string, forwarded ...string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = remote
	for _, v := range forwarded {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func TestResolve(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		trusted   []string
		remote    string
		forwarded []string
		want      string
	}{
		{"no proxies configured uses the peer", nil, "10.0.0.1:4000", []string{"203.0.113.9"}, "10.0.0.1"},
		{"no proxies, peer without a port", nil, "10.0.0.1", nil, "10.0.0.1"},
		{"trusted peer, one client", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"203.0.113.9"}, "203.0.113.9"},
		{"untrusted peer, header ignored", []string{"10.0.0.0/8"}, "198.51.100.7:4000", []string{"203.0.113.9"}, "198.51.100.7"},
		{"forged left-most entry is not used", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"6.6.6.6, 203.0.113.9"}, "203.0.113.9"},
		{"chain of trusted proxies is skipped", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"203.0.113.9, 10.0.0.5, 10.0.0.6"}, "203.0.113.9"},
		{"several header lines read as one list", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"6.6.6.6", "203.0.113.9, 10.0.0.5"}, "203.0.113.9"},
		{"only trusted entries leaves the peer", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"10.0.0.5, 10.0.0.6"}, "10.0.0.1"},
		{"trusted peer without the header", []string{"10.0.0.0/8"}, "10.0.0.1:4000", nil, "10.0.0.1"},
		{"unreadable right-most entry leaves the peer", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"203.0.113.9, not-an-ip, , unknown"}, "10.0.0.1"},
		{"unreadable entry after the client leaves the peer", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"203.0.113.9, unknown"}, "10.0.0.1"},
		{"unreadable entry behind a trusted one leaves the peer", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"203.0.113.9, garbage, 10.0.0.5"}, "10.0.0.1"},
		{"untrusted entry right of an unreadable one is used", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"junk, 198.51.100.7"}, "198.51.100.7"},
		{"only malformed entries leaves the peer", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"garbage, unknown"}, "10.0.0.1"},
		{"entry with a port", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"203.0.113.9:51000"}, "203.0.113.9"},
		{"ipv6 client", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"2001:db8::7"}, "2001:db8::7"},
		{"ipv6 client with brackets and port", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"[2001:db8::7]:443"}, "2001:db8::7"},
		{"ipv6 trusted proxy", []string{"fd00::/8"}, "[fd00::1]:4000", []string{"203.0.113.9"}, "203.0.113.9"},
		{"ipv6 peer outside the trusted range", []string{"fd00::/8"}, "[2001:db8::1]:4000", []string{"203.0.113.9"}, "2001:db8::1"},
		{"ipv4-mapped peer matches an ipv4 block", []string{"10.0.0.0/8"}, "[::ffff:10.0.0.1]:4000", []string{"203.0.113.9"}, "203.0.113.9"},
		{"ipv4-mapped block written in ipv6", []string{"::ffff:10.0.0.0/104"}, "10.0.0.1:4000", []string{"203.0.113.9"}, "203.0.113.9"},
		{"ipv4-mapped client is unmapped", []string{"10.0.0.0/8"}, "10.0.0.1:4000", []string{"::ffff:203.0.113.9"}, "203.0.113.9"},
		{"single address instead of a block", []string{"10.0.0.1"}, "10.0.0.1:4000", []string{"203.0.113.9"}, "203.0.113.9"},
		{"single address does not trust its neighbours", []string{"10.0.0.1"}, "10.0.0.2:4000", []string{"203.0.113.9"}, "10.0.0.2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := resolver(t, tt.trusted...).Resolve(request(tt.remote, tt.forwarded...))
			if got != tt.want {
				t.Errorf("Resolve() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestZeroResolverUsesThePeer(t *testing.T) {
	t.Parallel()
	var nilResolver *Resolver
	for _, res := range []*Resolver{nilResolver, {}} {
		if got := res.Resolve(request("10.0.0.1:1", "203.0.113.9")); got != "10.0.0.1" {
			t.Errorf("Resolve() = %q, want the peer", got)
		}
	}
}

func TestMiddlewareAndOf(t *testing.T) {
	t.Parallel()
	var got string
	h := resolver(t, "10.0.0.0/8").Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = Of(r)
	}))
	h.ServeHTTP(httptest.NewRecorder(), request("10.0.0.1:4000", "203.0.113.9"))
	if got != "203.0.113.9" {
		t.Errorf("Of() behind the middleware = %q, want the forwarded client", got)
	}
	if got := Of(request("192.0.2.1:99", "203.0.113.9")); got != "192.0.2.1" {
		t.Errorf("Of() without the middleware = %q, want the peer", got)
	}
}

func TestParseCIDRs(t *testing.T) {
	t.Parallel()
	if _, err := ParseCIDRs([]string{"10.0.0.0/8", "fd00::/8"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"10.0.0.0/33", "proxy.internal", "10.0.0.0/8/9", ""} {
		if _, err := ParseCIDRs([]string{bad}); err == nil {
			t.Errorf("ParseCIDRs(%q) succeeded, want an error", bad)
		}
	}
}
