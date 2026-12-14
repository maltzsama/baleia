package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/connections"
	identityldap "github.com/maltzsama/baleia/internal/identity/ldap"
)

// Identity provider probe (#286). A probe never writes anything: it validates
// connectivity and credentials and returns a bounded check list. Raw errors,
// hosts and secrets are never exposed.
const (
	idpCheckOK      = IdentityProviderTestCheckStatus("ok")
	idpCheckFailed  = IdentityProviderTestCheckStatus("failed")
	idpCheckSkipped = IdentityProviderTestCheckStatus("skipped")

	idpProbeTimeout = 10 * time.Second
	// idpClientTimeout bounds each call to an OIDC provider outside the probe.
	idpClientTimeout = 15 * time.Second
)

// probeIdentityProvider probes through the group's prober.
func (h *AuthHandlers) probeIdentityProvider(ctx context.Context, cfg providerConfig, testUsername string) IdentityProviderTestResult {
	return h.prober.Probe(ctx, cfg, testUsername)
}

func defaultIdentityProviderProbe(ctx context.Context, dialer *connections.Dialer, cfg providerConfig, testUsername string) IdentityProviderTestResult {
	switch {
	case cfg.oidc != nil:
		return probeOIDC(ctx, dialer, *cfg.oidc)
	case cfg.ldap != nil:
		return probeLDAP(ctx, ldapDialer(dialer), *cfg.ldap, testUsername)
	default:
		return idpTestResult(idpCheck{name: "config", status: idpCheckFailed, message: "empty_configuration"})
	}
}

func probeLDAP(ctx context.Context, dialer identityldap.Dialer, cfg identityldap.Config, testUsername string) IdentityProviderTestResult {
	checks := make([]idpCheck, 0, 3)
	for _, c := range identityldap.Probe(ctx, dialer, cfg, testUsername) {
		checks = append(checks, idpCheck{name: c.Name, status: IdentityProviderTestCheckStatus(c.Status), message: c.Message})
	}
	return idpTestResult(checks...)
}

type idpCheck struct {
	name    string
	status  IdentityProviderTestCheckStatus
	message string
}

func idpTestResult(checks ...idpCheck) IdentityProviderTestResult {
	out := IdentityProviderTestResult{Ok: true, Checks: make([]IdentityProviderTestCheck, 0, len(checks))}
	for _, c := range checks {
		item := IdentityProviderTestCheck{Name: c.name, Status: c.status}
		if c.message != "" {
			msg := c.message
			item.Message = &msg
		}
		if c.status == idpCheckFailed {
			out.Ok = false
		}
		out.Checks = append(out.Checks, item)
	}
	return out
}

// probeOIDC validates discovery, JWKS availability and, when advertised, a
// client-credentials grant. A provider that does not support client
// credentials skips that step instead of failing.
func probeOIDC(ctx context.Context, dialer *connections.Dialer, cfg auth.OIDCProviderConfig) IdentityProviderTestResult {
	if dialer == nil {
		return idpTestResult(idpCheck{name: "discovery", status: idpCheckFailed, message: "discovery_failed"})
	}
	// Every call of the probe goes through the dialer, so the operator's
	// deny and allow lists apply to the issuer, the keys and the token
	// endpoint alike.
	client := dialer.HTTPClient(idpProbeTimeout)
	ctx = oidc.ClientContext(ctx, client)

	provider, err := auth.NewOIDCProvider(ctx, auth.OIDCConfig{
		HTTPClient:   client,
		IssuerURL:    cfg.IssuerURL,
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
	})
	if err != nil {
		return idpTestResult(idpCheck{name: "discovery", status: idpCheckFailed, message: probeMessage(err, "discovery_failed")})
	}
	var discovery struct {
		JWKSURI       string   `json:"jwks_uri"`
		TokenEndpoint string   `json:"token_endpoint"`
		GrantTypes    []string `json:"grant_types_supported"`
	}
	// A document that does not decode is a failed discovery, not one with
	// every endpoint missing (#373).
	if err := provider.Discovery(&discovery); err != nil {
		return idpTestResult(idpCheck{name: "discovery", status: idpCheckFailed, message: "discovery_failed"})
	}
	checks := []idpCheck{{name: "discovery", status: idpCheckOK}}

	checks = append(checks, probeJWKSCheck(ctx, client, discovery.JWKSURI))

	switch {
	case discovery.TokenEndpoint == "" || !slices.Contains(discovery.GrantTypes, "client_credentials"):
		checks = append(checks, idpCheck{name: "client_credentials", status: idpCheckSkipped, message: "grant_not_supported"})
	default:
		if err := probeClientCredentials(ctx, client, discovery.TokenEndpoint, cfg); err != nil {
			checks = append(checks, idpCheck{name: "client_credentials", status: idpCheckFailed, message: probeMessage(err, "client_credentials_failed")})
		} else {
			checks = append(checks, idpCheck{name: "client_credentials", status: idpCheckOK})
		}
	}
	return idpTestResult(checks...)
}

// probeJWKSCheck is the "jwks" check: the key set must be reachable and hold
// at least one key.
func probeJWKSCheck(ctx context.Context, client *http.Client, jwksURI string) idpCheck {
	if jwksURI == "" {
		return idpCheck{name: "jwks", status: idpCheckFailed, message: "jwks_uri_missing"}
	}
	if err := probeJWKS(ctx, client, jwksURI); err != nil {
		return idpCheck{name: "jwks", status: idpCheckFailed, message: probeMessage(err, "jwks_unreachable")}
	}
	return idpCheck{name: "jwks", status: idpCheckOK}
}

// probeMessage is the stable code of a failed step: a destination the
// operator denies is named as such, anything else keeps the step's own code.
func probeMessage(err error, fallback string) string {
	if errors.Is(err, connections.ErrDeniedNetwork) {
		return connections.ErrDeniedNetwork.Error()
	}
	return fallback
}

func probeJWKS(ctx context.Context, client *http.Client, jwksURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errUnexpectedStatus
	}
	var body struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return err
	}
	if len(body.Keys) == 0 {
		return errEmptyJWKS
	}
	return nil
}

func probeClientCredentials(ctx context.Context, client *http.Client, tokenEndpoint string, cfg auth.OIDCProviderConfig) error {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {cfg.ClientID},
		"client_secret": {cfg.ClientSecret},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errUnexpectedStatus
	}
	return nil
}

type probeError string

func (e probeError) Error() string { return string(e) }

const (
	errUnexpectedStatus probeError = "unexpected_status"
	errEmptyJWKS        probeError = "empty_jwks"
)
