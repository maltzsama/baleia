package oidclogin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/db"
)

type fakeStore struct {
	providers       map[[16]byte]db.AuthProvider
	serviceAccounts map[string]db.User // external id -> service account
	attempts        map[string]db.OidcLoginAttempt
}

func (f *fakeStore) GetAuthProviderByID(_ context.Context, id db.UUID) (db.AuthProvider, error) {
	if ap, ok := f.providers[id.Bytes]; ok {
		return ap, nil
	}
	return db.AuthProvider{}, db.ErrNoRows
}

func (f *fakeStore) ListAuthProviders(context.Context) ([]db.AuthProvider, error) {
	out := make([]db.AuthProvider, 0, len(f.providers))
	for _, ap := range f.providers {
		if ap.Enabled {
			out = append(out, ap)
		}
	}
	return out, nil
}

func (f *fakeStore) GetServiceAccountByClient(_ context.Context, a db.GetServiceAccountByClientParams) (db.User, error) {
	if sa, ok := f.serviceAccounts[a.ExternalID]; ok && sa.AuthProviderID == a.AuthProviderID {
		return sa, nil
	}
	return db.User{}, db.ErrNoRows
}

func (f *fakeStore) CreateOIDCLoginAttempt(_ context.Context, arg db.CreateOIDCLoginAttemptParams) error {
	f.attempts[arg.State] = db.OidcLoginAttempt{State: arg.State, ProviderID: arg.ProviderID, Nonce: arg.Nonce, CodeVerifier: arg.CodeVerifier, Redirect: arg.Redirect}
	return nil
}

func (f *fakeStore) ConsumeOIDCLoginAttempt(_ context.Context, state string) (db.OidcLoginAttempt, error) {
	a, ok := f.attempts[state]
	if !ok {
		return db.OidcLoginAttempt{}, db.ErrNoRows
	}
	delete(f.attempts, state)
	return a, nil
}

type fakeAccounts struct{ bySubject map[string]db.User }

func (f *fakeAccounts) GetUserByExternalID(_ context.Context, arg db.GetUserByExternalIDParams) (db.User, error) {
	if u, ok := f.bySubject[*arg.ExternalID]; ok {
		return u, nil
	}
	return db.User{}, db.ErrNoRows
}

func (f *fakeAccounts) CreateUser(context.Context, db.CreateUserParams) (db.User, error) {
	return db.User{}, errors.New("not used")
}
func (f *fakeAccounts) UpdateUserRole(context.Context, db.UpdateUserRoleParams) error { return nil }
func (f *fakeAccounts) ApplyGroupWorkspaceRoles(context.Context, db.ApplyGroupWorkspaceRolesParams) error {
	return nil
}

func (f *fakeAccounts) ReplaceUserIDPGroups(context.Context, db.UUID, []string) error { return nil }

func (f *fakeAccounts) UpsertTeamMember(context.Context, db.UpsertTeamMemberParams) error {
	return nil
}

// fakeProvider accepts the code "good" and checks the PKCE verifier and nonce
// came back from the attempt.
type fakeProvider struct {
	subject   string
	challenge string
	nonce     string
}

func (p *fakeProvider) AuthURL(state, challenge, nonce string) (string, error) {
	p.challenge, p.nonce = challenge, nonce
	return "https://idp.example/authorize?state=" + url.QueryEscape(state), nil
}

func (p *fakeProvider) Exchange(_ context.Context, code, verifier, nonce string) (*auth.OIDCUserInfo, error) {
	if code != "good" || verifier == "" || nonce != p.nonce {
		return nil, errors.New("rejected")
	}
	return &auth.OIDCUserInfo{Subject: p.subject, Tokens: auth.IDPTokens{AccessToken: "at-" + p.subject, RefreshToken: "rt"}}, nil
}

