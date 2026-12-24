package sqe_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/catalogidentity"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/identity/idptoken"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/sqe"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// stub records the authorization of every call, by statement. A statement
// answers with two endpoints, so it reads with two DoGet calls.
type stub struct {
	flightsql.BaseServer
	mu    sync.Mutex
	calls map[string][]string
}

func (s *stub) record(ctx context.Context, call string) string {
	md, _ := metadata.FromIncomingContext(ctx)
	auth := strings.Join(md.Get("authorization"), ",")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[call] = append(s.calls[call], auth)
	return auth
}

func (s *stub) seen(call string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls[call])
}

func (s *stub) total() (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.calls {
		n += len(c)
	}
	return n
}

func (s *stub) GetFlightInfoCatalogs(ctx context.Context, _ *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	s.record(ctx, "catalogs")
	return nil, status.Error(codes.Unauthenticated, "no token")
}

func (s *stub) GetFlightInfoStatement(ctx context.Context, q flightsql.StatementQuery, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	auth := s.record(ctx, q.GetQuery())
	switch q.GetQuery() {
	case "REFUSE":
		return nil, status.Error(codes.Unauthenticated, "refused "+auth)
	case "BLOCK":
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ticket, err := flightsql.CreateStatementQueryTicket([]byte(q.GetQuery()))
	ep := &flight.FlightEndpoint{Ticket: &flight.Ticket{Ticket: ticket}}
	return &flight.FlightInfo{FlightDescriptor: desc, Endpoint: []*flight.FlightEndpoint{ep, ep}}, err
}

func (s *stub) DoGetStatement(ctx context.Context, t flightsql.StatementQueryTicket) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	query := string(t.GetStatementHandle())
	auth := s.record(ctx, query)
	ch := make(chan flight.StreamChunk, 1)
	if query == "BREAK" {
		// Only the signature of the token, after the stream began.
		ch <- flight.StreamChunk{Err: status.Error(codes.PermissionDenied, "bad signature "+auth[strings.LastIndex(auth, ".")+1:])}
	}
	close(ch)
	return arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64}}, nil), ch, nil
}

