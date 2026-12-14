package api

import (
	"context"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/oidctest"
)

func probeDialer(t *testing.T, denyCIDRs ...string) *connections.Dialer {
	t.Helper()
	d, err := connections.NewDialer(connections.DialerOptions{DenyCIDRs: denyCIDRs})
	if err != nil {
		t.Fatal(err)
	}
	d.Timeout = 5 * time.Second
	return d
}

func checkMessage(res IdentityProviderTestResult, name string) (IdentityProviderTestCheckStatus, string) {
	for _, c := range res.Checks {
		if c.Name == name {
			msg := ""
			if c.Message != nil {
				msg = *c.Message
			}
			return c.Status, msg
		}
	}
	return "", "missing"
}

// TestProbeOIDCThroughDialer: the test-before-save probe reaches the issuer
// through the dialer, so a denied range is refused and an allowed one works.
func TestProbeOIDCThroughDialer(t *testing.T) {
	t.Parallel()
	// Each case has its own provider, so a request counts for that case only.
	stub := func(t *testing.T) (*oidctest.StubIDP, providerConfig) {
		t.Helper()
		idp, err := oidctest.New("", "client")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(idp.Close)
		return idp, providerConfig{oidc: &auth.OIDCProviderConfig{IssuerURL: idp.URL, ClientID: "client", ClientSecret: "secret"}}
	}

	t.Run("denied issuer", func(t *testing.T) {
		t.Parallel()
		idp, cfg := stub(t)
		res := defaultIdentityProviderProbe(context.Background(), probeDialer(t, "127.0.0.0/8"), cfg, "")
		if res.Ok {
			t.Fatal("a denied issuer must fail the probe")
		}
		if status, msg := checkMessage(res, "discovery"); status != idpCheckFailed || msg != connections.ErrDeniedNetwork.Error() {
			t.Fatalf("discovery = %q %q, want failed connection_denied_network", status, msg)
		}
		if idp.DiscoveryCount() != 0 {
			t.Fatal("the denied issuer was reached")
		}
	})

	t.Run("allowed issuer", func(t *testing.T) {
		t.Parallel()
		_, cfg := stub(t)
		res := defaultIdentityProviderProbe(context.Background(), probeDialer(t, "10.0.0.0/8"), cfg, "")
		if !res.Ok {
			t.Fatalf("the probe failed: %+v", res.Checks)
		}
		if status, _ := checkMessage(res, "jwks"); status != idpCheckOK {
			t.Fatalf("jwks = %q, want ok", status)
		}
	})

	t.Run("no dialer", func(t *testing.T) {
		t.Parallel()
		idp, cfg := stub(t)
		res := defaultIdentityProviderProbe(context.Background(), nil, cfg, "")
		if res.Ok {
			t.Fatalf("a probe without a dialer must fail: %+v", res)
		}
		if idp.DiscoveryCount() != 0 {
			t.Fatal("the provider was reached without a dialer")
		}
	})
}
