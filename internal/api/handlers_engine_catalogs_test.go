package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/execscope"
	"github.com/maltzsama/baleia/internal/queryengine"
	sqeengine "github.com/maltzsama/baleia/internal/queryengine/sqe"
	"github.com/maltzsama/baleia/internal/sqescope"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// GetFlightInfoStatement answers as SQE 0.59.1 does: a call needs a scope, a
// catalog outside it is not found and one the server lacks is Internal.
func (s *sqeStub) GetFlightInfoStatement(ctx context.Context, q flightsql.StatementQuery, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	s.statements.Add(1)
	if during := s.during.Load(); during != nil {
		(*during)()
	}
	md, _ := metadata.FromIncomingContext(ctx)
	var scope struct {
		Catalogs map[string]string `json:"catalogs"`
	}
	parts := strings.Split(strings.Join(md.Get("x-sqe-catalog-scope"), ""), ".")
	if len(parts) != 3 && !s.ignoresScope.Load() {
		return nil, status.Error(codes.PermissionDenied, "a catalog scope is required")
	}
	payload, _ := base64.RawURLEncoding.DecodeString(parts[min(1, len(parts)-1)])
	_ = json.Unmarshal(payload, &scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	if q.GetQuery() == "SELECT 1" {
		s.scope = slices.Sorted(maps.Keys(scope.Catalogs))
	}
	if s.fail {
		return nil, status.Error(codes.Unavailable, "down; configured catalogs are [hidden_catalog]")
	}
	if name, _, listing := strings.Cut(strings.TrimPrefix(q.GetQuery(), `SELECT * FROM "`), `".information_schema`); listing {
		if _, listed := scope.Catalogs[name]; !listed {
			return nil, status.Error(codes.NotFound, "Catalog '"+name+"' not found")
		}
		if !s.has[name] {
			_ = grpc.SetTrailer(ctx, metadata.Pairs("x-sqe-error-code", "CATALOG_ERROR"))
			return nil, status.Error(codes.Internal, "unknown catalog '"+name+"' in 3-part identifier; configured catalogs are [hidden_catalog]")
		}
	}
	ticket, err := flightsql.CreateStatementQueryTicket([]byte("t"))
	return &flight.FlightInfo{FlightDescriptor: desc, Endpoint: []*flight.FlightEndpoint{{Ticket: &flight.Ticket{Ticket: ticket}}}}, err
}

func (s *sqeStub) DoGetStatement(context.Context, flightsql.StatementQueryTicket) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	ch := make(chan flight.StreamChunk)
	close(ch)
	return arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64}}, nil), ch, nil
}

func (s *sqeStub) set(fail bool, has ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail, s.has = fail, map[string]bool{}
	for _, name := range has {
		s.has[name] = true
	}
}

// lastScope is the catalogs of the scope of the last "SELECT 1".
func (s *sqeStub) lastScope() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scope
}

// userTokens is the signed-in user's token; "" is a user without one. local
// names a principal who never has one.
type userTokens struct{ token, local string }

func (u *userTokens) CatalogToken(context.Context, string, queryengine.SessionSpec) (string, error) {
	return "", nil
}

func (u *userTokens) UserToken(_ context.Context, spec queryengine.SessionSpec) (string, error) {
	if u.token == "" || spec.Identity.Principal == u.local {
		return "", queryengine.NewUserTokenError(queryengine.CodeUserSignInRequired, "sqe")
	}
	return u.token, nil
}

// followingFixture is an SQE engine that follows a connection with the
// catalogs sales and ops, behind the Manager.
type followingFixture struct {
	*sqeFixture
	source, engine openapi_types.UUID
	sales, ops     openapi_types.UUID // catalogs
	tokens         *userTokens
}

