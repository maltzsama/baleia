package catalogidentity

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
)

type fakeStore struct {
	users map[string]db.User
	conns map[string]db.CatalogConnection // engine catalog name -> connection
	reads int
}

func (f *fakeStore) GetUserByID(_ context.Context, id db.UUID) (db.User, error) {
	u, ok := f.users[id.String()]
	if !ok {
		return db.User{}, db.ErrNoRows
	}
	return u, nil
}

func (f *fakeStore) GetManagedConnectionOfEngineCatalog(_ context.Context, a db.GetManagedConnectionOfEngineCatalogParams) (db.CatalogConnection, error) {
	f.reads++
	c, ok := f.conns[a.EngineCatalogName]
	if !ok {
		return db.CatalogConnection{}, db.ErrNoRows
	}
	return c, nil
}

type fakeUserTokens map[string]string

func (f fakeUserTokens) Access(_ context.Context, id db.UUID) (string, error) {
	return f[id.String()], nil
}

// signInProvider is the provider every fake token came from.
var signInProvider = newID()

func (f fakeUserTokens) AccessFromProvider(ctx context.Context, id db.UUID) (string, db.UUID, error) {
	tok, err := f.Access(ctx, id)
	return tok, signInProvider, err
}

type fakeClients struct {
	id  string
	err error
}

func (f fakeClients) ClientID(_ context.Context, provider db.UUID) (string, error) {
	if provider != signInProvider {
		return "", errors.New("not the provider of the token")
	}
	return f.id, f.err
}

func jwt(claims string) string {
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".signature"
}

func newID() db.UUID { return db.UUID{Bytes: uuid.New(), Valid: true} }

// unityConn is a Unity connection with a static token, sealed like the API
// stores it; userIdentity sets the per-user flag.
func unityConn(t *testing.T, kr *crypto.Keyring, userIdentity bool) db.CatalogConnection {
	t.Helper()
	id := newID()
	cfg := map[string]string{"url": "http://unity:8080"}
	if userIdentity {
		cfg[connections.UserIdentityKey] = "true"
	}
	raw, _ := json.Marshal(cfg)
	enc, err := kr.Seal([]byte(`{"token":"service-token"}`), catalogs.CredentialsAAD(id))
	if err != nil {
		t.Fatal(err)
	}
	return db.CatalogConnection{ID: id, Type: "unity", Url: "http://unity:8080", Config: raw, CredentialsEnc: &enc, UpdatedAt: db.Timestamptz{Time: time.Unix(1, 0), Valid: true}}
}

