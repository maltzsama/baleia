package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/bindings"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/catalogs/topology"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
	wsaccess "github.com/maltzsama/baleia/internal/workspaces/access"
)

// fakeTrino records every statement it receives and answers FINISHED.
type fakeTrino struct {
	mu   sync.Mutex
	sqls []string
	srv  *httptest.Server
}

func newFakeTrino(t *testing.T) *fakeTrino {
	t.Helper()
	f := &fakeTrino{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/statement" {
			b, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			f.sqls = append(f.sqls, string(b))
			f.mu.Unlock()
			_, _ = io.WriteString(w, `{"id":"q1","stats":{"state":"FINISHED"}}`)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// statements are the catalog statements sent; the observation that follows
// each lifecycle procedure (#38) is left out.
func (f *fakeTrino) statements() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, s := range f.sqls {
		if !strings.HasPrefix(s, "SELECT catalog_name, connector_name FROM system.metadata.catalogs") {
			out = append(out, s)
		}
	}
	return out
}

type authzFake struct {
	lifecycleFake
	conn            db.CatalogConnection
	cat             db.Catalog
	updated         []db.UpdateCatalogParams
	upserts         []string
	disabled        []string // registry rows soft-deleted
	bindingUpserts  []db.UpsertManagedBindingParams
	registryErr     []string
	order           []string
	mu              sync.Mutex
	g               grantsState
	syncState       db.GetCatalogSyncStateRow
	createdCatalogs []db.Catalog
	createdConns    []db.CreateCatalogConnectionParams
	secondary       []db.CreateManagedBindingParams
	noTrinoEngine   bool
}

func (q *authzFake) GetCatalogSyncState(context.Context, db.UUID) (db.GetCatalogSyncStateRow, error) {
	return q.syncState, nil
}

func (q *authzFake) ListQueryClasses(context.Context, db.ListQueryClassesParams) ([]db.ListQueryClassesRow, error) {
	return nil, nil
}

func (q *authzFake) GetCatalogConnectionByID(_ context.Context, id db.UUID) (db.CatalogConnection, error) {
	if id.Bytes == [16]byte{0xC9} { // the engine's own, system-owned connection
		return db.CatalogConnection{ID: id, Name: "trino", Type: "trino", Config: []byte(`{"url":"http://trino:8080"}`)}, nil
	}
	if id.Bytes != q.conn.ID.Bytes {
		return db.CatalogConnection{}, db.ErrNoRows
	}
	return q.conn, nil
}

func (q *authzFake) GetCatalogByID(_ context.Context, id db.UUID) (db.Catalog, error) {
	if id.Bytes != q.cat.ID.Bytes {
		return db.Catalog{}, db.ErrNoRows
	}
	return q.cat, nil
}

func (*authzFake) LockPublishedPolicies(context.Context) error { return nil }

func (q *authzFake) CreateCatalog(_ context.Context, p db.CreateCatalogParams) (db.Catalog, error) {
	c := db.Catalog{
		ID: db.UUID{Bytes: uuid.New(), Valid: true}, ConnectionID: p.ConnectionID, Name: p.Name,
		TrinoCatalogName: p.TrinoCatalogName, ClusterID: p.ClusterID, Warehouse: p.Warehouse,
		Connector: p.Connector, ExtraProps: p.ExtraProps, Config: p.Config, Origin: "source", Enabled: true,
	}
	q.createdCatalogs = append(q.createdCatalogs, c)
	return c, nil
}

func (*authzFake) SetCatalogEnabled(context.Context, db.SetCatalogEnabledParams) error { return nil }

func (q *authzFake) ListBindingsByEngine(_ context.Context, engineID db.UUID) ([]db.CatalogBinding, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.init()
	var out []db.CatalogBinding
	for _, b := range q.tracked {
		if b.EngineID == engineID {
			out = append(out, b)
		}
	}
	return out, nil
}

func (q *authzFake) ListCatalogsByConnection(context.Context, db.UUID) ([]db.Catalog, error) {
	return []db.Catalog{q.cat}, nil
}

func (q *authzFake) ListBindingsByCatalog(_ context.Context, id db.UUID) ([]db.CatalogBinding, error) {
	q.lmu.Lock()
	defer q.lmu.Unlock()
	var out []db.CatalogBinding
	for _, b := range q.tracked {
		if b.CatalogID == id {
			out = append(out, b)
		}
	}
	return out, nil
}

func (q *authzFake) GetTrinoClusterByEngine(_ context.Context, id db.UUID) (db.TrinoCluster, error) {
	return db.TrinoCluster{ID: db.UUID{Bytes: [16]byte{0xCC}, Valid: true}, Name: "default", EngineID: id}, nil
}

func (q *authzFake) GetDefaultTrinoCluster(context.Context) (db.TrinoCluster, error) {
	if q.noTrinoEngine {
		return db.TrinoCluster{ID: db.UUID{Bytes: [16]byte{0xCC}, Valid: true}, Name: "default"}, nil
	}
	return db.TrinoCluster{ID: db.UUID{Bytes: [16]byte{0xCC}, Valid: true}, Name: "default", EngineID: db.UUID{Bytes: [16]byte{0xE1}, Valid: true}}, nil
}

func (q *authzFake) GetBinding(_ context.Context, id db.UUID) (db.CatalogBinding, error) {
	if b, ok := q.current(id); ok {
		return b, nil
	}
	return db.CatalogBinding{}, db.ErrNoRows
}

func (q *authzFake) UpdateCatalogConnection(_ context.Context, p db.UpdateCatalogConnectionParams) (db.CatalogConnection, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if p.Name != nil {
		q.conn.Name = *p.Name
	}
	if p.Url != nil {
		q.conn.Url = *p.Url
	}
	if p.Config != nil {
		q.conn.Config = p.Config
	}
	if p.CredentialsEnc != nil {
		q.conn.CredentialsEnc = p.CredentialsEnc
	}
	return q.conn, nil
}

func (q *authzFake) UpdateCatalog(_ context.Context, p db.UpdateCatalogParams) (db.Catalog, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.updated = append(q.updated, p)
	c := q.cat
	c.Name, c.Warehouse, c.Connector, c.ExtraProps, c.TrinoCatalogName = p.Name, p.Warehouse, p.Connector, p.ExtraProps, p.TrinoCatalogName
	if p.Config != nil {
		c.Config = p.Config
	}
	return c, nil
}

func (q *authzFake) UpsertTrinoCatalogRegistry(_ context.Context, p db.UpsertTrinoCatalogRegistryParams) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.upserts = append(q.upserts, p.CatalogName)
	q.order = append(q.order, "upsert")
	q.noteRegistry(p.CatalogName, p.CatalogVersion)
	return nil
}

