package auth_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/oidctest"
)

// idpDialer is a dialer that denies denyCIDR and resolves the made-up hosts
// to the given addresses, so a test can serve one provider from an allowed
// and a denied address while the stub listens on 127.0.0.1.
func idpDialer(t *testing.T, denyCIDR string, hosts map[string]string) *http.Client {
	t.Helper()
	d, err := connections.NewDialer(connections.DialerOptions{DenyCIDRs: []string{denyCIDR}})
	if err != nil {
		t.Fatal(err)
	}
	d.LookupNetIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		ip, ok := hosts[host]
		if !ok {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}
	return d.HTTPClient(5 * time.Second)
}

func stubPort(t *testing.T, idp *oidctest.StubIDP) string {
	t.Helper()
	u, err := url.Parse(idp.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

func newPKCEStub(t *testing.T) (idp *oidctest.StubIDP, verifier, nonce string) {
	t.Helper()
	verifier, challenge, err := auth.GeneratePKCE()
	if err != nil {
		t.Fatal(err)
	}
	if nonce, err = auth.GenerateNonce(); err != nil {
		t.Fatal(err)
	}
	if idp, err = oidctest.New(challenge, "client"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(idp.Close)
	idp.Nonce = nonce
	return idp, verifier, nonce
}

// TestOIDC_RequiresHTTPClient: without a client nothing is fetched.
func TestOIDC_RequiresHTTPClient(t *testing.T) {
	t.Parallel()
	idp, _, _ := newPKCEStub(t)
	_, err := auth.NewOIDCProvider(context.Background(), auth.OIDCConfig{IssuerURL: idp.URL, ClientID: "client"})
	if err == nil || err.Error() != auth.ErrNoHTTPClient.Error() {
		t.Fatalf("err = %v, want ErrNoHTTPClient", err)
	}
	if idp.DiscoveryCount() != 0 {
		t.Fatal("the issuer was reached without a client")
	}
}

// TestOIDC_DeniedIssuer: an issuer in a denied range is never dialed.
func TestOIDC_DeniedIssuer(t *testing.T) {
	t.Parallel()
	idp, _, _ := newPKCEStub(t)
	client := idpDialer(t, "127.0.0.0/8", nil)
	_, err := auth.NewOIDCProvider(context.Background(), auth.OIDCConfig{
		HTTPClient: client, IssuerURL: idp.URL, ClientID: "client",
	})
	if !errorsIs(err, connections.ErrDeniedNetwork) {
		t.Fatalf("err = %v, want connection_denied_network", err)
	}
	if idp.DiscoveryCount() != 0 {
		t.Fatal("the denied issuer was reached")
	}
}

// TestOIDC_DeniedKeysAndTokenEndpoint: the discovery document is the
// provider's to write, so the addresses it names are checked as well: the
// signing keys when an ID token is verified, the token endpoint when a code is
// exchanged.
func TestOIDC_DeniedKeysAndTokenEndpoint(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		set  func(idp *oidctest.StubIDP, deniedURL string)
	}{
		{"jwks url", func(idp *oidctest.StubIDP, u string) { idp.JWKSURL = u + "/jwks" }},
		{"token endpoint", func(idp *oidctest.StubIDP, u string) { idp.TokenURL = u + "/token" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			idp, verifier, nonce := newPKCEStub(t)
			// The issuer, the stub's own 127.0.0.1, is allowed; denied.test
			// resolves to 127.0.0.2, which is denied.
			client := idpDialer(t, "127.0.0.2/32", map[string]string{"denied.test": "127.0.0.2"})
			tt.set(idp, "http://denied.test:"+stubPort(t, idp))
			provider, err := auth.NewOIDCProvider(context.Background(), auth.OIDCConfig{
				HTTPClient: client, IssuerURL: idp.URL, ClientID: "client",
				RedirectURL: "http://localhost/callback",
			})
			if err != nil {
				t.Fatalf("an allowed issuer must be discovered: %v", err)
			}
			_, err = provider.Exchange(context.Background(), "code", verifier, nonce)
			if !errorsIs(err, connections.ErrDeniedNetwork) {
				t.Fatalf("Exchange err = %v, want connection_denied_network", err)
			}
		})
	}
}

// TestOIDC_AllowedIssuerThroughDialer: the same flow works when the addresses
// are allowed, and the keys are fetched later with the provider's client.
func TestOIDC_AllowedIssuerThroughDialer(t *testing.T) {
	t.Parallel()
	idp, verifier, nonce := newPKCEStub(t)
	client := idpDialer(t, "10.0.0.0/8", nil)
	// The provider is created with a context that ends right after discovery,
	// as a request context does; it is cached and used long after.
	discoveryCtx, endDiscovery := context.WithCancel(context.Background())
	provider, err := auth.NewOIDCProvider(discoveryCtx, auth.OIDCConfig{
		HTTPClient: client, IssuerURL: idp.URL, ClientID: "client",
		RedirectURL: "http://localhost/callback",
	})
	endDiscovery()
	if err != nil {
		t.Fatal(err)
	}
	// The signing keys are fetched now, with the provider's client, though
	// the context the provider was created with is over.
	if _, err := provider.Exchange(context.Background(), "code", verifier, nonce); err != nil {
		t.Fatalf("Exchange: %v", err)
	}

	// A cancelled context of the call itself still fails the call.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := provider.Exchange(ctx, "code", verifier, nonce); err == nil {
		t.Fatal("a cancelled context must fail the exchange")
	}
}

// errorsIs reports whether err is the dialer's refusal. go-oidc formats the
// error of a failed key fetch into a string rather than wrapping it, so the
// chain is not always there; the code is.
func errorsIs(err, target error) bool {
	return err != nil && (errors.Is(err, target) || strings.Contains(err.Error(), target.Error()))
}