func newFollowingFixture(t *testing.T) *followingFixture {
	t.Helper()
	f := &followingFixture{sqeFixture: newSQEFixture(t)}
	f.source = f.connection(t, "polaris")
	for name, id := range map[string]*openapi_types.UUID{"sales": &f.sales, "ops": &f.ops} {
		resp, err := f.h.CreateCatalog(f.admin, CreateCatalogRequestObject{ConnectionId: f.source, Body: request[CreateCatalogRequest](t,
			`{"catalogs":[{"name":"`+name+`"}],"warehouse":"wh_`+name+`","extra_props":{}}`)})
		got, ok := resp.(CreateCatalog201JSONResponse)
		if err != nil || !ok {
			t.Fatalf("create %s = %#v, %v", name, resp, err)
		}
		*id = *got[0].Id
	}
	code, body := f.register(f.admin, t, "sqe", f.config, &f.source)
	var engine Engine
	if err := json.Unmarshal([]byte(body), &engine); err != nil || code != http.StatusCreated {
		t.Fatalf("register = %d %s", code, body)
	}
	f.engine = engine.Id

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := sqescope.Load(string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), "")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := sqescope.NewSigner(keys, "https://baleia.example.test")
	if err != nil {
		t.Fatal(err)
	}
	kinds, err := queryengine.NewRegistry(sqeengine.Spec(dialect.NewRegistry().MustGet(dialect.SQE), signer, nil))
	if err != nil {
		t.Fatal(err)
	}
	dialer, err := connections.NewDialer(connections.DialerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": "https://idp.test", "azp": "baleia", "sub": "u", "jti": uuid.NewString(),
	}).SignedString([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	f.tokens = &userTokens{token: token}
	manager := queryengine.NewManager(f.q, testKeyring(t), f.h.connections, dialer, kinds)
	manager.SetCatalogCredentials(f.tokens)
	t.Cleanup(manager.Close)
	f.h.CatalogHandlers.engines = manager
	f.stub.set(false, "wh_sales", "hidden_catalog")
	return f
}

// binding is the engine's binding of a catalog, as every endpoint that shows
// it agrees it is.
func (f *followingFixture) binding(t *testing.T, catalog openapi_types.UUID) CatalogBinding {
	t.Helper()
	listed, err := f.h.ListEngineBindings(f.admin, ListEngineBindingsRequestObject{Id: f.engine})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range listed.(ListEngineBindings200JSONResponse) {
		if b.CatalogId != catalog {
			continue
		}
		one, err := f.h.GetCatalogBinding(f.admin, GetCatalogBindingRequestObject{Id: b.Id})
		if err != nil {
			t.Fatal(err)
		}
		if got := CatalogBinding(one.(GetCatalogBinding200JSONResponse)); render(t, got) != render(t, b) {
			t.Errorf("one = %s, listed = %s", render(t, got), render(t, b))
		}
		// The batched status, which the metadata and target listings use.
		batched, err := f.q.ListBindingStatusByCatalog(context.Background(), db.UUID{Bytes: catalog, Valid: true})
		if err != nil || len(batched) != 1 || batched[0].SyncStatus != string(*b.SyncStatus) {
			t.Errorf("batched = %+v, %v; want %s", batched, err, *b.SyncStatus)
		}
		return b
	}
	t.Fatalf("no binding of catalog %s", catalog)
	return CatalogBinding{}
}

func render(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// state is "status lifecycle error_code".
func (f *followingFixture) state(t *testing.T, step string, catalog openapi_types.UUID, want string) {
	t.Helper()
	b := f.binding(t, catalog)
	got := string(*b.SyncStatus) + " " + string(*b.LifecycleState)
	if b.LastErrorCode != nil {
		got += " " + *b.LastErrorCode
	}
	if got != want {
		t.Errorf("%s: binding = %q, want %q", step, got, want)
	}
}

func (f *followingFixture) sync(t *testing.T, catalog openapi_types.UUID) (int, string) {
	t.Helper()
	resp, err := f.h.SyncCatalogBinding(f.admin, SyncCatalogBindingRequestObject{Id: f.binding(t, catalog).Id})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitSyncCatalogBindingResponse(rec); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"hidden_catalog", f.tokens.token} {
		if secret != "" && strings.Contains(rec.Body.String(), secret) {
			t.Errorf("sync answered with %q: %s", secret, rec.Body.String())
		}
	}
	return rec.Code, rec.Body.String()
}

func (f *followingFixture) patch(ctx context.Context, t *testing.T, id openapi_types.UUID, body string) (int, string) {
	t.Helper()
	resp, err := f.h.UpdateCatalogBinding(ctx, UpdateCatalogBindingRequestObject{Id: id, Body: request[UpdateCatalogBindingJSONRequestBody](t, body)})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitUpdateCatalogBindingResponse(rec); err != nil {
		t.Fatal(err)
	}
	return rec.Code, rec.Body.String()
}

func (f *followingFixture) warehouse(t *testing.T, catalog openapi_types.UUID, name string) {
	t.Helper()
	resp, err := f.h.UpdateCatalog(f.admin, UpdateCatalogRequestObject{ConnectionId: f.source, CatalogId: catalog,
		Body: request[UpdateCatalogRequest](t, `{"warehouse":"`+name+`"}`)})
	if _, ok := resp.(UpdateCatalog200JSONResponse); err != nil || !ok {
		t.Fatalf("update = %#v, %v", resp, err)
	}
}

func TestEngineCatalog_Check(t *testing.T) {
	t.Parallel()
	f := newFollowingFixture(t)
	engineID := db.UUID{Bytes: f.engine, Valid: true}
	observed := func() (n int) {
		t.Helper()
		rows, err := f.q.ListEngineObservations(context.Background(), engineID)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	f.state(t, "never checked", f.ops, "pending active")

	// The first question of this engine: opening the session fails.
	if code, body := f.sync(t, f.ops); code != http.StatusConflict || !strings.Contains(body, `"catalog_not_on_engine"`) || !strings.Contains(body, "wh_ops") {
		t.Errorf("absent = %d %s", code, body)
	}
	f.state(t, "absent", f.ops, "error active catalog_not_on_engine")
	if code, body := f.sync(t, f.sales); code != http.StatusOK {
		t.Errorf("present = %d %s", code, body)
	}
	f.state(t, "present", f.sales, "synced active")
	// The session opens now, and the statement fails.
	if code, body := f.sync(t, f.ops); code != http.StatusConflict || !strings.Contains(body, `"catalog_not_on_engine"`) {
		t.Errorf("absent again = %d %s", code, body)
	}
	f.stub.set(false, "wh_sales", "wh_ops")
	if code, body := f.sync(t, f.ops); code != http.StatusOK {
		t.Errorf("fixed = %d %s", code, body)
	}
	f.state(t, "fixed", f.ops, "synced active")

	f.warehouse(t, f.ops, "wh_moved")
	f.state(t, "renamed", f.ops, "pending active")

	before := observed()
	f.stub.set(true)
	if code, body := f.sync(t, f.ops); code != http.StatusConflict || !strings.Contains(body, `"engine_unavailable"`) {
		t.Errorf("unavailable = %d %s", code, body)
	}
	token := f.tokens.token
	f.tokens.token = ""
	if code, body := f.sync(t, f.ops); code != http.StatusConflict || !strings.Contains(body, `"user_sign_in_required"`) {
		t.Errorf("no token = %d %s", code, body)
	}
	f.tokens.token = token
	if got := observed(); got != before {
		t.Errorf("observations = %d after unknown answers, want %d", got, before)
	}
	f.state(t, "unknown answers", f.ops, "pending active")
}

// TestEngineCatalog_ChangedDuringCheck: the answer shows the binding as it is
// once the engine has answered, not as it was when the check began.
func TestEngineCatalog_ChangedDuringCheck(t *testing.T) {
	t.Parallel()
	f := newFollowingFixture(t)
	id := f.binding(t, f.sales).Id
	takeOff := func() {
		if code, body := f.patch(f.admin, t, id, `{"enabled":false}`); code != http.StatusOK {
			t.Errorf("take off = %d %s", code, body)
		}
	}
	for _, tt := range []struct {
		name string
		fail bool
		want int
	}{{"answered", false, http.StatusOK}, {"not known", true, http.StatusConflict}} {
		if code, body := f.patch(f.admin, t, id, `{"enabled":true}`); code != http.StatusOK {
			t.Fatalf("%s: put back = %d %s", tt.name, code, body)
		}
		f.stub.set(tt.fail, "wh_sales")
		f.stub.during.Store(&takeOff)
		code, body := f.sync(t, f.sales)
		f.stub.during.Store(nil)
		if code != tt.want || !strings.Contains(body, `"enabled":false`) || !strings.Contains(body, `"lifecycle_state":"disabled"`) ||
			!strings.Contains(body, `"sync_status":"disabled"`) {
			t.Errorf("%s = %d %s", tt.name, code, body)
		}
	}

	if code, body := f.patch(f.admin, t, id, `{"enabled":true}`); code != http.StatusOK {
		t.Fatalf("put back = %d %s", code, body)
	}
	f.stub.set(false, "wh_sales")
	remove := func() {
		if err := f.q.SetCatalogEnabled(context.Background(), db.SetCatalogEnabledParams{ID: db.UUID{Bytes: f.sales, Valid: true}}); err != nil {
			t.Error(err)
		}
	}
	f.stub.during.Store(&remove)
	if code, body := f.sync(t, f.sales); code != http.StatusNotFound {
		t.Errorf("removed = %d %s", code, body)
	}
}

func TestEngineCatalog_TakenOff(t *testing.T) {
	t.Parallel()
	f := newFollowingFixture(t)
	ctx := context.Background()
	ws, err := f.q.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "w", Type: "personal", OwnerUserID: f.owner})
	if err != nil {
		t.Fatal(err)
	}
	catalog := db.UUID{Bytes: f.sales, Valid: true}
	if _, err := f.q.UpsertWorkspaceCatalogGrant(ctx, db.UpsertWorkspaceCatalogGrantParams{WorkspaceID: ws.ID, CatalogID: catalog, GrantedBy: f.owner}); err != nil {
		t.Fatal(err)
	}
	scope := func(step string, want ...string) {
		t.Helper()
		got, err := execscope.For(f.q, ws.ID, db.UUID{Bytes: f.engine, Valid: true})(ctx)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: scope = %v, %v; want %v", step, got, err, want)
		}
	}
	scope("bound", "wh_sales")
	id := f.binding(t, f.sales).Id
	cached := func() bool {
		_, ok := f.h.catalogCache.Get("k")
		return ok
	}

	for range 2 { // idempotent
		f.h.catalogCache.Set("k", nil)
		if code, body := f.patch(f.admin, t, id, `{"enabled":false}`); code != http.StatusOK || cached() {
			t.Fatalf("take off = %d %s", code, body)
		}
	}
	f.state(t, "taken off", f.sales, "disabled disabled")
	scope("taken off")
	f.warehouse(t, f.sales, "wh_moved")
	for _, enabled := range []bool{false, true} {
		if err := f.q.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: catalog, Enabled: enabled}); err != nil {
			t.Fatal(err)
		}
	}
	f.state(t, "after catalog writes", f.sales, "disabled disabled")
	scope("after catalog writes")
	if code, body := f.sync(t, f.sales); code != http.StatusUnprocessableEntity || !strings.Contains(body, `"binding_disabled"`) {
		t.Errorf("sync while off = %d %s", code, body)
	}

	// A disabled catalog whose warehouse changed keeps the old name.
	setEnabled := func(on bool) {
		t.Helper()
		if err := f.q.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: catalog, Enabled: on}); err != nil {
			t.Fatal(err)
		}
	}
	setEnabled(false)
	f.warehouse(t, f.sales, "wh_later")
	if code, body := f.patch(f.admin, t, id, `{"enabled":true}`); code != http.StatusConflict || !strings.Contains(body, `"name_in_use"`) {
		t.Errorf("put back under an old name = %d %s", code, body)
	}
	setEnabled(true)

	// Policies do not keep a catalog off: the scope is what leaves it out.
	f.h.dataPolicies = fakePolicyGuard{catalog: true}
	if code, body := f.patch(f.admin, t, id, `{"enabled":true}`); code != http.StatusOK {
		t.Fatalf("put back = %d %s", code, body)
	}
	f.state(t, "put back", f.sales, "pending active")
	scope("put back", "wh_later")

	for _, body := range []string{`{"engine_catalog_name":"other","enabled":false}`, `{"extra_props":{}}`} {
		if code, got := f.patch(f.admin, t, id, body); code != http.StatusUnprocessableEntity || !strings.Contains(got, `"not_allowed"`) {
			t.Errorf("patch %s = %d %s", body, code, got)
		}
	}
	if code, body := f.patch(ctxAs(uuid.NewString(), "member"), t, id, `{"enabled":false}`); code != http.StatusNotFound && code != http.StatusForbidden {
		t.Errorf("stranger = %d %s", code, body)
	}
	resp, err := f.h.DeleteCatalogBinding(f.admin, DeleteCatalogBindingRequestObject{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := resp.(DeleteCatalogBinding422JSONResponse); !ok || got.Code != ErrorCodeBindingNotManaged || !strings.Contains(got.Message, "disable") {
		t.Errorf("delete = %#v", resp)
	}
	scope("after refusals", "wh_later")
	if f.stub.statements.Load() != 0 {
		t.Errorf("statements = %d; only sync asks the engine", f.stub.statements.Load())
	}
}