func (q *authzFake) GetTrinoClusterByID(_ context.Context, id db.UUID) (db.TrinoCluster, error) {
	return db.TrinoCluster{ID: id, Name: "default", EngineID: db.UUID{Bytes: [16]byte{0xE1}, Valid: true}}, nil
}

func (q *authzFake) UpsertManagedBinding(_ context.Context, p db.UpsertManagedBindingParams) (db.CatalogBinding, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.bindingUpserts = append(q.bindingUpserts, p)
	return q.track(db.CatalogBinding{
		ID: db.UUID{Bytes: [16]byte{0xB0}, Valid: true}, CatalogID: p.CatalogID, EngineID: p.EngineID, EngineCatalogName: p.EngineCatalogName,
		Connector: p.Connector, Mode: "managed", Enabled: p.Enabled, LifecycleState: p.LifecycleState, DesiredVersion: p.DesiredVersion,
	}), nil
}

func (q *authzFake) UpdateBinding(_ context.Context, p db.UpdateBindingParams) (db.CatalogBinding, error) {
	b, ok := q.current(p.ID)
	if !ok || !slices.Contains(p.FromStates, b.LifecycleState) {
		return db.CatalogBinding{}, db.ErrNoRows
	}
	b.EngineCatalogName, b.Connector, b.ExtraProps, b.Enabled, b.LifecycleState = p.EngineCatalogName, p.Connector, p.ExtraProps, p.Enabled, p.LifecycleState
	if p.DesiredVersion != nil {
		b.DesiredVersion = p.DesiredVersion
	}
	q.mu.Lock()
	q.bindingUpserts = append(q.bindingUpserts, db.UpsertManagedBindingParams{EngineCatalogName: p.EngineCatalogName})
	q.mu.Unlock()
	return q.track(b), nil
}

func (q *authzFake) GetEngineByID(_ context.Context, id db.UUID) (db.Engine, error) {
	return db.Engine{ID: id, Name: "default", Kind: "trino", Class: "federated", ConnectionID: db.UUID{Bytes: [16]byte{0xC9}, Valid: true}, Enabled: true}, nil
}

func (q *authzFake) DisableManagedBindingsOfCatalog(context.Context, db.UUID) error { return nil }

func (q *authzFake) SoftDeleteTrinoCatalogRegistry(_ context.Context, p db.SoftDeleteTrinoCatalogRegistryParams) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.disabled = append(q.disabled, p.CatalogName)
	return nil
}

func (q *authzFake) ListEnabledCatalogs(context.Context) ([]db.Catalog, error) {
	return []db.Catalog{q.cat}, nil
}

const (
	ownerID    = "11111111-1111-1111-1111-111111111111"
	strangerID = "22222222-2222-2222-2222-222222222222"
	adminID    = "33333333-3333-3333-3333-333333333333"
)

func ctxAs(id, role string) context.Context {
	ctx := context.WithValue(context.Background(), auth.ContextKeyUserID, id)
	return context.WithValue(ctx, auth.ContextKeyRole, role)
}

