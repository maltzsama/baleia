package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/connections/sqe"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// sqeStub is a Flight SQL server that refuses a call without a token, as SQE
// does, and counts the calls.
type sqeStub struct {
	flightsql.BaseServer
	calls atomic.Int32
	// statements counts the statements; has and fail say how they answer.
	statements atomic.Int32
	mu         sync.Mutex
	has        map[string]bool
	fail       bool
	// ignoresScope makes the server answer a call that has no catalog scope.
	ignoresScope atomic.Bool
	// during, when set, runs while a statement waits for its answer.
	during atomic.Pointer[func()]
	scope  []string
}

func (s *sqeStub) GetFlightInfoCatalogs(context.Context, *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	s.calls.Add(1)
	return nil, status.Error(codes.Unauthenticated, "no token")
}

type sqeFixture struct {
	h     *API
	q     *repo.Repo
	admin context.Context
	owner db.UUID
	stub  *sqeStub
	// config is the sqe connection configuration that reaches stub.
	config *map[string]string
}

func newSQEFixture(t *testing.T) *sqeFixture {
	t.Helper()
	pool := testdb.New(t)
	q := repo.New(pool)
	stub := &sqeStub{}
	server := flight.NewServerWithMiddleware(nil)
	server.RegisterFlightService(flightsql.NewFlightServer(stub))
	if err := server.Init("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	t.Cleanup(server.Shutdown)
	host, port, err := net.SplitHostPort(server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	d, err := connections.NewDialer(connections.DialerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := providers.New(d, providers.Options{IncludeSQE: true})
	if err != nil {
		t.Fatal(err)
	}
	password := "x"
	user, err := q.CreateUser(context.Background(), db.CreateUserParams{Name: "a", Email: "a@sqe.test", PasswordHash: &password, Role: "admin", AuthProvider: "local"})
	if err != nil {
		t.Fatal(err)
	}
	return &sqeFixture{
		h: testAPI(handlerFields{
			store: pool, tx: storeTx{db: pool}, keyring: testKeyring(t), connections: reg,
			catalogCache: NewTTLStore[[]workspaceCatalogEntry](time.Minute), temporalClient: &fakeTemporalClient{},
		}),
		q: q, admin: ctxAs(user.ID.String(), "admin"), owner: user.ID, stub: stub,
		config: strMap("host", host, "port", port, "tls", "false"),
	}
}

// connection stores a connection of kind that the fixture's admin owns.
func (f *sqeFixture) connection(t *testing.T, kind string) openapi_types.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := f.q.CreateCatalogConnection(context.Background(), db.CreateCatalogConnectionParams{
		ID: db.UUID{Bytes: id, Valid: true}, Name: kind + " source", Type: kind, Url: "http://source.test", Config: []byte(`{}`), CreatedBy: f.owner,
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *sqeFixture) register(ctx context.Context, t *testing.T, typ string, config *map[string]string, source *openapi_types.UUID) (int, string) {
	t.Helper()
	resp, err := f.h.CreateEngine(ctx, CreateEngineRequestObject{Body: &CreateEngineRequest{
		Name: "lake", CatalogConnectionId: source,
		Connection: CreateCatalogConnectionRequest{Name: "lake engine", Type: typ, Config: config},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitCreateEngineResponse(rec); err != nil {
		t.Fatal(err)
	}
	return rec.Code, rec.Body.String()
}

func (f *sqeFixture) deleteConnection(t *testing.T, id openapi_types.UUID) (int, string) {
	t.Helper()
	resp, err := f.h.DeleteCatalogConnection(f.admin, DeleteCatalogConnectionRequestObject{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitDeleteCatalogConnectionResponse(rec); err != nil {
		t.Fatal(err)
	}
	return rec.Code, rec.Body.String()
}

// checksOf renders a test result as "success name[:skipped] ...".
func checksOf(t *testing.T, resp any, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var res TestCatalogConnectionResult
	if err := json.Unmarshal(raw, &res); err != nil || res.Checks == nil {
		t.Fatalf("result = %s, %v", raw, err)
	}
	out := []string{map[bool]string{true: "ok", false: "failed"}[res.Success]}
	for _, c := range *res.Checks {
		if c.Skipped != nil && *c.Skipped {
			c.Name += ":skipped"
		}
		out = append(out, c.Name)
	}
	return strings.Join(out, " ")
}

// TestSQEPing_ErrorCodes: a Ping that fails on the network gets the code that
// says how.
func TestSQEPing_ErrorCodes(t *testing.T) {
	t.Parallel()
	_, dialer := loopbackRegistry(t)
	provider := sqe.New(dialer)
	listen := func(t *testing.T) net.Listener {
		t.Helper()
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l
	}
	tests := []struct {
		name    string
		addr    func(t *testing.T) string
		timeout time.Duration
		want    string
	}{
		// The kernel completes the handshake; nothing ever answers.
		{"silent server", func(t *testing.T) string {
			t.Helper()
			return listen(t).Addr().String()
		}, 300 * time.Millisecond, codeTimeout},
		{"unknown host", func(*testing.T) string { return "sqe.invalid:50051" }, 2 * time.Second, codeUnreachable},
		{"refused port", func(t *testing.T) string {
			t.Helper()
			l := listen(t)
			_ = l.Close()
			return l.Addr().String()
		}, 2 * time.Second, codeUnreachable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			host, port, err := net.SplitHostPort(tt.addr(t))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), tt.timeout)
			defer cancel()
			err = provider.Ping(ctx, connections.Config{Values: map[string]string{"host": host, "port": port, "tls": "false"}})
			if err == nil {
				t.Fatal("Ping succeeded")
			}
			if got := classifyTestError(err); got != tt.want {
				t.Errorf("%v -> %s, want %s", err, got, tt.want)
			}
		})
	}
}

func TestSQEEngine_RegisterTestAndRemove(t *testing.T) {
	t.Parallel()
	f := newSQEFixture(t)
	polaris := f.connection(t, "polaris")

	code, body := f.register(f.admin, t, "sqe", f.config, &polaris)
	var engine Engine
	if err := json.Unmarshal([]byte(body), &engine); err != nil || code != http.StatusCreated {
		t.Fatalf("register = %d %s", code, body)
	}
	if engine.Kind != "sqe" || engine.IdentityMode != "per_user" || engine.CatalogConnectionId == nil || *engine.CatalogConnectionId != polaris {
		t.Fatalf("engine = %s", body)
	}

	tested, err := f.h.TestEngine(f.admin, TestEngineRequestObject{Id: engine.Id})
	if got := checksOf(t, tested, err); got != "ok reach auth:skipped version:skipped" {
		t.Errorf("engine test = %q", got)
	}
	saved, err := f.h.TestCatalogConnection(f.admin, TestCatalogConnectionRequestObject{Id: engine.ConnectionId})
	if got := checksOf(t, saved, err); got != "ok ping" {
		t.Errorf("connection test = %q", got)
	}
	changed, err := f.h.TestCatalogConnectionChanges(f.admin, TestCatalogConnectionChangesRequestObject{Id: engine.ConnectionId, Body: &UpdateCatalogConnectionRequest{}})
	if got := checksOf(t, changed, err); got != "ok ping" {
		t.Errorf("changes test = %q", got)
	}
	draft, err := f.h.TestConnectionDraft(f.admin, TestConnectionDraftRequestObject{Body: &TestConnectionRequest{Name: "draft", Type: "sqe", Config: f.config}})
	if got := checksOf(t, draft, err); got != "ok ping" {
		t.Errorf("draft test = %q", got)
	}

	disabled := false
	if _, err := f.q.UpdateEngine(context.Background(), db.UpdateEngineParams{ID: db.UUID{Bytes: engine.Id, Valid: true}, Enabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	tested, err = f.h.TestEngine(f.admin, TestEngineRequestObject{Id: engine.Id})
	if got := checksOf(t, tested, err); got != "failed" {
		t.Errorf("disabled engine test = %q", got)
	}

	code, body = f.deleteConnection(t, polaris)
	if code != http.StatusConflict || !strings.Contains(body, "connection_in_use") || !strings.Contains(body, "uses the catalogs") {
		t.Errorf("delete the catalog connection in use = %d %s", code, body)
	}
	if resp, err := f.h.DeleteEngine(f.admin, DeleteEngineRequestObject{Id: engine.Id}); err != nil || resp != (DeleteEngine204Response{}) {
		t.Fatalf("delete engine = %#v, %v", resp, err)
	}
	if code, body = f.deleteConnection(t, polaris); code != http.StatusNoContent {
		t.Errorf("delete the free catalog connection = %d %s", code, body)
	}
}

func TestSQEEngine_RefusesTheCatalogConnectionBeforeAnyOutboundCall(t *testing.T) {
	t.Parallel()
	f := newSQEFixture(t)
	var trinoCalls atomic.Int32
	trino := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { trinoCalls.Add(1) }))
	t.Cleanup(trino.Close)
	polaris, postgres := f.connection(t, "polaris"), f.connection(t, "postgresql")
	unknown := openapi_types.UUID(uuid.New())
	member := ctxAs(f.owner.String(), "member")
	stranger := ctxAs(uuid.NewString(), "member")

	bodies := map[string]string{}
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		typ    string
		config *map[string]string
		source *openapi_types.UUID
	}{
		{name: "missing", ctx: f.admin, typ: "sqe", config: f.config},
		{name: "unknown", ctx: f.admin, typ: "sqe", config: f.config, source: &unknown},
		{name: "not allowed", ctx: stranger, typ: "sqe", config: f.config, source: &polaris},
		{name: "not polaris", ctx: member, typ: "sqe", config: f.config, source: &postgres},
		{name: "on trino", ctx: f.admin, typ: "trino", config: strMap("url", trino.URL), source: &polaris},
	} {
		code, body := f.register(tc.ctx, t, tc.typ, tc.config, tc.source)
		if code != http.StatusUnprocessableEntity || !strings.Contains(body, `"validation_error"`) || !strings.Contains(body, `"field":"catalog_connection_id"`) {
			t.Errorf("%s = %d %s", tc.name, code, body)
		}
		bodies[tc.name] = body
	}
	if bodies["unknown"] != bodies["not allowed"] {
		t.Errorf("unknown and not allowed differ: %s / %s", bodies["unknown"], bodies["not allowed"])
	}
	if f.stub.calls.Load() != 0 || trinoCalls.Load() != 0 {
		t.Errorf("outbound calls = sqe %d, trino %d; want none", f.stub.calls.Load(), trinoCalls.Load())
	}
}

func TestSQEEngine_FollowsTheConnectionCatalogs(t *testing.T) {
	t.Parallel()
	f := newSQEFixture(t)
	ctx := context.Background()
	polaris := f.connection(t, "polaris")

	add := func(name string) openapi_types.UUID {
		t.Helper()
		resp, err := f.h.CreateCatalog(f.admin, CreateCatalogRequestObject{ConnectionId: polaris, Body: request[CreateCatalogRequest](t,
			`{"catalogs":[{"name":"`+name+`"}],"warehouse":"wh_`+name+`","extra_props":{}}`)})
		got, ok := resp.(CreateCatalog201JSONResponse)
		if err != nil || !ok {
			t.Fatalf("create %s = %#v, %v", name, resp, err)
		}
		return *got[0].Id
	}
	sales := add("sales")
	code, body := f.register(f.admin, t, "sqe", f.config, &polaris)
	var engine Engine
	if err := json.Unmarshal([]byte(body), &engine); err != nil || code != http.StatusCreated {
		t.Fatalf("register = %d %s", code, body)
	}
	bound := func(step string, want ...string) {
		t.Helper()
		rows, err := f.q.ListBindingsByEngine(ctx, db.UUID{Bytes: engine.Id, Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, b := range rows {
			got = append(got, b.EngineCatalogName)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: bound = %v, want %v", step, got, want)
		}
	}
	bound("registered", "wh_sales")
	ops := add("ops")
	bound("added", "wh_ops", "wh_sales")

	updated, err := f.h.UpdateCatalog(f.admin, UpdateCatalogRequestObject{ConnectionId: polaris, CatalogId: ops,
		Body: request[UpdateCatalogRequest](t, `{"warehouse":"wh_moved"}`)})
	if _, ok := updated.(UpdateCatalog200JSONResponse); err != nil || !ok {
		t.Fatalf("update = %#v, %v", updated, err)
	}
	bound("warehouse changed", "wh_moved", "wh_sales")

	// The same catalog on Trino too: a choice that names no engine stays there.
	ws, err := f.q.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "w", Type: "personal", OwnerUserID: f.owner})
	if err != nil {
		t.Fatal(err)
	}
	catalog := db.UUID{Bytes: sales, Valid: true}
	if _, err := f.q.UpsertWorkspaceCatalogGrant(ctx, db.UpsertWorkspaceCatalogGrantParams{WorkspaceID: ws.ID, CatalogID: catalog, GrantedBy: f.owner}); err != nil {
		t.Fatal(err)
	}
	onSQE, err := f.h.ResolveTarget(ctx, ws, nil)
	if err != nil || onSQE.EngineKind != "sqe" {
		t.Errorf("only SQE serves it: target = %+v, %v", onSQE, err)
	}
	trino, err := f.q.CreateEngine(ctx, db.CreateEngineParams{
		Name: "z-trino", Kind: "trino", Class: "federated", IdentityMode: "impersonation", ConnectionID: db.UUID{Bytes: f.connection(t, "trino"), Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.q.CreateManagedBinding(ctx, db.CreateManagedBindingParams{CatalogID: catalog, EngineID: trino.ID, EngineCatalogName: "sales"}); err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]*TargetRequest{"no target": nil, "catalog only": {CatalogId: &sales}} {
		got, err := f.h.ResolveTarget(ctx, ws, req)
		if err != nil || got.EngineID != trino.ID {
			t.Errorf("%s = %+v, %v; want Trino", name, got, err)
		}
	}
	named, err := f.h.ResolveTarget(ctx, ws, &TargetRequest{CatalogId: &sales, EngineId: &engine.Id})
	if err != nil || named.EngineKind != "sqe" {
		t.Errorf("engine named = %+v, %v", named, err)
	}

	deleted, err := f.h.DeleteCatalog(f.admin, DeleteCatalogRequestObject{ConnectionId: polaris, CatalogId: ops})
	if _, ok := deleted.(DeleteCatalog204Response); err != nil || !ok {
		t.Fatalf("delete = %#v, %v", deleted, err)
	}
	bound("deleted", "wh_sales")
}

// The registration form reads from the provider what it must ask and warn.
func TestSQEProvider_TellsTheFormWhatToAsk(t *testing.T) {
	t.Parallel()
	got := providerToPublic(sqe.New(nil))
	if got.CatalogConnectionTypes == nil || !slices.Equal(*got.CatalogConnectionTypes, []string{string(connections.KindPolaris)}) {
		t.Errorf("catalog_connection_types = %v", got.CatalogConnectionTypes)
	}
	var exposing []string
	for _, f := range got.ConfigSchema {
		if f.UserTokenExposedWhenOff != nil && *f.UserTokenExposedWhenOff {
			exposing = append(exposing, f.Key)
		}
	}
	if !slices.Equal(exposing, []string{"tls"}) {
		t.Errorf("fields that expose the user token when off = %v", exposing)
	}
}