// ClientAccessToken accepts tokens whose signature part is "signed-by-idp".
func (p *fakeProvider) ClientAccessToken(_ context.Context, raw string) (string, time.Time, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[2] != "signed-by-idp" {
		return "", time.Time{}, auth.ErrNotClientToken
	}
	return "reporting-bot", time.Now().Add(time.Hour), nil
}

func (p *fakeProvider) Refresh(_ context.Context, refreshToken string) (auth.IDPTokens, error) {
	if refreshToken != "rt" {
		return auth.IDPTokens{}, errors.New("rejected")
	}
	return auth.IDPTokens{AccessToken: "at-refreshed", RefreshToken: "rt"}, nil
}

type fixture struct {
	s         *Service
	store     *fakeStore
	provider  *fakeProvider
	id        db.UUID
	discovers int
}

func newFixture(t *testing.T, status string) *fixture {
	t.Helper()
	kr, err := crypto.NewKeyring("test-secret-0123456789abcdef-0123456789", "")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{id: db.UUID{Bytes: uuid.New(), Valid: true}, provider: &fakeProvider{subject: "sub-1"}}
	enc, err := auth.SealOIDCConfig(kr, f.id.String(), auth.OIDCProviderConfig{IssuerURL: "https://idp.example", ClientID: "c", ClientSecret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	f.store = &fakeStore{
		providers: map[[16]byte]db.AuthProvider{f.id.Bytes: {ID: f.id, Type: "oidc", ConfigEnc: enc, Enabled: true}},
		attempts:  map[string]db.OidcLoginAttempt{},
	}
	accounts := &fakeAccounts{bySubject: map[string]db.User{"sub-1": {ID: db.UUID{Bytes: uuid.New(), Valid: true}, Status: status}}}
	discover := func(context.Context, auth.OIDCConfig) (Provider, error) {
		f.discovers++
		return f.provider, nil
	}
	f.s = New(f.store, accounts, kr, discover, Config{PublicURL: "https://baleia.example", CacheTTL: time.Hour})
	return f
}

func TestBeginFinish(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, "active")
	next := "/sql"
	authURL, state, err := f.s.Begin(ctx, f.id, &next)
	if err != nil || state == "" || authURL == "" {
		t.Fatalf("Begin = %q, %q, %v", authURL, state, err)
	}
	if f.provider.challenge == "" || f.provider.nonce == "" {
		t.Error("the authorization URL carries a PKCE challenge and a nonce")
	}

	user, redirect, err := f.s.Finish(ctx, f.id, state, state, "good")
	if err != nil || !user.ID.Valid || redirect == nil || *redirect != next {
		t.Fatalf("Finish = %+v, %v, %v", user, redirect, err)
	}
	if _, _, err := f.s.Finish(ctx, f.id, state, state, "good"); !errors.Is(err, ErrInvalidState) {
		t.Errorf("replayed state = %v, want ErrInvalidState", err)
	}
	if f.discovers != 1 {
		t.Errorf("discovered %d times, want the cached provider reused", f.discovers)
	}
}

func TestFinish_Rejections(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, "active")
	begin := func() string {
		t.Helper()
		_, state, err := f.s.Begin(ctx, f.id, nil)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}

	if _, _, err := f.s.Finish(ctx, f.id, begin(), "other-cookie", "good"); !errors.Is(err, ErrStateMismatch) {
		t.Errorf("cookie mismatch = %v, want ErrStateMismatch", err)
	}
	if _, _, err := f.s.Finish(ctx, f.id, "", "", "good"); !errors.Is(err, ErrStateMismatch) {
		t.Errorf("empty state = %v, want ErrStateMismatch", err)
	}
	if _, _, err := f.s.Finish(ctx, f.id, "never-issued", "never-issued", "good"); !errors.Is(err, ErrInvalidState) {
		t.Errorf("unknown state = %v, want ErrInvalidState", err)
	}
	state := begin()
	if _, _, err := f.s.Finish(ctx, f.id, state, state, "bad"); !errors.Is(err, ErrExchange) {
		t.Errorf("bad code = %v, want ErrExchange", err)
	}
	if _, _, err := f.s.Finish(ctx, db.UUID{Bytes: uuid.New(), Valid: true}, "s", "s", "good"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("unknown provider = %v, want ErrUnavailable", err)
	}

	// A state issued for one provider cannot finish another's login.
	// The other provider is usable, so the rejection is the state check.
	other := db.UUID{Bytes: uuid.New(), Valid: true}
	kr, err := crypto.NewKeyring("test-secret-0123456789abcdef-0123456789", "")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := auth.SealOIDCConfig(kr, other.String(), auth.OIDCProviderConfig{IssuerURL: "https://idp.example", ClientID: "c", ClientSecret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	f.store.providers[other.Bytes] = db.AuthProvider{ID: other, Type: "oidc", ConfigEnc: enc, Enabled: true}
	state = begin()
	if _, _, err := f.s.Finish(ctx, other, state, state, "good"); !errors.Is(err, ErrStateMismatch) {
		t.Errorf("a state of another provider = %v, want ErrStateMismatch", err)
	}
}

func TestFinish_Suspended(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, "suspended")
	_, state, err := f.s.Begin(ctx, f.id, nil)
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := f.s.Finish(ctx, f.id, state, state, "good")
	if !errors.Is(err, ErrSuspended) || !user.ID.Valid {
		t.Fatalf("Finish = %+v, %v; want ErrSuspended with the account", user, err)
	}
}

// TestProvider_FailsClosed: a configuration that is not sealed is refused,
// never parsed as plaintext (#278).
func TestProvider_FailsClosed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "active")
	ap := f.store.providers[f.id.Bytes]
	ap.ConfigEnc = `{"issuer_url":"http://issuer.example","client_id":"c","client_secret":"s"}`
	ap.UpdatedAt = db.Timestamptz{Time: time.Now(), Valid: true}
	f.store.providers[f.id.Bytes] = ap
	if _, _, err := f.s.Provider(context.Background(), f.id); err == nil {
		t.Fatal("a plaintext config was accepted")
	}
}

