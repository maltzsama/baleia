package sqe_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/catalogidentity"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/identity/idptoken"
	"github.com/maltzsama/baleia/internal/queryengine"
	flightengine "github.com/maltzsama/baleia/internal/queryengine/flightsql"
	"github.com/maltzsama/baleia/internal/queryengine/sqe"
	"github.com/maltzsama/baleia/internal/sqescope"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// stub records the authorization and the scope of every call, by statement. A
// statement answers with two endpoints, so it reads with two DoGet calls.
type stub struct {
	flightsql.BaseServer
	mu     sync.Mutex
	calls  map[string][]string
	scopes map[string][]string
	// answer may refuse a statement.
	answer func(query, authorization, scope string) error
	// read, when set, may fail the reading of a planned statement.
	read func(query, scope string) error
	// cancel, when set, answers a CancelQuery; cancelled has what each one
	// named.
	cancel    func(context.Context) error
	cancelled []string
	// failure is how the statement "FAIL" fails.
	failure failure
	// codes, when set, are SQE's codes of the statements answer refuses.
	codes map[codes.Code]string
}

// word strips the SET that run puts before a statement of one word.
func word(query string) string { return strings.TrimPrefix(query, "SET ") }

func (s *stub) record(ctx context.Context, call string) string {
	call = word(call)
	md, _ := metadata.FromIncomingContext(ctx)
	auth := strings.Join(md.Get("authorization"), ",")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[call] = append(s.calls[call], auth)
	s.scopes[call] = append(s.scopes[call], strings.Join(md.Get("x-sqe-catalog-scope"), ","))
	return auth
}

func (s *stub) seen(call string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls[call])
}

func (s *stub) sent(call string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.scopes[call])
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
	sent := s.sent(word(q.GetQuery()))
	if err := s.answer(q.GetQuery(), auth, sent[len(sent)-1]); err != nil {
		if code, ok := s.codes[status.Code(err)]; ok {
			_ = grpc.SetTrailer(ctx, metadata.Pairs("x-sqe-error-code", code))
		}
		return nil, err
	}
	if word(q.GetQuery()) == "FAIL" && s.failure.stage == atPlan {
		return nil, s.failure.send(ctx)
	}
	switch word(q.GetQuery()) {
	case "REFUSE":
		return nil, status.Error(codes.Unauthenticated, "refused "+auth+" scope "+s.sent("REFUSE")[0])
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
	if s.read != nil {
		sent := s.sent(word(query))
		if err := s.read(query, sent[len(sent)-1]); err != nil {
			return nil, nil, err
		}
	}
	if word(query) == "FAIL" && s.failure.stage == atRead {
		return nil, nil, s.failure.send(ctx)
	}
	ch := make(chan flight.StreamChunk, 2)
	if word(query) == "FAIL" && s.failure.stage == midStream {
		ch <- flight.StreamChunk{Data: oneRow()}
		ch <- flight.StreamChunk{Err: s.failure.send(ctx)}
	}
	switch word(query) {
	case "ROWS", "HOLD":
		ch <- flight.StreamChunk{Data: oneRow()}
	}
	if word(query) == "HOLD" {
		// The result never ends by itself.
		go func() {
			<-ctx.Done()
			close(ch)
		}()
		return rowSchema, ch, nil
	}
	if word(query) == "BREAK" {
		// Only signatures, of the token and of every scope so far, after the
		// stream began.
		msg := "bad signature " + signature(auth)
		for _, scope := range s.sent(word(query)) {
			msg += " " + signature(scope)
		}
		ch <- flight.StreamChunk{Err: status.Error(codes.PermissionDenied, msg)}
	}
	close(ch)
	return rowSchema, ch, nil
}

var rowSchema = arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64}}, nil)

func oneRow() arrow.RecordBatch {
	b := array.NewRecordBuilder(memory.DefaultAllocator, rowSchema)
	defer b.Release()
	b.Field(0).(*array.Int64Builder).Append(1)
	return b.NewRecordBatch()
}

func signature(jws string) string { return jws[strings.LastIndex(jws, ".")+1:] }

