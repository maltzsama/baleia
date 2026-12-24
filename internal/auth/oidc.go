package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Browser binding and lifetime of one OIDC login attempt (#250).
const (
	OIDCCookieName = "baleia_oidc"
	OIDCCookiePath = "/api/v1/auth/oidc"
	OIDCAttemptTTL = 10 * time.Minute
)

// GeneratePKCE returns a 43-character RFC 7636 verifier and its S256
// challenge. The verifier stays server-side; only the challenge reaches the
// provider.
func GeneratePKCE() (verifier, challenge string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	return verifier, PKCEChallenge(verifier), nil
}

// GenerateNonce returns a 32-byte nonce for the OIDC request (#277).
func GenerateNonce() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// PKCEChallenge is the S256 challenge for a verifier.
func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// OIDCProvider is an experimental directory login provider (#55). Phase 4
// hardens it slice by slice; the admin UI lands later.
// OIDCClaimsConfig names the claims the provider publishes (#279). Empty
// fields use the standard names.
type OIDCClaimsConfig struct {
	Subject string `json:"subject"`
	Email   string `json:"email"`
	Name    string `json:"name"`
	Groups  string `json:"groups"`
}

func (c OIDCClaimsConfig) withDefaults() OIDCClaimsConfig {
	if c.Subject == "" {
		c.Subject = "sub"
	}
	if c.Email == "" {
		c.Email = "email"
	}
	if c.Name == "" {
		c.Name = "name"
	}
	if c.Groups == "" {
		c.Groups = "groups"
	}
	return c
}

type OIDCProvider struct {
	provider *oidc.Provider
	config   oauth2.Config
	verifier *oidc.IDTokenVerifier
	claims   OIDCClaimsConfig
	// client makes every call to the provider: the discovery document, the
	// signing keys, the token endpoint and userinfo.
	client *http.Client
}

// ErrNoHTTPClient means a provider was built without an HTTP client. Nothing
// is fetched: a provider's issuer is an admin-supplied address, so it is
// reached only through the connections dialer, never through a default client.
var ErrNoHTTPClient = errors.New("oidc: no HTTP client configured")

type OIDCConfig struct {
	// HTTPClient reaches the provider; it comes from connections.Dialer, so
	// the operator's deny and allow lists apply. Required.
	HTTPClient   *http.Client
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Claims       OIDCClaimsConfig
}

type OIDCUserInfo struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Groups        []string
	// Tokens are the sign-in's tokens, which catalog managers set to
	// per-user identity accept (#648).
	Tokens IDPTokens
}

// IDPTokens are an identity provider's access and refresh tokens. Printing
// them (%v, %+v, %#v, %s) reports only which are set, never their values.
type IDPTokens struct {
	AccessToken  string
	RefreshToken string
	// Expiry of the access token; zero when the provider did not say.
	Expiry time.Time
}

func (t IDPTokens) String() string {
	return fmt.Sprintf("IDPTokens{access:%t refresh:%t expiry:%s}", t.AccessToken != "", t.RefreshToken != "", t.Expiry.Format(time.RFC3339))
}

// GoString keeps %#v from printing the tokens.
func (t IDPTokens) GoString() string { return t.String() }

func idpTokenSet(tok *oauth2.Token) IDPTokens {
	return IDPTokens{AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken, Expiry: tok.Expiry}
}

// withClient puts the provider's HTTP client in ctx, where go-oidc (discovery,
// signing keys, userinfo) and oauth2 (token exchange and refresh) look for it.
func withClient(ctx context.Context, client *http.Client) context.Context {
	return context.WithValue(oidc.ClientContext(ctx, client), oauth2.HTTPClient, client)
}

// NewOIDCProvider discovers the provider. The signing keys are fetched later,
// when a token is verified, with the client the provider was created with:
// go-oidc keeps the values of the context it was given for those fetches.
func NewOIDCProvider(ctx context.Context, cfg OIDCConfig) (*OIDCProvider, error) {
	if cfg.HTTPClient == nil {
		return nil, ErrNoHTTPClient
	}
	provider, err := oidc.NewProvider(withClient(ctx, cfg.HTTPClient), cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("oidc provider: %w", err)
	}

	oauthConfig := oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RedirectURL:  cfg.RedirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       signInScopes(provider),
	}

	verifier := provider.Verifier(&oidc.Config{ClientID: cfg.ClientID})

	return &OIDCProvider{
		provider: provider,
		config:   oauthConfig,
		verifier: verifier,
		claims:   cfg.Claims.withDefaults(),
		client:   cfg.HTTPClient,
	}, nil
}

// Discovery unmarshals the provider's discovery document into v. It is used
// by the admin probe to read jwks_uri, token_endpoint and the supported grants
// without exposing the raw document.
func (p *OIDCProvider) Discovery(v any) error {
	return p.provider.Claims(v)
}

// AuthURL builds the authorization URL with a mandatory S256 PKCE challenge
// and nonce.
func (p *OIDCProvider) AuthURL(state, challenge, nonce string) (string, error) {
	if state == "" || challenge == "" || nonce == "" {
		return "", errors.New("oidc: state, PKCE challenge and nonce are required")
	}
	return p.config.AuthCodeURL(state, oauth2.AccessTypeOnline,
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
		oidc.Nonce(nonce)), nil
}