// TestClientID: the client id is never kept past a change of the configuration.
func TestClientID(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "active")
	for _, want := range []string{"c", "changed"} {
		enc, err := auth.SealOIDCConfig(f.s.keyring, f.id.String(), auth.OIDCProviderConfig{IssuerURL: "https://idp.example", ClientID: want, ClientSecret: "s"})
		if err != nil {
			t.Fatal(err)
		}
		f.store.providers[f.id.Bytes] = db.AuthProvider{ID: f.id, Type: "oidc", ConfigEnc: enc, Enabled: true, UpdatedAt: db.Timestamptz{Time: time.Now(), Valid: true}}
		if got, err := f.s.ClientID(t.Context(), f.id); got != want || err != nil {
			t.Errorf("ClientID = %q, %v; want %q", got, err, want)
		}
	}
}

// TestProvider_OnlyEnabledOIDC: a disabled provider, or one of another type,
// cannot start or finish a login.
func TestProvider_OnlyEnabledOIDC(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		typ     string
		enabled bool
	}{
		{"disabled", "oidc", false},
		{"ldap", "ldap", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "active")
			ap := f.store.providers[f.id.Bytes]
			ap.Type, ap.Enabled = c.typ, c.enabled
			f.store.providers[f.id.Bytes] = ap
			if _, _, err := f.s.Begin(ctx, f.id, nil); !errors.Is(err, ErrUnavailable) {
				t.Errorf("Begin = %v, want ErrUnavailable", err)
			}
			if _, _, err := f.s.Finish(ctx, f.id, "s", "s", "good"); !errors.Is(err, ErrUnavailable) {
				t.Errorf("Finish = %v, want ErrUnavailable", err)
			}
			if f.discovers != 0 {
				t.Error("an unusable provider must not be discovered")
			}
		})
	}
}