// serve starts the stub over TLS and returns the connection config that
// trusts it.
func serve(t *testing.T) (*stub, connections.Config) {
	t.Helper()
	ts := httptest.NewTLSServer(nil)
	t.Cleanup(ts.Close)
	// A server that applies the scope, so every session passes the gate.
	s := &stub{calls: map[string][]string{}, scopes: map[string][]string{}, answer: (&scopeServer{mode: "binding"}).answer}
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

// jwtOf is a JWT of claims whose signature nobody checks here.
func jwtOf(claims string) string {
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"RS256"}`)) + "." + encode([]byte(claims)) + ".signature-0123456789"
}

// clientToken is a JWT of a client, told apart by jti, of the user
// "user-<jti>"; userToken is one of the sign-in client's.
func clientToken(azp, jti string) string {
	return jwtOf(`{"iss":"https://idp.example.test","azp":"` + azp + `","jti":"` + jti + `","sub":"user-` + jti + `"}`)
}

func userToken(jti string) string { return clientToken("baleia", jti) }

func (f *fakeStore) user(provider, token string) queryengine.SessionSpec {
	id := db.UUID{Bytes: uuid.New(), Valid: true}
	f.users[id] = db.User{ID: id, AuthProvider: provider}
	f.setToken(id.String(), token)
	return queryengine.SessionSpec{Catalog: "lake", AllowedCatalogs: []string{"lake"}, Identity: queryengine.Identity{Principal: id.String()}}
}

func (f *fakeStore) setToken(user, token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens[db.UUID{Bytes: uuid.MustParse(user), Valid: true}] = token
}

// scopeKeys is the key pair of every test engine's signer.
var scopeKeys = sync.OnceValue(func() *sqescope.Keys {
	key, errKey := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, errDER := x509.MarshalECPrivateKey(key)
	keys, errLoad := sqescope.Load(string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), "")
	if err := errors.Join(errKey, errDER, errLoad); err != nil {
		panic(err)
	}
	return keys
})

func signer(t *testing.T) *sqescope.Signer {
	t.Helper()
	s, err := sqescope.NewSigner(scopeKeys(), "https://baleia.example.test")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func spec(t *testing.T) queryengine.KindSpec {
	t.Helper()
	return sqe.Spec(dialect.NewRegistry().MustGet(dialect.SQE), signer(t), nil)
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
	kinds, err := queryengine.NewRegistry(spec(t))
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

// run executes sql; one word, which names a test call, is sent as SET word.
func run(s queryengine.Session, sql string, out sink) error {
	return runWith(context.Background(), s, sql, out)
}

func runWith(ctx context.Context, s queryengine.Session, sql string, out queryengine.RecordSink) error {
	if !strings.Contains(sql, " ") {
		sql = "SET " + sql
	}
	return s.Execute(ctx, sql, queryengine.Callbacks{}, out)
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

// wantScopes asserts each of the statement's three calls carried a scope of its
// own, signed with the published key, for the token called jti.
func wantScopes(t *testing.T, server *stub, sql, jti, mode string, catalogs ...string) {
	t.Helper()
	want := map[string]any{}
	for _, name := range catalogs {
		want[name] = mode
	}
	scopes := server.sent(sql)
	// A scope signed once for the statement would expire during a long read.
	if len(scopes) != 3 || len(slices.Compact(slices.Sorted(slices.Values(scopes)))) != 3 {
		t.Fatalf("%s sent scopes %q, want three different ones", sql, scopes)
	}
	for _, scope := range scopes {
		wantScope(t, scope, jti, want)
	}
}

// wantScope asserts that scope was signed with the published key, for the token
// called jti and the catalogs of want.
func wantScope(t *testing.T, scope, jti string, want map[string]any) {
	t.Helper()
	_, key := scopeKeys().SigningKey()
	claims := jwt.MapClaims{}
	token, err := jwt.ParseWithClaims(scope, claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
		jwt.WithValidMethods([]string{"ES256"}), jwt.WithExpirationRequired())
	if err != nil {
		t.Fatalf("scope does not verify: %v", err)
	}
	if token.Header["kid"] != scopeKeys().Public()[0].Kid || claims["sub"] != "user-"+jti || claims["jti"] != jti || !reflect.DeepEqual(claims["catalogs"], want) {
		t.Errorf("scope %v %v, want token %s and catalogs %v", token.Header, claims, jti, want)
	}
}

func TestEachUserSendsTheirOwnToken(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	aliceSpec, bobSpec := st.user("oidc", userToken("alice")), st.user("oidc", userToken("bob"))
	bobSpec.AllowedCatalogs = []string{"lake", "sales"}
	alice, bob := open(t, e, aliceSpec), open(t, e, bobSpec)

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
	wantScopes(t, server, "alice", "alice", "read_write", "lake")
	wantScopes(t, server, "bob", "bob", "read_write", "lake", "sales")

	var wg sync.WaitGroup
	for name, s := range map[string]queryengine.Session{"alice": alice, "bob": bob} {
		wg.Go(func() {
			for i := range 10 {
				sql := fmt.Sprintf("SELECT %d AS %s", i, name)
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
		wantScopes(t, server, token, token, "read_write", "lake")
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
	if server.total() != 0 || st.connectionReads != 0 {
		t.Errorf("%d server calls and %d connection token lookups, want none", server.total(), st.connectionReads)
	}
	readOnly := st.user("oidc", userToken("alice"))
	readOnly.ReadOnly = true
	if err := run(open(t, e, readOnly), "preview", sink{}); err != nil {
		t.Fatal(err)
	}
	wantScopes(t, server, "preview", "alice", "read_only", "lake")
}

func TestScopeIsReadForEachStatement(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	workspace, reads := []string{"lake", "sales"}, 0
	alice := st.user("oidc", userToken("alice"))
	alice.AllowedCatalogs = nil
	alice.AllowedCatalogsSource = func(context.Context) ([]string, error) {
		reads++
		return workspace, nil
	}
	s := open(t, e, alice)
	// The workspace loses a catalog between the statement's two DoGet calls.
	if err := run(s, "before", sink{begin: func() { workspace = []string{"lake"} }}); err != nil {
		t.Fatal(err)
	}
	if err := run(s, "after", sink{}); err != nil {
		t.Fatal(err)
	}
	wantScopes(t, server, "before", "alice", "read_write", "lake", "sales")
	wantScopes(t, server, "after", "alice", "read_write", "lake")
	if reads != 3 {
		t.Errorf("%d reads of the scope, want one to open and one for each statement", reads)
	}
}

func TestNothingIsSentWithoutAScope(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	down := errors.New("database is down")
	var fail func() error
	broken := st.user("oidc", userToken("alice"))
	broken.AllowedCatalogsSource = func(context.Context) ([]string, error) {
		if fail != nil {
			return nil, fail()
		}
		return []string{"lake"}, nil
	}
	s := open(t, e, broken)
	noSubject := st.user("oidc", userToken("bob"))
	bob := open(t, e, noSubject)
	calls := server.total()

	// Not catalog_scope_missing: the workspace has lost no catalog.
	fail = func() error { return down }
	_, errOpen := e.OpenSession(context.Background(), broken)
	for _, err := range []error{errOpen, run(s, "unscoped", sink{})} {
		if queryengine.CodeOf(err) != queryengine.CodeInternal || !errors.Is(err, down) {
			t.Errorf("a broken source = %v, want internal with its cause", err)
		}
	}
	st.setToken(noSubject.Identity.Principal, jwtOf(`{"iss":"https://idp.example.test","azp":"baleia","jti":"bob"}`))
	if err := run(bob, "unscoped", sink{}); queryengine.CodeOf(err) != queryengine.CodeUserTokenUnsupported {
		t.Errorf("Execute with a token without sub = %v, want user_token_unsupported", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	fail = func() error {
		cancel()
		return ctx.Err()
	}
	if err := s.Execute(ctx, "unscoped", queryengine.Callbacks{}, sink{}); queryengine.CodeOf(err) != queryengine.CodeCancelled {
		t.Errorf("Execute cancelled while reading the scope = %v, want cancelled", err)
	}
	if server.total() != calls {
		t.Errorf("%d server calls, want none", server.total()-calls)
	}
}

// TestLaterCallIsNotSentWithoutCredentials: a DoGet whose credentials cannot be
// made is not sent, and the server hears that its statement is abandoned.
func TestLaterCallIsNotSentWithoutCredentials(t *testing.T) {
	t.Parallel()
	server, cfg := serve(t)
	client, err := flightsql.NewClient(net.JoinHostPort(cfg.Value("host"), cfg.Value("port")), nil, nil,
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{InsecureSkipVerify: true}))) //nolint:gosec // the test server's own certificate
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	failure := errors.New("cannot sign")
	calls, abandoned := 0, 0
	err = flightengine.Statement{
		Client: client,
		// The third call is the second DoGet.
		Outgoing: func(ctx context.Context) (context.Context, error) {
			if calls++; calls == 3 {
				return nil, failure
			}
			return ctx, nil
		},
		MapError: func(error) error { return errors.New("mapped as the server's answer") },
		Abandon:  func(context.Context, *flight.FlightInfo, bool) { abandoned++ },
	}.Stream(context.Background(), "later", queryengine.Callbacks{}, sink{})
	if !errors.Is(err, failure) || abandoned != 1 || len(server.seen("later")) != 2 {
		t.Errorf("Stream = %v after %d calls, %d abandoned; want %v after 2 and 1", err, len(server.seen("later")), abandoned, failure)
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

func TestServerErrorsDoNotCarryTheTokenOrTheScope(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	token := userToken("alice")
	s := open(t, e, st.user("oidc", token))
	for _, sql := range []string{"REFUSE", "BREAK"} {
		err := run(s, sql, sink{})
		if queryengine.CodeOf(err) != queryengine.CodePermission || !strings.Contains(err.Error(), "[redacted]") {
			t.Errorf("%s: err = %v, want a redacted permission error", sql, err)
			continue
		}
		for _, secret := range append(server.sent(sql), token) {
			if strings.Contains(err.Error(), signature(secret)) {
				t.Errorf("%s: err = %v, carries a part of the token or a scope", sql, err)
			}
		}
	}
}

// TestWarnsWithoutTLS: TLS may be off, but never silently.
func TestWarnsWithoutTLS(t *testing.T) {
	t.Parallel()
	for tlsValue, want := range map[string]bool{"": false, "true": false, "false": true} {
		var log bytes.Buffer
		factory := sqe.Spec(dialect.NewRegistry().MustGet(dialect.SQE), signer(t), slog.New(slog.NewTextHandler(&log, nil))).Factory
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
	factory := spec(t).Factory
	if _, err := factory(ctx, queryengine.EngineRow{IdentityMode: "connection"}, cfg, dialer(t)); queryengine.CodeOf(err) != queryengine.CodeUnavailable {
		t.Errorf("factory with connection identity = %v, want engine_unavailable", err)
	}
	unsigned := sqe.Spec(dialect.NewRegistry().MustGet(dialect.SQE), nil, nil).Factory
	if _, err := unsigned(ctx, queryengine.EngineRow{IdentityMode: queryengine.IdentityPerUser}, cfg, dialer(t)); queryengine.CodeOf(err) != queryengine.CodeUnavailable || !strings.Contains(err.Error(), sqescope.Setting) {
		t.Errorf("factory without a signer = %v, want engine_unavailable naming the setting", err)
	}
	e, err := factory(ctx, queryengine.EngineRow{IdentityMode: queryengine.IdentityPerUser}, cfg, dialer(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	if c := e.Capabilities(); c.Dialect != dialect.SQE || !c.SupportsExplain || !c.SessionSchema {
		t.Errorf("capabilities: dialect %q, explain %v, session schema %v", c.Dialect, c.SupportsExplain, c.SessionSchema)
	}

	if _, err := e.OpenSession(ctx, queryengine.SessionSpec{}); queryengine.CodeOf(err) != queryengine.CodeUserSignInRequired {
		t.Errorf("OpenSession without a token = %v, want user_sign_in_required", err)
	}
	if _, err := e.OpenSession(ctx, queryengine.SessionSpec{CatalogToken: "t"}); queryengine.CodeOf(err) != queryengine.CodeScopeMissing {
		t.Errorf("OpenSession without a scope = %v, want catalog_scope_missing", err)
	}
	noToken := queryengine.SessionSpec{AllowedCatalogs: []string{}, CatalogToken: "at-open", CatalogTokenSource: func(context.Context) (string, error) { return "", nil }}
	if _, err := e.OpenSession(ctx, noToken); queryengine.CodeOf(err) != queryengine.CodeUserSignInRequired {
		t.Errorf("OpenSession with an empty token = %v, want user_sign_in_required", err)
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
	// An empty scope reaches nothing but is valid; a read-only session says so
	// for each catalog.
	// "preview" goes first: with no catalog there is nothing to check the server
	// with, so an empty scope needs a pass that already stands.
	for _, tt := range []struct {
		sql      string
		catalogs []string
	}{{"preview", []string{"lake"}}, {"nothing", []string{}}} {
		s := open(t, e, queryengine.SessionSpec{CatalogToken: userToken(tt.sql), AllowedCatalogs: tt.catalogs, ReadOnly: true})
		if err := run(s, tt.sql, sink{}); err != nil {
			t.Fatal(err)
		}
		wantScopes(t, server, tt.sql, tt.sql, "read_only", tt.catalogs...)
	}
	slow := open(t, e, queryengine.SessionSpec{AllowedCatalogs: []string{}, CatalogToken: userToken("slow"), Timeout: 200 * time.Millisecond})
	if err := run(slow, "BLOCK", sink{}); queryengine.CodeOf(err) != queryengine.CodeTimeout {
		t.Errorf("Execute past the timeout = %v, want timeout", err)
	}
}

// TestMissingCatalog: SQE answers Internal for a catalog it does not have.
func TestMissingCatalog(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	s := open(t, e, st.user("oidc", userToken("missing")))
	for message, want := range map[string]queryengine.ErrorCode{
		"unknown catalog 'x' in 3-part identifier; configured catalogs are [y]": queryengine.CodeNotFound,
		"worker lost": queryengine.CodeInternal,
	} {
		server.answer = func(string, string, string) error { return status.Error(codes.Internal, message) }
		var got *queryengine.Error
		if err := run(s, "SELECT "+string(want), sink{}); !errors.As(err, &got) || got.Code != want || got.Native != codes.Internal.String() {
			t.Errorf("%q = %#v", message, err)
		}
	}
}