// newAuthzHandlers builds a Handlers whose single connection (and one catalog
// under it) belongs to ownerID, with a recording fake Trino.
func newAuthzHandlers(t *testing.T) (*API, *authzFake, *fakeTrino) {
	t.Helper()
	owner, err := uuidFromString(ownerID)
	if err != nil {
		t.Fatal(err)
	}
	kr := testKeyring(t)
	connID := db.UUID{Bytes: [16]byte{0xC1}, Valid: true}
	sealed, err := kr.Seal([]byte(`{"client_id":"id","client_secret":"secret"}`), "catalog_connections:"+uuidString(connID))
	if err != nil {
		t.Fatal(err)
	}
	q := &authzFake{
		conn: db.CatalogConnection{ID: connID, Name: "src", Type: "polaris", Url: "http://polaris:8181", CreatedBy: owner, CredentialsEnc: &sealed},
		cat: db.Catalog{
			ID: db.UUID{Bytes: [16]byte{0xCA}, Valid: true}, ConnectionID: connID, Name: "wh", Origin: "source", TrinoCatalogName: strp("wh"),
			ClusterID: db.UUID{Bytes: [16]byte{0xCC}, Valid: true}, Warehouse: strp("wh"), SourceRef: strp("wh"), Connector: strp("iceberg"), ExtraProps: []byte("{}"),
		},
	}
	// The catalog's primary binding, active (#38).
	q.track(db.CatalogBinding{
		ID: db.UUID{Bytes: [16]byte{0xB0}, Valid: true}, CatalogID: q.cat.ID, EngineID: db.UUID{Bytes: [16]byte{0xE1}, Valid: true},
		EngineCatalogName: "wh", Mode: "managed", Enabled: true, LifecycleState: "active",
	})
	ft := newFakeTrino(t)
	h := testAPI(handlerFields{
		queries: q, tx: directTx{q: q},
		keyring:      kr,
		settings:     SettingsFromConfig(&config.Config{TrinoUserIdentity: "uuid"}),
		catalogCache: NewTTLStore[[]workspaceCatalogEntry](time.Minute),
		connections:  testRegistry(t),
	})
	h.engines, h.binder = trinoBackends(ft.srv.URL)
	return h, q, ft
}

func uuidString(u db.UUID) string {
	s, _ := u.Value()
	return s.(string)
}

func reqIDs(q *authzFake) (conn [16]byte, cat [16]byte) { return q.conn.ID.Bytes, q.cat.ID.Bytes }

func TestListCatalogs_Authz(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	conn, _ := reqIDs(q)
	for name, tc := range map[string]struct {
		ctx  context.Context
		want int
	}{
		"owner": {ctxAs(ownerID, "member"), 200}, "admin": {ctxAs(adminID, "admin"), 200}, "stranger": {ctxAs(strangerID, "member"), 404},
	} {
		resp, err := h.ListCatalogs(tc.ctx, ListCatalogsRequestObject{ConnectionId: conn})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if code := visitCode(t, resp); code != tc.want {
			t.Errorf("%s: status %d, want %d", name, code, tc.want)
		}
	}
}

func TestGetCatalog_Authz(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	conn, cat := reqIDs(q)
	get := func(ctx context.Context, c, k [16]byte) int {
		resp, err := h.GetCatalog(ctx, GetCatalogRequestObject{ConnectionId: c, CatalogId: k})
		if err != nil {
			t.Fatal(err)
		}
		return visitCode(t, resp)
	}
	if got := get(ctxAs(ownerID, "member"), conn, cat); got != 200 {
		t.Errorf("owner: %d", got)
	}
	if got := get(ctxAs(adminID, "admin"), conn, cat); got != 200 {
		t.Errorf("admin: %d", got)
	}
	if got := get(ctxAs(strangerID, "member"), conn, cat); got != 404 {
		t.Errorf("stranger: %d", got)
	}
	// The catalog must be reached through its own connection.
	if got := get(ctxAs(ownerID, "member"), [16]byte{0xFF}, cat); got != 404 {
		t.Errorf("catalog under a different connection id: %d, want 404", got)
	}
}