// serve starts the stub over TLS and returns the connection config that
// trusts it.
func serve(t *testing.T) (*stub, connections.Config) {
	t.Helper()
	ts := httptest.NewTLSServer(nil)
	t.Cleanup(ts.Close)
	s := &stub{calls: map[string][]string{}}
	server := flight.NewServerWithMiddleware(nil, grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: ts.TLS.Certificates, MinVersion: tls.VersionTLS12})))
	server.RegisterFlightService(flightsql.NewFlightServer(s))
	if err := server.Init("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	t.Cleanup(server.Shutdown)
	host, port, err := net.SplitHostPort(server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	return s, connections.Config{Values: map[string]string{"host": host, "port": port, "ca_cert": string(ca)}}
}

// fakeStore is the database of the manager and of the real token resolver.
type fakeStore struct {
	row   db.GetEngineWithConnectionRow
	users map[db.UUID]db.User

	mu              sync.Mutex
	tokens          map[db.UUID]string
	idp             *idptoken.Tokens // replaces tokens when set
	connectionReads int
}

func (f *fakeStore) GetEngineWithConnection(context.Context, db.UUID) (db.GetEngineWithConnectionRow, error) {
	return f.row, nil
}

func (f *fakeStore) GetDefaultTrinoEngine(context.Context) (db.GetDefaultTrinoEngineRow, error) {
	return db.GetDefaultTrinoEngineRow{}, db.ErrNoRows
}

func (f *fakeStore) GetUserByID(_ context.Context, id db.UUID) (db.User, error) {
	return f.users[id], nil
}

// GetManagedConnectionOfEngineCatalog is how the resolver reaches a connection
// account's token.
func (f *fakeStore) GetManagedConnectionOfEngineCatalog(context.Context, db.GetManagedConnectionOfEngineCatalogParams) (db.CatalogConnection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connectionReads++
	return db.CatalogConnection{}, db.ErrNoRows
}

func (f *fakeStore) Access(ctx context.Context, id db.UUID) (string, error) {
	if f.idp != nil {
		return f.idp.Access(ctx, id)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokens[id], nil
}

var signInProvider = db.UUID{Bytes: uuid.New(), Valid: true}

func (f *fakeStore) AccessFromProvider(ctx context.Context, id db.UUID) (string, db.UUID, error) {
	if f.idp != nil {
		return f.idp.AccessFromProvider(ctx, id)
	}
	tok, err := f.Access(ctx, id)
	return tok, signInProvider, err
}

func (f *fakeStore) ClientID(_ context.Context, provider db.UUID) (string, error) {
	if provider != signInProvider {
		return "", errors.New("not the provider of the token")
	}
	return "baleia", nil
}

// clientToken is an unsigned JWT of a client, told apart by jti; userToken is
// one of the sign-in client's.
func clientToken(azp, jti string) string {
	claims := `{"azp":"` + azp + `","jti":"` + jti + `"}`
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".signature-0123456789"
}

func userToken(jti string) string { return clientToken("baleia", jti) }

func (f *fakeStore) user(provider, token string) queryengine.SessionSpec {
	id := db.UUID{Bytes: uuid.New(), Valid: true}
	f.users[id] = db.User{ID: id, AuthProvider: provider}
	f.setToken(id.String(), token)
	return queryengine.SessionSpec{Catalog: "lake", Identity: queryengine.Identity{Principal: id.String()}}
}

func (f *fakeStore) setToken(user, token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens[db.UUID{Bytes: uuid.MustParse(user), Valid: true}] = token
}

func spec() queryengine.KindSpec {
	return sqe.Spec(dialect.NewRegistry().MustGet(dialect.FlightSQL), nil)
}

func dialer(t *testing.T) *connections.Dialer {
	t.Helper()
	d, err := connections.NewDialer(connections.DialerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// managedEngine is an SQE engine behind the Manager and the real Resolver.
func managedEngine(t *testing.T) (queryengine.Engine, *stub, *fakeStore) {
	t.Helper()
	server, cfg := serve(t)
	values, err := json.Marshal(cfg.Values)
	if err != nil {
		t.Fatal(err)
	}
	id := db.UUID{Bytes: uuid.New(), Valid: true}
	st := &fakeStore{users: map[db.UUID]db.User{}, tokens: map[db.UUID]string{}}
	st.row = db.GetEngineWithConnectionRow{
		Engine:            db.Engine{ID: id, Kind: sqe.Kind, Class: "federated", IdentityMode: queryengine.IdentityPerUser, Enabled: true},
		CatalogConnection: db.CatalogConnection{Type: sqe.Kind, Config: values, CredentialsReadOnly: true},
	}
	kinds, err := queryengine.NewRegistry(spec())
	if err != nil {
		t.Fatal(err)
	}
	m := queryengine.NewManager(st, nil, nil, dialer(t), kinds)
	m.SetCatalogCredentials(catalogidentity.New(st, nil, nil, st, st, nil))
	t.Cleanup(m.Close)
	e, err := m.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return e, server, st
}

// sink drops results; begin runs between a statement's two DoGet calls.
type sink struct{ begin func() }

func (s sink) Begin(*arrow.Schema) error {
	if s.begin != nil {
		s.begin()
	}
	return nil
}
func (sink) Write(rec arrow.RecordBatch) error { rec.Release(); return nil }
func (sink) End(queryengine.Stats) error       { return nil }

func open(t *testing.T, e queryengine.Engine, spec queryengine.SessionSpec) queryengine.Session {
	t.Helper()
	s, err := e.OpenSession(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func run(s queryengine.Session, sql string, out sink) error {
	return s.Execute(context.Background(), sql, queryengine.Callbacks{}, out)
}

// wantCalls asserts the statement made its GetFlightInfo and both DoGet calls,
// each with token.
func wantCalls(t *testing.T, server *stub, sql, token string) {
	t.Helper()
	bearer := "Bearer " + token
	if got := server.seen(sql); !slices.Equal(got, []string{bearer, bearer, bearer}) {
		t.Errorf("%s sent %q, want %q three times", sql, got, bearer)
	}
}

func TestEachUserSendsTheirOwnToken(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	alice := open(t, e, st.user("oidc", userToken("alice")))
	bob := open(t, e, st.user("oidc", userToken("bob")))

	// Bob's whole statement runs between Alice's two DoGet calls.
	if err := run(alice, "alice", sink{begin: func() {
		if err := run(bob, "bob", sink{}); err != nil {
			t.Error(err)
		}
	}}); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, server, "alice", userToken("alice"))
	wantCalls(t, server, "bob", userToken("bob"))

	var wg sync.WaitGroup
	for name, s := range map[string]queryengine.Session{"alice": alice, "bob": bob} {
		wg.Go(func() {
			for i := range 10 {
				sql := fmt.Sprintf("%s %d", name, i)
				if err := run(s, sql, sink{}); err != nil {
					t.Error(err)
					return
				}
				wantCalls(t, server, sql, userToken(name))
			}
		})
	}
	wg.Wait()
}

func TestTokenIsTakenForEachStatement(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	alice := st.user("oidc", userToken("first"))
	s := open(t, e, alice)
	for _, token := range []string{"first", "renewed"} {
		st.setToken(alice.Identity.Principal, userToken(token))
		if err := run(s, token, sink{}); err != nil {
			t.Fatal(err)
		}
		wantCalls(t, server, token, userToken(token))
	}
	calls := server.total()
	for token, want := range map[string]queryengine.ErrorCode{
		clientToken("another", "x"): queryengine.CodeUserTokenClientMismatch,
		"":                          queryengine.CodeUserTokenExpired,
	} {
		st.setToken(alice.Identity.Principal, token)
		if err := run(s, "after", sink{}); queryengine.CodeOf(err) != want {
			t.Fatalf("Execute = %v, want %s", err, want)
		}
	}
	if server.total() != calls {
		t.Error("a statement with a refused token reached the server")
	}
}

func TestRefusedWithoutTheUsersOwnToken(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	for want, spec := range map[queryengine.ErrorCode][]queryengine.SessionSpec{
		queryengine.CodeUserSignInRequired: {st.user("local", "unused"), st.user("ldap", "unused"), {Catalog: "lake"}},
		queryengine.CodeUserTokenExpired:   {st.user("oidc", "")},
	} {
		for _, spec := range spec {
			if _, err := e.OpenSession(context.Background(), spec); queryengine.CodeOf(err) != want {
				t.Errorf("OpenSession = %v, want %s", err, want)
			}
		}
	}
	// The connection asserts read-only credentials, which a user's token is not.
	readOnly := st.user("oidc", userToken("alice"))
	readOnly.ReadOnly = true
	if _, err := e.OpenSession(context.Background(), readOnly); queryengine.CodeOf(err) != queryengine.CodeReadOnly {
		t.Errorf("read-only: OpenSession = %v, want read_only_unsupported", err)
	}
	if server.total() != 0 || st.connectionReads != 0 {
		t.Errorf("%d server calls and %d connection token lookups, want none", server.total(), st.connectionReads)
	}
}

// tokenRow stores one user's identity-provider token.
type tokenRow struct {
	idptoken.Store
	row *db.UserIdpToken
}

func (r *tokenRow) SaveUserIDPTokenOnSignIn(_ context.Context, a db.SaveUserIDPTokenOnSignInParams) (int64, error) {
	r.row = &db.UserIdpToken{UserID: a.UserID, AuthProviderID: a.AuthProviderID, AccessTokenEnc: a.AccessTokenEnc, RefreshTokenEnc: a.RefreshTokenEnc, ExpiresAt: a.ExpiresAt}
	return 1, nil
}

func (r *tokenRow) GetUserIDPToken(context.Context, db.UUID) (db.UserIdpToken, error) {
	if r.row == nil {
		return db.UserIdpToken{}, db.ErrNoRows
	}
	return *r.row, nil
}

func (r *tokenRow) GetUserIDPTokenForUpdate(ctx context.Context, id db.UUID) (db.UserIdpToken, error) {
	return r.GetUserIDPToken(ctx, id)
}

func (r *tokenRow) DeleteUserIDPToken(context.Context, db.UUID) error {
	r.row = nil
	return nil
}

// endedSession is a provider that no longer renews the user's session.
type endedSession struct{ calls int }

func (e *endedSession) Refresh(context.Context, db.UUID, string) (auth.IDPTokens, error) {
	e.calls++
	return auth.IDPTokens{}, errors.New("invalid_grant")
}

// TestExpiredTokenStopsAnOpenSession goes through the real token store: the
// stored token passes its expiry while the session is open, and the provider
// refuses to renew it.
func TestExpiredTokenStopsAnOpenSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, server, st := managedEngine(t)
	alice := st.user("oidc", "")
	id := db.UUID{Bytes: uuid.MustParse(alice.Identity.Principal), Valid: true}
	keyring, err := crypto.NewKeyring("test-secret-0123456789abcdef-0123456789", "")
	if err != nil {
		t.Fatal(err)
	}
	stored, provider := &tokenRow{}, &endedSession{}
	st.idp = idptoken.New(stored, func(_ context.Context, fn func(idptoken.Store) error) error { return fn(stored) }, keyring, provider, nil)
	if err := st.idp.Save(ctx, id, signInProvider, auth.IDPTokens{AccessToken: userToken("alice"), RefreshToken: "refresh", Expiry: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s := open(t, e, alice)
	if err := run(s, "before", sink{}); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, server, "before", userToken("alice"))

	stored.row.ExpiresAt.Time = time.Now().Add(-time.Second)
	if err := run(s, "after", sink{}); queryengine.CodeOf(err) != queryengine.CodeUserTokenExpired {
		t.Errorf("Execute with an expired token = %v, want user_token_expired", err)
	}
	if provider.calls != 1 || len(server.seen("after")) != 0 {
		t.Errorf("%d renewals asked and %d server calls, want 1 and none", provider.calls, len(server.seen("after")))
	}
	if _, err := e.OpenSession(ctx, alice); queryengine.CodeOf(err) != queryengine.CodeUserTokenExpired {
		t.Errorf("OpenSession after expiry = %v, want user_token_expired", err)
	}
}

func TestServerErrorsDoNotCarryTheToken(t *testing.T) {
	t.Parallel()
	e, _, st := managedEngine(t)
	const signature = "signature-0123456789"
	token := userToken("alice")
	s := open(t, e, st.user("oidc", token))
	for _, sql := range []string{"REFUSE", "BREAK"} {
		err := run(s, sql, sink{})
		if queryengine.CodeOf(err) != queryengine.CodePermission || strings.Contains(err.Error(), signature) || !strings.Contains(err.Error(), "[redacted]") {
			t.Errorf("%s: err = %v, want a permission error without the token", sql, err)
		}
	}
}

// TestWarnsWithoutTLS: TLS may be off, but never silently.
func TestWarnsWithoutTLS(t *testing.T) {
	t.Parallel()
	for tlsValue, want := range map[string]bool{"": false, "true": false, "false": true} {
		var log bytes.Buffer
		factory := sqe.Spec(dialect.NewRegistry().MustGet(dialect.FlightSQL), slog.New(slog.NewTextHandler(&log, nil))).Factory
		cfg := connections.Config{Values: map[string]string{"host": "127.0.0.1", "port": "1", "tls": tlsValue}}
		e, err := factory(context.Background(), queryengine.EngineRow{ID: "engine-1", IdentityMode: queryengine.IdentityPerUser}, cfg, dialer(t))
		if err != nil {
			t.Fatal(err)
		}
		_ = e.Close()
		if got := strings.Contains(log.String(), "level=WARN") && strings.Contains(log.String(), "engine-1"); got != want {
			t.Errorf("tls=%q: warned %v, want %v: %s", tlsValue, got, want, log.String())
		}
	}
}

// TestEngineAlone: the engine holds its own rules without the Manager.
func TestEngineAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, cfg := serve(t)
	factory := spec().Factory
	if _, err := factory(ctx, queryengine.EngineRow{IdentityMode: "connection"}, cfg, dialer(t)); queryengine.CodeOf(err) != queryengine.CodeUnavailable {
		t.Errorf("factory with connection identity = %v, want engine_unavailable", err)
	}
	e, err := factory(ctx, queryengine.EngineRow{IdentityMode: queryengine.IdentityPerUser}, cfg, dialer(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })

	if _, err := e.OpenSession(ctx, queryengine.SessionSpec{}); queryengine.CodeOf(err) != queryengine.CodeUserSignInRequired {
		t.Errorf("OpenSession without a token = %v, want user_sign_in_required", err)
	}
	empty := open(t, e, queryengine.SessionSpec{CatalogToken: "at-open", CatalogTokenSource: func(context.Context) (string, error) { return "", nil }})
	if err := run(empty, "empty", sink{}); queryengine.CodeOf(err) != queryengine.CodeUserSignInRequired {
		t.Errorf("Execute with an empty token = %v, want user_sign_in_required", err)
	}
	if _, err := e.Introspector().ListCatalogs(ctx); !errors.Is(err, connections.ErrUnsupported) {
		t.Errorf("ListCatalogs = %v, want unsupported", err)
	}
	if server.total() != 0 {
		t.Errorf("%d server calls, want none", server.total())
	}

	// A refusal proves the server is there.
	if err := e.Ping(ctx); err != nil {
		t.Errorf("Ping = %v", err)
	}
	if got := server.seen("catalogs"); !slices.Equal(got, []string{""}) {
		t.Errorf("Ping sent %q, want no credentials", got)
	}
	slow := open(t, e, queryengine.SessionSpec{CatalogToken: "t", Timeout: 200 * time.Millisecond})
	if err := run(slow, "BLOCK", sink{}); queryengine.CodeOf(err) != queryengine.CodeTimeout {
		t.Errorf("Execute past the timeout = %v, want timeout", err)
	}
}