func TestResolver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	kr, err := crypto.NewKeyring("test-secret-0123456789abcdef-0123456789", "")
	if err != nil {
		t.Fatal(err)
	}
	d, err := connections.NewDialer(connections.DialerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := providers.New(d)
	if err != nil {
		t.Fatal(err)
	}

	oidcUser, expiredUser, localUser, ldapUser := newID(), newID(), newID(), newID()
	st := &fakeStore{
		users: map[string]db.User{
			oidcUser.String():    {ID: oidcUser, AuthProvider: "oidc"},
			expiredUser.String(): {ID: expiredUser, AuthProvider: "oidc"},
			localUser.String():   {ID: localUser, AuthProvider: "local"},
			ldapUser.String():    {ID: ldapUser, AuthProvider: "ldap"},
		},
		conns: map[string]db.CatalogConnection{
			"per_user":   unityConn(t, kr, true),
			"shared_svc": unityConn(t, kr, false),
		},
	}
	r := New(st, kr, reg, fakeUserTokens{oidcUser.String(): "alice-idp-token"}, nil, nil)
	engine := uuid.NewString()
	spec := func(user db.UUID, catalog string) queryengine.SessionSpec {
		s := queryengine.SessionSpec{Catalog: catalog}
		if user.Valid {
			s.Identity.Principal = user.String()
		}
		return s
	}

	tests := []struct {
		name string
		spec queryengine.SessionSpec
		want string
	}{
		{"identity-provider user carries their own token", spec(oidcUser, "per_user"), "alice-idp-token"},
		{"their token goes on any catalog", spec(oidcUser, ""), "alice-idp-token"},
		{"expired identity-provider user never falls back to the connection", spec(expiredUser, "per_user"), ""},
		{"local user acts as the per-user connection", spec(localUser, "per_user"), "service-token"},
		{"work without a user acts as the per-user connection", spec(db.UUID{}, "per_user"), "service-token"},
		{"connection without per-user identity needs no token", spec(localUser, "shared_svc"), ""},
		{"catalog Baleia does not manage needs no token", spec(localUser, "system"), ""},
		{"no catalog, no user", spec(db.UUID{}, ""), ""},
	}
	for _, tt := range tests {
		got, err := r.CatalogToken(ctx, engine, tt.spec)
		if err != nil || got != tt.want {
			t.Errorf("%s: CatalogToken = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}

	// A static token is read again on every use (an operator may rotate the
	// secret it references); only "not per-user" is remembered.
	before := st.reads
	for range 3 {
		if _, err := r.CatalogToken(ctx, engine, spec(localUser, "per_user")); err != nil {
			t.Fatal(err)
		}
	}
	if st.reads-before != 3 {
		t.Errorf("binding lookups = %d, want one per session", st.reads-before)
	}
	r.mu.Lock()
	n := len(r.cache)
	r.mu.Unlock()
	if n != 1 {
		t.Errorf("cached %d connections, want only the one that is not per-user", n)
	}
}

func TestUserToken(t *testing.T) {
	t.Parallel()
	good, client := jwt(`{"azp":"baleia","jti":"1"}`), fakeClients{id: "baleia"}
	noAZP := jwt(`{"jti":"1"}`)
	tests := []struct {
		name, account, token string // account "" is no principal
		clients              fakeClients
		want                 queryengine.ErrorCode
	}{
		{"accepted", "oidc", good, client, ""},
		{"local user", "local", good, client, queryengine.CodeUserSignInRequired},
		{"ldap user", "ldap", good, client, queryengine.CodeUserSignInRequired},
		{"no principal", "", "", client, queryengine.CodeUserSignInRequired},
		{"expired or none stored", "oidc", "", client, queryengine.CodeUserTokenExpired},
		{"another client", "oidc", jwt(`{"azp":"service","jti":"1"}`), client, queryengine.CodeUserTokenClientMismatch},
		{"no azp", "oidc", noAZP, client, queryengine.CodeUserTokenClientMismatch},
		{"azp in another case", "oidc", jwt(`{"AZP":"baleia","jti":"1"}`), client, queryengine.CodeUserTokenClientMismatch},
		{"provider without a client id", "oidc", noAZP, fakeClients{}, queryengine.CodeUserTokenClientMismatch},
		{"provider unreadable", "oidc", good, fakeClients{id: "baleia", err: errors.New("sealed")}, queryengine.CodeInternal},
		{"opaque", "oidc", "opaque-token", client, queryengine.CodeUserTokenUnsupported},
		{"malformed JWT", "oidc", "head.%%%.signature", client, queryengine.CodeUserTokenUnsupported},
		{"no jti", "oidc", jwt(`{"azp":"baleia"}`), client, queryengine.CodeUserTokenUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			id := newID()
			st := &fakeStore{users: map[string]db.User{id.String(): {ID: id, AuthProvider: tt.account}}}
			var logs bytes.Buffer
			r := New(st, nil, nil, fakeUserTokens{id.String(): tt.token}, tt.clients, slog.New(slog.NewTextHandler(&logs, nil)))
			var spec queryengine.SessionSpec
			if tt.account != "" {
				spec.Identity.Principal = id.String()
			}

			got, err := r.UserToken(t.Context(), spec)
			wantToken := ""
			if tt.want == "" {
				wantToken = tt.token
			}
			if got != wantToken || queryengine.CodeOf(err) != tt.want || st.reads != 0 {
				t.Errorf("UserToken = %q, %v after %d connection lookups; want code %q", got, err, st.reads, tt.want)
			}
			if tt.token != "" && strings.Contains(fmt.Sprint(err, logs.String()), tt.token) {
				t.Errorf("the token is in the error or the log: %v %s", err, logs.String())
			}
			// Trino's path takes the token as it is.
			if tt.account == "oidc" {
				if got, err := r.CatalogToken(t.Context(), "", spec); got != tt.token || err != nil {
					t.Errorf("CatalogToken = %q, %v; want the stored token", got, err)
				}
			}
		})
	}
}