func TestUpdateCatalog_Authz(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	conn, cat := reqIDs(q)
	body := &UpdateCatalogRequest{Warehouse: strp("wh2")}

	resp, err := h.UpdateCatalog(ctxAs(strangerID, "member"), UpdateCatalogRequestObject{ConnectionId: conn, CatalogId: cat, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 404 {
		t.Fatalf("stranger: %d, want 404", code)
	}
	if len(q.updated) != 0 || len(ft.statements()) != 0 {
		t.Fatalf("a foreign update changed state: updated=%d trino=%v", len(q.updated), ft.statements())
	}

	resp, err = h.UpdateCatalog(ctxAs(ownerID, "member"), UpdateCatalogRequestObject{ConnectionId: conn, CatalogId: cat, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 200 || len(q.updated) != 1 {
		t.Fatalf("owner: %d updated=%d", code, len(q.updated))
	}
}

// TestUpdateCatalog_RenamePersistsAndRecreatesInOrder pins #132 and the
// binder's rename (#80): the new trino_catalog_name is written with the row,
// the catalog is created under the new name (registry row first), and only
// then is the old name disabled and dropped, so it never goes missing. The
// same-name order of #129 (DROP, upsert, CREATE) is TestSyncCatalog_Authz.
func TestUpdateCatalog_RenamePersistsAndRecreatesInOrder(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	conn, cat := reqIDs(q)
	resp, err := h.UpdateCatalog(ctxAs(ownerID, "member"), UpdateCatalogRequestObject{ConnectionId: conn, CatalogId: cat, Body: &UpdateCatalogRequest{TrinoCatalogName: strp("wh_renamed")}})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 200 {
		t.Fatalf("status %d", code)
	}
	if len(q.updated) != 1 || q.updated[0].TrinoCatalogName == nil || *q.updated[0].TrinoCatalogName != "wh_renamed" {
		t.Fatalf("rename not persisted: %+v", q.updated)
	}
	var seq []string
	for _, s := range ft.statements() {
		switch {
		case strings.HasPrefix(s, "DROP CATALOG"):
			seq = append(seq, "drop")
		case strings.HasPrefix(s, "CREATE CATALOG"):
			seq = append(seq, "create")
		}
	}
	if strings.Join(seq, ",") != "create,drop" {
		t.Fatalf("statement order = %v, want create (new name), drop (old name)", seq)
	}
	stmts := ft.statements()
	if !strings.Contains(stmts[len(stmts)-2], "wh_renamed") || !strings.Contains(stmts[len(stmts)-1], "wh") || strings.Contains(stmts[len(stmts)-1], "wh_renamed") {
		t.Fatalf("statements = %q", stmts)
	}
	if len(q.upserts) != 1 || q.upserts[0] != "wh_renamed" || len(q.disabled) != 1 || q.disabled[0] != "wh" {
		t.Fatalf("registry upserts = %v, disabled = %v", q.upserts, q.disabled)
	}
}

func TestSyncCatalog_Authz(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	_, cat := reqIDs(q)

	resp, err := h.SyncCatalog(ctxAs(strangerID, "member"), SyncCatalogRequestObject{CatalogId: cat})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 404 {
		t.Fatalf("stranger: %d, want 404", code)
	}
	if len(ft.statements()) != 0 {
		t.Fatalf("a foreign sync reached Trino: %v", ft.statements())
	}

	resp, err = h.SyncCatalog(ctxAs(adminID, "admin"), SyncCatalogRequestObject{CatalogId: cat})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 200 {
		t.Fatalf("admin: %d, want 200", code)
	}
	var seq []string
	for _, s := range ft.statements() {
		if strings.HasPrefix(s, "DROP CATALOG") {
			seq = append(seq, "drop")
		} else if strings.HasPrefix(s, "CREATE CATALOG") {
			seq = append(seq, "create")
		}
	}
	if len(seq) != 2 || seq[0] != "drop" || seq[1] != "create" || len(q.upserts) != 1 {
		t.Fatalf("sync did drop/upsert/create wrongly: %v upserts=%v", seq, q.upserts)
	}
}

// TestSyncCatalog_FailedRecreateIsASyncError: a DDL failure is recorded and
// answered 409, never reported as synced.
func TestSyncCatalog_FailedRecreateIsASyncError(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(string(b), "CREATE CATALOG") {
			_, _ = io.WriteString(w, `{"id":"q","error":{"message":"boom","errorName":"GENERIC_INTERNAL_ERROR"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"q","stats":{"state":"FINISHED"}}`)
	}))
	defer failing.Close()
	h.engines, h.binder = trinoBackends(failing.URL)
	_, cat := reqIDs(q)
	resp, err := h.SyncCatalog(ctxAs(ownerID, "member"), SyncCatalogRequestObject{CatalogId: cat})
	if err != nil {
		t.Fatal(err)
	}
	// The error lives on the binding (#38), never in the registry: writing it
	// there would overwrite the plugin's confirmation.
	b, _ := q.current(db.UUID{Bytes: [16]byte{0xB0}, Valid: true})
	if code := visitCode(t, resp); code != 409 || b.LifecycleState != "error" || b.LastErrorMessage == nil || len(q.registryErr) != 0 {
		t.Fatalf("status %d binding=%+v registryErr=%v, want 409 with the error on the binding", code, b, q.registryErr)
	}
}

func TestDeleteCatalog_ForeignUser404_NoTrinoCall(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	conn, cat := reqIDs(q)
	resp, err := h.DeleteCatalog(ctxAs(strangerID, "member"), DeleteCatalogRequestObject{ConnectionId: conn, CatalogId: cat})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 404 {
		t.Fatalf("status %d, want 404", code)
	}
	if got := ft.statements(); len(got) != 0 {
		t.Fatalf("Trino received statements for a foreign delete: %v", got)
	}
}

func TestCreateCatalog_ForeignUser404_NothingWritten(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	conn, _ := reqIDs(q)
	resp, err := h.CreateCatalog(ctxAs(strangerID, "member"), CreateCatalogRequestObject{ConnectionId: conn, Body: catalogRequest("x", "x")})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 404 {
		t.Fatalf("status %d, want 404", code)
	}
	if len(ft.statements()) != 0 || len(q.upserts) != 0 {
		t.Fatal("a foreign create wrote state")
	}
}

func TestReconcileTrino_AdminOnly(t *testing.T) {
	t.Parallel()
	h, _, _ := newAuthzHandlers(t)
	resp, err := h.ReconcileTrino(ctxAs(ownerID, "member"), ReconcileTrinoRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 403 {
		t.Fatalf("member: %d, want 403", code)
	}
}

func TestConnectionHandlers_Authz(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	id := q.conn.ID.Bytes
	stranger, admin, owner := ctxAs(strangerID, "member"), ctxAs(adminID, "admin"), ctxAs(ownerID, "member")

	name := "renamed"
	cases := []struct {
		name string
		call func(ctx context.Context) int
	}{
		{"get", func(ctx context.Context) int {
			r, err := h.GetCatalogConnection(ctx, GetCatalogConnectionRequestObject{Id: id})
			return codeOf(t, r, err)
		}},
		{"update", func(ctx context.Context) int {
			r, err := h.UpdateCatalogConnection(ctx, UpdateCatalogConnectionRequestObject{Id: id, Body: &UpdateCatalogConnectionRequest{Name: &name}})
			return codeOf(t, r, err)
		}},
		{"test", func(ctx context.Context) int {
			r, err := h.TestCatalogConnection(ctx, TestCatalogConnectionRequestObject{Id: id})
			return codeOf(t, r, err)
		}},
	}
	for _, tc := range cases {
		if got := tc.call(stranger); got != 404 {
			t.Errorf("%s as stranger: %d, want 404", tc.name, got)
		}
	}
	// Owner and global admin get past authz (get/update succeed outright).
	for _, who := range []context.Context{owner, admin} {
		if got := cases[0].call(who); got != 200 {
			t.Errorf("get as owner/admin: %d", got)
		}
	}
}

// TestUpdateCatalogConnection_ReappliesBindings (#664): editing a
// connection's settings applies its managed bindings to the engine again,
// while an edit that leaves the settings alone (a rename) does not.
func TestUpdateCatalogConnection_ReappliesBindings(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	admin := ctxAs(adminID, "admin")
	id := q.conn.ID.Bytes

	name := "renamed"
	if got := codeOf(t, mustUpdate(t, h, admin, id, UpdateCatalogConnectionRequest{Name: &name}), nil); got != 200 {
		t.Fatalf("rename: %d", got)
	}
	if len(ft.statements()) != 0 || len(q.upserts) != 0 {
		t.Fatalf("a rename re-applied the binding: trino %q, registry %v", ft.statements(), q.upserts)
	}

	if got := codeOf(t, mustUpdate(t, h, admin, id, UpdateCatalogConnectionRequest{Config: strMap("realm", "OTHER")}), nil); got != 200 {
		t.Fatalf("config edit: %d", got)
	}
	if !slices.Contains(q.upserts, "wh") {
		t.Errorf("registry upserts = %v, want the catalog re-applied", q.upserts)
	}
	applied := false
	for _, st := range ft.statements() {
		if strings.HasPrefix(st, "CREATE CATALOG") {
			applied = true
		}
	}
	if !applied {
		t.Errorf("trino statements = %q, want a CREATE CATALOG", ft.statements())
	}
	if b, ok := q.current(db.UUID{Bytes: [16]byte{0xB0}, Valid: true}); !ok || b.LifecycleState != "active" {
		t.Errorf("binding = %+v, want active", b)
	}
}

// TestUpdateCatalogConnection_ReappliesAfterClientLeaves (#664): the re-apply
// runs detached from the request, so a client that disconnects once the edit
// is saved does not leave the engine on the old catalog.
func TestUpdateCatalogConnection_ReappliesAfterClientLeaves(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	ctx, cancel := context.WithCancel(ctxAs(adminID, "admin"))
	cancel()

	if got := codeOf(t, mustUpdate(t, h, ctx, q.conn.ID.Bytes, UpdateCatalogConnectionRequest{Config: strMap("realm", "OTHER")}), nil); got != 200 {
		t.Fatalf("config edit: %d", got)
	}
	for _, st := range ft.statements() {
		if strings.HasPrefix(st, "CREATE CATALOG") {
			return
		}
	}
	t.Errorf("trino statements = %q, want a CREATE CATALOG although the request was canceled", ft.statements())
}

func mustUpdate(t *testing.T, h *API, ctx context.Context, id [16]byte, body UpdateCatalogConnectionRequest) UpdateCatalogConnectionResponseObject { //nolint:revive // thelper wants t first
	t.Helper()
	r, err := h.UpdateCatalogConnection(ctx, UpdateCatalogConnectionRequestObject{Id: id, Body: &body})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// visitCode renders a strict response object and returns its HTTP status.
func visitCode(t *testing.T, resp any) int {
	t.Helper()
	rec := httptest.NewRecorder()
	switch r := resp.(type) {
	case interface {
		VisitListCatalogsResponse(http.ResponseWriter) error
	}:
		_ = r.VisitListCatalogsResponse(rec)
	case interface {
		VisitGetCatalogResponse(http.ResponseWriter) error
	}:
		_ = r.VisitGetCatalogResponse(rec)
	case interface {
		VisitUpdateCatalogResponse(http.ResponseWriter) error
	}:
		_ = r.VisitUpdateCatalogResponse(rec)
	case interface {
		VisitSyncCatalogResponse(http.ResponseWriter) error
	}:
		_ = r.VisitSyncCatalogResponse(rec)
	case interface {
		VisitSyncCatalogMetadataResponse(http.ResponseWriter) error
	}:
		_ = r.VisitSyncCatalogMetadataResponse(rec)
	case interface {
		VisitListCatalogMetadataSyncRunsResponse(http.ResponseWriter) error
	}:
		_ = r.VisitListCatalogMetadataSyncRunsResponse(rec)
	case interface {
		VisitDeleteCatalogResponse(http.ResponseWriter) error
	}:
		_ = r.VisitDeleteCatalogResponse(rec)
	case interface {
		VisitCreateCatalogResponse(http.ResponseWriter) error
	}:
		_ = r.VisitCreateCatalogResponse(rec)
	case interface {
		VisitReconcileTrinoResponse(http.ResponseWriter) error
	}:
		_ = r.VisitReconcileTrinoResponse(rec)
	default:
		t.Fatalf("unsupported response type %T", resp)
	}
	return rec.Code
}

func codeOf(t *testing.T, resp any, err error) int {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	switch r := resp.(type) {
	case interface {
		VisitGetCatalogConnectionResponse(http.ResponseWriter) error
	}:
		_ = r.VisitGetCatalogConnectionResponse(rec)
	case interface {
		VisitUpdateCatalogConnectionResponse(http.ResponseWriter) error
	}:
		_ = r.VisitUpdateCatalogConnectionResponse(rec)
	case interface {
		VisitTestCatalogConnectionResponse(http.ResponseWriter) error
	}:
		_ = r.VisitTestCatalogConnectionResponse(rec)
	case interface {
		VisitDeleteCatalogConnectionResponse(http.ResponseWriter) error
	}:
		_ = r.VisitDeleteCatalogConnectionResponse(rec)
	default:
		t.Fatalf("unsupported response type %T", resp)
	}
	return rec.Code
}

// TestSyncCatalog_StuckDDLTimesOut pins #130: a CREATE CATALOG that never
// answers is cut off by the DDL deadline and reported as a sync error instead
// of blocking the request forever.
func TestSyncCatalog_StuckDDLTimesOut(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	h.ddlTimeout = 300 * time.Millisecond
	stuck := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(string(b), "CREATE CATALOG") {
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return
		}
		_, _ = io.WriteString(w, `{"id":"q","stats":{"state":"FINISHED"}}`)
	}))
	defer stuck.Close()
	h.engines, h.binder = trinoBackends(stuck.URL)

	_, cat := reqIDs(q)
	start := time.Now()
	resp, err := h.SyncCatalog(ctxAs(ownerID, "member"), SyncCatalogRequestObject{CatalogId: cat})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("sync took %s; the DDL deadline did not apply", elapsed)
	}
	b, _ := q.current(db.UUID{Bytes: [16]byte{0xB0}, Valid: true})
	if code := visitCode(t, resp); code != 409 || b.LifecycleState != "error" || b.LastErrorMessage == nil {
		t.Fatalf("status %d binding=%+v, want 409 with the timeout on the binding", code, b)
	}
}

