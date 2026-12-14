package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/clientip"
)

func limiterChain(t *testing.T, proxies []string, burst int) http.Handler {
	t.Helper()
	prefixes, err := clientip.ParseCIDRs(proxies)
	if err != nil {
		t.Fatal(err)
	}
	auth := NewAuthRouteLimiter([]AuthRouteLimit{{Path: "/api/v1/auth/login", Kind: "password", Every: time.Hour, Burst: burst}}, nil, nil)
	t.Cleanup(auth.Stop)
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return clientip.NewResolver(prefixes).Middleware(auth.Middleware(ok))
}

func login(h http.Handler, remote, forwarded string) int {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.RemoteAddr = remote
	if forwarded != "" {
		req.Header.Set("X-Forwarded-For", forwarded)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// TestAuthLimiterPerClientBehindProxy: with the proxy trusted, each client
// behind it has its own bucket.
func TestAuthLimiterPerClientBehindProxy(t *testing.T) {
	t.Parallel()
	h := limiterChain(t, []string{"10.0.0.0/8"}, 2)
	for range 2 {
		if got := login(h, "10.0.0.1:4000", "203.0.113.1"); got != http.StatusOK {
			t.Fatalf("first client = %d, want 200", got)
		}
	}
	if got := login(h, "10.0.0.1:4000", "203.0.113.1"); got != http.StatusTooManyRequests {
		t.Fatalf("first client over its burst = %d, want 429", got)
	}
	if got := login(h, "10.0.0.1:4000", "203.0.113.2"); got != http.StatusOK {
		t.Fatalf("second client = %d, want its own bucket", got)
	}
}

// TestAuthLimiterForgedForwardedEntry: a left-most entry the client made up
// does not move it to a fresh bucket.
func TestAuthLimiterForgedForwardedEntry(t *testing.T) {
	t.Parallel()
	h := limiterChain(t, []string{"10.0.0.0/8"}, 2)
	for i, forged := range []string{"6.6.6.1", "6.6.6.2", "6.6.6.3"} {
		got := login(h, "10.0.0.1:4000", forged+", 203.0.113.1")
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		if got != want {
			t.Fatalf("request %d = %d, want %d", i+1, got, want)
		}
	}
}

// TestAuthLimiterUntrustedPeerHeaderIgnored: a peer outside the trusted
// ranges keeps its own bucket whatever the header says.
func TestAuthLimiterUntrustedPeerHeaderIgnored(t *testing.T) {
	t.Parallel()
	h := limiterChain(t, []string{"10.0.0.0/8"}, 2)
	for i, forged := range []string{"6.6.6.1", "6.6.6.2", "6.6.6.3"} {
		got := login(h, "198.51.100.7:4000", forged)
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		if got != want {
			t.Fatalf("request %d = %d, want %d", i+1, got, want)
		}
	}
}

// TestAuthLimiterWithoutTrustedProxies: the default keys on the peer address,
// as before the setting existed.
func TestAuthLimiterWithoutTrustedProxies(t *testing.T) {
	t.Parallel()
	h := limiterChain(t, nil, 2)
	statuses := []int{
		login(h, "10.0.0.1:4000", "203.0.113.1"),
		login(h, "10.0.0.1:4001", "203.0.113.2"),
		login(h, "10.0.0.1:4002", "203.0.113.3"),
		login(h, "10.0.0.2:4000", "203.0.113.1"),
	}
	want := []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests, http.StatusOK}
	for i := range want {
		if statuses[i] != want[i] {
			t.Fatalf("statuses = %v, want %v", statuses, want)
		}
	}
}

// TestRefreshLimiterPerClientBehindProxy: the refresh limiter reads the same
// resolved address.
func TestRefreshLimiterPerClientBehindProxy(t *testing.T) {
	t.Parallel()
	prefixes, err := clientip.ParseCIDRs([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	rl := NewRateLimiter(RateLimiterConfig{RequestsPerSecond: 1, Burst: 1}, nil)
	t.Cleanup(rl.Stop)
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := clientip.NewResolver(prefixes).Middleware(RateLimitRefreshMiddleware(rl, nil)(ok))
	send := func(forwarded string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
		req.RemoteAddr = "10.0.0.1:4000"
		req.Header.Set("X-Forwarded-For", forwarded)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := send("203.0.113.1"); got != http.StatusOK {
		t.Fatalf("first client = %d", got)
	}
	if got := send("203.0.113.1"); got != http.StatusTooManyRequests {
		t.Fatalf("first client again = %d, want 429", got)
	}
	if got := send("203.0.113.2"); got != http.StatusOK {
		t.Fatalf("second client = %d, want its own bucket", got)
	}
}