// Exchange redeems the code with the server-side PKCE verifier and checks the
// ID token nonce against the one stored with the attempt.
func (p *OIDCProvider) Exchange(ctx context.Context, code, verifier, nonce string) (*OIDCUserInfo, error) {
	if verifier == "" || nonce == "" {
		return nil, errors.New("oidc: PKCE verifier and nonce are required")
	}
	ctx = withClient(ctx, p.client)
	token, err := p.config.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("token exchange: %w", err)
	}

	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok {
		return nil, fmt.Errorf("missing id_token")
	}

	idToken, err := p.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("token verify: %w", err)
	}
	if idToken.Nonce != nonce {
		return nil, errors.New("oidc: nonce mismatch")
	}

	var raw map[string]any
	if err := idToken.Claims(&raw); err != nil {
		return nil, fmt.Errorf("claims: %w", err)
	}

	subject := idToken.Subject
	if p.claims.Subject != "sub" {
		subject = claimString(raw, p.claims.Subject)
	}
	if subject == "" {
		return nil, errors.New("oidc: subject claim is empty")
	}
	email := claimString(raw, p.claims.Email)
	name := claimString(raw, p.claims.Name)
	groups := claimStrings(raw, p.claims.Groups)
	emailVerified := claimBool(raw, "email_verified")

	// Some providers only publish the display claims through userinfo.
	if email == "" || name == "" || len(groups) == 0 {
		if ui, err := p.provider.UserInfo(ctx, oauth2.StaticTokenSource(token)); err == nil && ui.Subject == idToken.Subject {
			var ur map[string]any
			if err := ui.Claims(&ur); err == nil {
				if email == "" {
					email = claimString(ur, p.claims.Email)
				}
				if name == "" {
					name = claimString(ur, p.claims.Name)
				}
				if len(groups) == 0 {
					groups = claimStrings(ur, p.claims.Groups)
				}
				if !emailVerified {
					emailVerified = claimBool(ur, "email_verified")
				}
			}
		}
	}

	return &OIDCUserInfo{
		Subject:       subject,
		Email:         email,
		EmailVerified: emailVerified,
		Name:          name,
		Groups:        groups,
		Tokens:        idpTokenSet(token),
	}, nil
}

func claimString(raw map[string]any, name string) string {
	v, _ := raw[name].(string)
	return v
}

func claimBool(raw map[string]any, name string) bool {
	v, _ := raw[name].(bool)
	return v
}

func claimStrings(raw map[string]any, name string) []string {
	switch v := raw[name].(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return v
	case string:
		return strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' })
	}
	return nil
}

// Refresh redeems a refresh token for new tokens (#648). A provider that does
// not rotate refresh tokens returns none, so the given one is kept.
func (p *OIDCProvider) Refresh(ctx context.Context, refreshToken string) (IDPTokens, error) {
	if refreshToken == "" {
		return IDPTokens{}, errors.New("oidc: no refresh token")
	}
	tok, err := p.config.TokenSource(withClient(ctx, p.client), &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil {
		return IDPTokens{}, fmt.Errorf("token refresh: %w", err)
	}
	out := idpTokenSet(tok)
	if out.RefreshToken == "" {
		out.RefreshToken = refreshToken
	}
	return out, nil
}

// signInScopes are the scopes a sign-in asks for. offline_access is added when
// the provider advertises it: some providers issue a refresh token only for
// it, and Baleia renews the user's token for per-user catalogs (#648).
func signInScopes(provider *oidc.Provider) []string {
	scopes := []string{oidc.ScopeOpenID, "profile", "email"}
	var d struct {
		ScopesSupported []string `json:"scopes_supported"`
	}
	if err := provider.Claims(&d); err == nil && slices.Contains(d.ScopesSupported, oidc.ScopeOfflineAccess) {
		scopes = append(scopes, oidc.ScopeOfflineAccess)
	}
	return scopes
}

// ErrNotClientToken means a bearer token is not a client-credentials access
// token this provider signed for a client.
var ErrNotClientToken = errors.New("oidc: not a client access token of this provider")

// ClientAccessToken verifies a JWT access token the provider issued to a
// client with the client-credentials grant (#653) and returns the client's
// id and the token's expiry. The audience is not checked: the token was
// issued for a resource, not for Baleia's sign-in client; the client id is
// what identifies the service account.
func (p *OIDCProvider) ClientAccessToken(ctx context.Context, raw string) (string, time.Time, error) {
	tok, err := p.provider.Verifier(&oidc.Config{SkipClientIDCheck: true}).Verify(withClient(ctx, p.client), raw)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: %w", ErrNotClientToken, err)
	}
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return "", time.Time{}, fmt.Errorf("%w: %w", ErrNotClientToken, err)
	}
	// azp (Keycloak, Auth0), client_id (RFC 9068), cid (Okta), appid (Entra).
	for _, k := range []string{"client_id", "azp", "cid", "appid"} {
		if v := claimString(claims, k); v != "" {
			return v, tok.Expiry, nil
		}
	}
	return "", time.Time{}, ErrNotClientToken
}

// TokenIssuer reads a JWT's iss claim without verifying it, to pick the
// provider that must verify it; "" for anything that is not a JWT.
func TokenIssuer(raw string) string {
	payload, ok := jwtPayload(raw)
	if !ok {
		return ""
	}
	var c struct {
		Iss string `json:"iss"`
	}
	if json.Unmarshal(payload, &c) != nil {
		return ""
	}
	return c.Iss
}

// AccessTokenClaims reads a JWT's azp and jti, "" when absent or not a string;
// ok is false for anything that is not a JWT. The signature is not verified:
// the token came from the provider, and the engine and the catalog manager
// verify it.
func AccessTokenClaims(raw string) (azp, jti string, ok bool) {
	payload, ok := jwtPayload(raw)
	// A map matches claim names exactly, as verifiers do; a struct ignores case.
	var c map[string]any
	if !ok || json.Unmarshal(payload, &c) != nil || c == nil {
		return "", "", false
	}
	return claimString(c, "azp"), claimString(c, "jti"), true
}

// jwtPayload decodes the payload of a compact JWT.
func jwtPayload(raw string) ([]byte, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	return payload, err == nil
}