func strp(s string) *string { return &s }

// TestBindingErrorsAre422: projection errors the request or the connection
// caused are client errors, including credentials that cannot be opened.
func TestBindingErrorsAre422(t *testing.T) {
	t.Parallel()
	cases := map[error]string{
		fmt.Errorf("x: %w", catalogs.ErrCredentialsUnreadable):                                  "credentials_unreadable",
		fmt.Errorf("x: %w", bindings.ErrReservedName):                                           "reserved_name",
		&bindings.PropertyError{Key: "connection-url", Err: bindings.ErrPropertyNotOverridable}: "property_not_overridable",
	}
	for err, want := range cases {
		if !bindingInvalid(err) || string(bindingUnprocessable(err).Code) != want {
			t.Errorf("%v: %v %q", err, bindingInvalid(err), bindingUnprocessable(err).Code)
		}
	}
	if bindingInvalid(errors.New("network down")) {
		t.Error("a server failure is not a 422")
	}
}

// TestUpdateCatalog_DeletedIsNotRecreated: a deleted catalog's binding is
// disabled; an update is a 409 and nothing reaches Trino (#38).
func TestUpdateCatalog_DeletedIsNotRecreated(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	b, _ := q.current(db.UUID{Bytes: [16]byte{0xB0}, Valid: true})
	b.LifecycleState = "disabled"
	q.track(b)
	conn, cat := reqIDs(q)
	resp, err := h.UpdateCatalog(ctxAs(ownerID, "member"), UpdateCatalogRequestObject{ConnectionId: conn, CatalogId: cat, Body: &UpdateCatalogRequest{Warehouse: strp("wh2")}})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 409 || len(ft.statements()) != 0 {
		t.Fatalf("status %d, trino %v", code, ft.statements())
	}
}