type savedTokens struct {
	user, provider db.UUID
	tok            auth.IDPTokens
}

func (s *savedTokens) Save(_ context.Context, userID, providerID db.UUID, tok auth.IDPTokens) error {
	s.user, s.provider, s.tok = userID, providerID, tok
	return nil
}

func (s *savedTokens) Forget(context.Context, db.UUID) error { return nil }

// TestFinish_KeepsTokens (#648): a sign-in keeps its identity-provider tokens
// for the user, and Refresh goes to the provider that issued them.
func TestFinish_KeepsTokens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, "active")
	saved := &savedTokens{}
	f.s.SetTokens(saved)
	_, state, err := f.s.Begin(ctx, f.id, nil)
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := f.s.Finish(ctx, f.id, state, state, "good")
	if err != nil {
		t.Fatal(err)
	}
	if saved.user != user.ID || saved.provider != f.id || saved.tok.AccessToken != "at-sub-1" || saved.tok.RefreshToken != "rt" {
		t.Fatalf("saved %v for %v/%v", saved.tok, saved.user, saved.provider)
	}
	tok, err := f.s.Refresh(ctx, f.id, "rt")
	if err != nil || tok.AccessToken != "at-refreshed" {
		t.Fatalf("Refresh = %v, %v", tok, err)
	}
	if _, err := f.s.Refresh(ctx, db.UUID{Bytes: uuid.New(), Valid: true}, "rt"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("unknown provider = %v", err)
	}
}

func jwtFor(iss, sig string) string {
	payload, _ := json.Marshal(map[string]string{"iss": iss, "azp": "reporting-bot"})
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(payload) + "." + sig
}

// TestServiceAccountForToken (#653): a client-credentials token of an enabled
// provider authenticates the service account linked to that client, and its
// token is kept for per-user catalogs; anything else is refused.
func TestServiceAccountForToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, "active")
	sa := db.User{ID: db.UUID{Bytes: uuid.New(), Valid: true}, Kind: "service_account", AuthProviderID: f.id}
	f.store.serviceAccounts = map[string]db.User{"client:reporting-bot": sa}
	saved := &savedTokens{}
	f.s.SetTokens(saved)

	tok := jwtFor("https://idp.example/", "signed-by-idp")
	got, err := f.s.ServiceAccountForToken(ctx, tok)
	if err != nil || got.ID != sa.ID {
		t.Fatalf("ServiceAccountForToken = %+v, %v", got, err)
	}
	if saved.user != sa.ID || saved.tok.AccessToken != tok {
		t.Errorf("the token was not kept for per-user catalogs: %v", saved.tok)
	}
	for name, raw := range map[string]string{
		"forged signature": jwtFor("https://idp.example", "forged"),
		"another issuer":   jwtFor("https://evil.example", "signed-by-idp"),
		"not a JWT":        "opaque-token",
	} {
		if _, err := f.s.ServiceAccountForToken(ctx, raw); !errors.Is(err, ErrNoServiceAccount) {
			t.Errorf("%s: %v", name, err)
		}
	}
	delete(f.store.serviceAccounts, "client:reporting-bot")
	if _, err := f.s.ServiceAccountForToken(ctx, tok); !errors.Is(err, ErrNoServiceAccount) {
		t.Errorf("unlinked client: %v", err)
	}
}

// TestDiscoverIssuerRequiresClient: the default discovery never falls back to
// an unchecked HTTP client.
func TestDiscoverIssuerRequiresClient(t *testing.T) {
	t.Parallel()
	_, err := DiscoverIssuer(nil)(context.Background(), auth.OIDCConfig{IssuerURL: "http://127.0.0.1:1"})
	if !errors.Is(err, auth.ErrNoHTTPClient) {
		t.Fatalf("err = %v, want ErrNoHTTPClient", err)
	}
}
