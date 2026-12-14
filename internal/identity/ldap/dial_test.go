package ldap

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/connections"
)

func denyingDialer(t *testing.T, cidr string) *connections.Dialer {
	t.Helper()
	d, err := connections.NewDialer(connections.DialerOptions{DenyCIDRs: []string{cidr}})
	if err != nil {
		t.Fatal(err)
	}
	d.LookupNetIP = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.1.2.3")}, nil
	}
	return d
}

// TestDialLDAPDeniedNetwork: a directory URL in a denied range is never
// dialed, whether the host is an address or a name.
func TestDialLDAPDeniedNetwork(t *testing.T) {
	t.Parallel()
	var accepted atomic.Int32
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = c.Close()
		}
	}()

	for _, tt := range []struct {
		name   string
		url    string
		dialer Dialer
	}{
		{"loopback address", "ldaps://" + ln.Addr().String(), denyingDialer(t, "127.0.0.0/8")},
		{"name resolving to a denied address", "ldaps://directory.internal:636", denyingDialer(t, "10.0.0.0/8")},
		{"plain url with starttls", "ldap://" + ln.Addr().String(), denyingDialer(t, "127.0.0.0/8")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := Config{URL: tt.url, StartTLS: strings.HasPrefix(tt.url, "ldap://"), TimeoutSeconds: 2}
			_, err := dialLDAP(context.Background(), tt.dialer, cfg)
			if !errors.Is(err, connections.ErrDeniedNetwork) {
				t.Fatalf("dialLDAP err = %v, want connection_denied_network", err)
			}
		})
	}
	// Cleanups run after the parallel subtests have finished.
	t.Cleanup(func() {
		if n := accepted.Load(); n != 0 {
			t.Errorf("the denied server accepted %d connection(s)", n)
		}
	})
}

func TestDialLDAPWithoutDialer(t *testing.T) {
	t.Parallel()
	if _, err := dialLDAP(context.Background(), nil, Config{URL: "ldaps://127.0.0.1:636", TimeoutSeconds: 1}); !errors.Is(err, ErrNoDialer) {
		t.Fatalf("err = %v, want ErrNoDialer", err)
	}
	if _, err := Authenticate(context.Background(), nil, Config{URL: "ldaps://127.0.0.1:636", TimeoutSeconds: 1}, "alice", "pw"); !errors.Is(err, ErrNoDialer) {
		t.Fatalf("Authenticate err = %v, want ErrNoDialer", err)
	}
}

// TestDialLDAPAllowed: an allowed destination is dialed through the dialer,
// with the TLS handshake done over that connection for ldaps://.
func TestDialLDAPAllowed(t *testing.T) {
	t.Parallel()
	allowed := &connections.Dialer{Timeout: 2 * time.Second}

	t.Run("ldaps", func(t *testing.T) {
		t.Parallel()
		var handshakes atomic.Int32
		srv := httptest.NewUnstartedServer(http.NotFoundHandler())
		srv.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			handshakes.Add(1)
			return nil, nil
		}}
		srv.StartTLS()
		defer srv.Close()
		cfg := Config{
			URL:            "ldaps://" + srv.Listener.Addr().String(),
			CAPem:          string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})),
			TimeoutSeconds: 2,
		}
		conn, err := dialLDAP(context.Background(), allowed, cfg)
		if err != nil {
			t.Fatalf("dialLDAP: %v", err)
		}
		_ = conn.Close()
		if handshakes.Load() != 1 {
			t.Fatalf("handshakes = %d, want 1", handshakes.Load())
		}
	})

	t.Run("ldaps with an untrusted certificate", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewTLSServer(http.NotFoundHandler())
		defer srv.Close()
		cfg := Config{URL: "ldaps://" + srv.Listener.Addr().String(), TimeoutSeconds: 2}
		if _, err := dialLDAP(context.Background(), allowed, cfg); err == nil {
			t.Fatal("a certificate outside the trust pool must fail the dial")
		}
	})

	t.Run("ldap connects before starttls", func(t *testing.T) {
		t.Parallel()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		done := make(chan struct{})
		go func() {
			defer close(done)
			if c, err := ln.Accept(); err == nil {
				_ = c.Close()
			}
		}()
		conn, err := dialLDAP(context.Background(), allowed, Config{URL: "ldap://" + ln.Addr().String(), TimeoutSeconds: 2})
		if err != nil {
			t.Fatalf("dialLDAP: %v", err)
		}
		_ = conn.Close()
		<-done
	})
}

// TestProbeDeniedNetwork: the probe names a refused destination with a stable
// code instead of a TLS failure.
func TestProbeDeniedNetwork(t *testing.T) {
	t.Parallel()
	checks := Probe(context.Background(), denyingDialer(t, "127.0.0.0/8"), Config{URL: "ldaps://127.0.0.1:636", TimeoutSeconds: 1}, "")
	if len(checks) != 1 || checks[0].Status != ProbeFailed || checks[0].Message != "connection_denied_network" {
		t.Fatalf("checks = %+v, want one failed check with connection_denied_network", checks)
	}
}