// TestNativeCatalogsAreNotManaged: catalogs that belong to their engine
// answer 422 on every managed-catalog operation.
func TestNativeCatalogsAreNotManaged(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	q.cat.Origin = "native"
	conn, cat := reqIDs(q)
	owner := ctxAs(ownerID, "member")
	u, _ := h.UpdateCatalog(owner, UpdateCatalogRequestObject{ConnectionId: conn, CatalogId: cat, Body: &UpdateCatalogRequest{Warehouse: strp("x")}})
	d, _ := h.DeleteCatalog(owner, DeleteCatalogRequestObject{ConnectionId: conn, CatalogId: cat})
	s, _ := h.SyncCatalog(owner, SyncCatalogRequestObject{CatalogId: cat})
	for name, code := range map[string]int{"update": visitCode(t, u), "delete": visitCode(t, d), "sync": visitCode(t, s)} {
		if code != 422 {
			t.Errorf("%s: %d, want 422", name, code)
		}
	}
	if len(ft.statements()) != 0 {
		t.Errorf("trino = %v", ft.statements())
	}
}

// brokenCatalogList fails the catalog list of a connection.
type brokenCatalogList struct{ *authzFake }

func (brokenCatalogList) ListCatalogsByConnection(context.Context, db.UUID) ([]db.Catalog, error) {
	return nil, errors.New("connection reset")
}

// TestListCatalogs_StoreFailureIsAnError: a failed read is a server error,
// not an empty list the client would take for "no catalogs".
func TestListCatalogs_StoreFailureIsAnError(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	h.queries = brokenCatalogList{q}
	h.access = wsaccess.New(h.queries)
	h.topology = topology.New(h.queries)
	conn, _ := reqIDs(q)
	if _, err := h.ListCatalogs(ctxAs(ownerID, "member"), ListCatalogsRequestObject{ConnectionId: conn}); err == nil {
		t.Fatal("ListCatalogs hid the store failure behind an empty list")
	}
}

// TestCreateCatalog_MultipleOutputsDrivenByType: a Hive Metastore connection
// registers its three catalog outputs in one request, the backend derives the
// connectors from the type, and the hive connector is provisioned last.
func TestCreateCatalog_MultipleOutputsDrivenByType(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	q.conn = db.CatalogConnection{
		ID: q.conn.ID, Name: "hive-src", Type: "hive",
		Url: "", Config: []byte(`{"metastore_uri":"thrift://hms:9083"}`), CreatedBy: q.conn.CreatedBy,
	}
	body := catalogRequest("lake_iceberg", "lake_iceberg", "lake_hive", "lake_hive", "lake_delta", "lake_delta")
	resp, err := h.CreateCatalog(ctxAs(ownerID, "member"), CreateCatalogRequestObject{ConnectionId: q.conn.ID.Bytes, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if code := visitCode(t, resp); code != 201 {
		t.Fatalf("create catalogs: %d", code)
	}
	created := resp.(CreateCatalog201JSONResponse)
	if len(created) != 3 || len(q.createdCatalogs) != 3 {
		t.Fatalf("catalogs = %d (tracked %d), want 3", len(created), len(q.createdCatalogs))
	}
	var order []string
	for _, c := range q.createdCatalogs {
		if c.Connector == nil {
			t.Fatalf("catalog %q has no connector", c.Name)
		}
		order = append(order, *c.Connector)
	}
	if !slices.Equal(order, []string{"iceberg", "delta_lake", "hive"}) {
		t.Fatalf("connector order = %v, want [iceberg delta_lake hive]", order)
	}
}

// TestCreateCatalog_NoTrinoEngine: a deployment without Trino refuses the
// create instead of failing with a server error (#1425).
func TestCreateCatalog_NoTrinoEngine(t *testing.T) {
	t.Parallel()
	h, q, ft := newAuthzHandlers(t)
	q.noTrinoEngine = true
	conn, _ := reqIDs(q)
	body := catalogRequest("wh2", "wh2")
	body.Warehouse = strp("wh2")
	resp, err := h.CreateCatalog(ctxAs(ownerID, "member"), CreateCatalogRequestObject{ConnectionId: conn, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	refused, ok := resp.(CreateCatalog422JSONResponse)
	if !ok {
		t.Fatalf("code = %d, want 422", visitCode(t, resp))
	}
	if refused.Code != ErrorCodeEngineUnsupported {
		t.Fatalf("error code = %q, want %q", refused.Code, ErrorCodeEngineUnsupported)
	}
	if len(q.createdCatalogs) != 0 || len(ft.statements()) != 0 {
		t.Fatal("a refused catalog changed state")
	}
}

func TestCreateCatalog_CatalogConfig(t *testing.T) {
	t.Parallel()
	create := func(t *testing.T, h *API, q *authzFake, values *map[string]string) CreateCatalogResponseObject {
		t.Helper()
		body := catalogRequest("wh2", "wh2")
		body.Warehouse = strp("wh2")
		body.Config = values
		resp, err := h.CreateCatalog(ctxAs(ownerID, "member"), CreateCatalogRequestObject{ConnectionId: q.conn.ID.Bytes, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	t.Run("refused for a type whose catalogs take none", func(t *testing.T) {
		t.Parallel()
		h, q, ft := newAuthzHandlers(t)
		resp := create(t, h, q, &map[string]string{"topics": "orders"})
		if code := visitCode(t, resp); code != 422 {
			t.Fatalf("code = %d, want 422", code)
		}
		if len(q.createdCatalogs) != 0 || len(ft.statements()) != 0 {
			t.Fatal("a refused catalog changed state")
		}
	})

	t.Run("stored and returned", func(t *testing.T) {
		t.Parallel()
		h, q, _ := newAuthzHandlers(t)
		h.connections = withTopicCatalogs(t, connections.KindPolaris)
		resp := create(t, h, q, &map[string]string{"topics": "orders"})
		created, ok := resp.(CreateCatalog201JSONResponse)
		if !ok {
			t.Fatalf("code = %d, want 201", visitCode(t, resp))
		}
		if got := string(q.createdCatalogs[0].Config); got != `{"schema":"default","topics":"orders"}` {
			t.Fatalf("stored config = %s", got)
		}
		if c := created[0].Config; c == nil || (*c)["schema"] != "default" {
			t.Fatalf("response config = %v", c)
		}
	})
}

func TestUpdateCatalog_CatalogConfig(t *testing.T) {
	t.Parallel()
	update := func(t *testing.T, h *API, q *authzFake, body *UpdateCatalogRequest) UpdateCatalogResponseObject {
		t.Helper()
		conn, cat := reqIDs(q)
		resp, err := h.UpdateCatalog(ctxAs(ownerID, "member"), UpdateCatalogRequestObject{ConnectionId: conn, CatalogId: cat, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	t.Run("omitted keeps the stored configuration", func(t *testing.T) {
		t.Parallel()
		h, q, _ := newAuthzHandlers(t)
		h.connections = withTopicCatalogs(t, connections.KindPolaris)
		if code := visitCode(t, update(t, h, q, &UpdateCatalogRequest{Description: strp("d")})); code != 200 {
			t.Fatalf("code = %d", code)
		}
		if len(q.updated) != 1 || q.updated[0].Config != nil {
			t.Fatalf("updates = %+v, want the config left alone", q.updated)
		}
	})

	t.Run("replaced after validation", func(t *testing.T) {
		t.Parallel()
		h, q, _ := newAuthzHandlers(t)
		h.connections = withTopicCatalogs(t, connections.KindPolaris)
		resp := update(t, h, q, &UpdateCatalogRequest{Config: &map[string]string{"topics": "payments", "schema": "events"}})
		ok, isOK := resp.(UpdateCatalog200JSONResponse)
		if !isOK {
			t.Fatalf("code = %d", visitCode(t, resp))
		}
		if got := string(q.updated[0].Config); got != `{"schema":"events","topics":"payments"}` {
			t.Fatalf("stored config = %s", got)
		}
		if c := ok.Config; c == nil || (*c)["topics"] != "payments" {
			t.Fatalf("response config = %v", c)
		}
	})

	t.Run("an invalid configuration changes nothing", func(t *testing.T) {
		t.Parallel()
		h, q, ft := newAuthzHandlers(t)
		h.connections = withTopicCatalogs(t, connections.KindPolaris)
		resp := update(t, h, q, &UpdateCatalogRequest{Config: &map[string]string{"schema": "events"}})
		if code := visitCode(t, resp); code != 422 {
			t.Fatalf("code = %d, want 422", code)
		}
		if len(q.updated) != 0 || len(ft.statements()) != 0 {
			t.Fatal("a refused update changed state")
		}
	})
}

func TestCatalogSpec_Config(t *testing.T) {
	t.Parallel()
	cat := db.Catalog{TrinoCatalogName: strp("events"), Config: []byte(`{"topics":"orders"}`)}
	spec, err := catalogSpec(cat)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Config["topics"] != "orders" {
		t.Fatalf("spec config = %v", spec.Config)
	}
	cat.Config = []byte(`{"topics":["orders"]}`)
	if _, err := catalogSpec(cat); !errors.Is(err, bindings.ErrInvalid) {
		t.Fatalf("a malformed stored config: err = %v, want bindings.ErrInvalid", err)
	}
}
