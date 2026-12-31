package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/catalogs/conns"
	"github.com/maltzsama/baleia/internal/catalogs/topology"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	wsaccess "github.com/maltzsama/baleia/internal/workspaces/access"
)

// fakeEngineProvider is a direct-engine provider whose metadata reader lists
// a fixed set of catalogs.
type fakeEngineProvider struct {
	kind     connections.Kind
	roles    []connections.Role
	catalogs []string
	pingErr  error
}

func (f *fakeEngineProvider) Kind() connections.Kind     { return f.kind }
func (f *fakeEngineProvider) Label() string              { return string(f.kind) }
func (f *fakeEngineProvider) Family() connections.Family { return connections.FamilyDatabase }
func (f *fakeEngineProvider) Meta() connections.TypeMeta { return connections.TypeMeta{} }
func (f *fakeEngineProvider) Roles() []connections.Role  { return f.roles }
func (f *fakeEngineProvider) ConfigSchema() []connections.Field {
	return []connections.Field{{Key: "url", Type: connections.FieldText}, {Key: "database", Type: connections.FieldText}}
}
func (f *fakeEngineProvider) Validate(c connections.Config) (connections.Config, error) {
	return c, nil
}
func (f *fakeEngineProvider) EngineKind() string                             { return string(f.kind) }
func (f *fakeEngineProvider) Ping(context.Context, connections.Config) error { return f.pingErr }
func (f *fakeEngineProvider) Status() connections.Status {
	return connections.Status{State: connections.StateSupported}
}
func (f *fakeEngineProvider) OpenMetadata(context.Context, connections.Config) (connections.MetadataReader, error) {
	return fakeReader{names: f.catalogs}, nil
}

type fakeReader struct{ names []string }

func (r fakeReader) ListCatalogs(context.Context) ([]connections.CatalogRef, error) {
	out := []connections.CatalogRef{}
	for _, n := range r.names {
		out = append(out, connections.CatalogRef{Name: n})
	}
	return out, nil
}
func (fakeReader) ListNamespaces(context.Context, string, connections.Namespace) ([]connections.Namespace, error) {
	return nil, nil
}
func (fakeReader) ListTables(context.Context, string, connections.Namespace, string) ([]connections.TableRef, string, error) {
	return nil, "", nil
}
func (fakeReader) LoadTable(context.Context, connections.TableRef) (*connections.TableMeta, error) {
	return nil, nil
}
func (fakeReader) Close() error { return nil }

type engineQuerier struct {
	db.Querier
	conn       db.CatalogConnection
	engine     db.Engine
	blockers   db.CountEngineBlockersRow
	created    []db.CreateEngineParams
	natives    []db.UpsertNativeCatalogParams
	bindings   []db.UpsertNativeBindingParams
	updated    []db.UpdateEngineParams
	deletedNat int
	deletedEng int
}

func (q *engineQuerier) GetCatalogConnectionByID(context.Context, db.UUID) (db.CatalogConnection, error) {
	return q.conn, nil
}
func (q *engineQuerier) GetEngineByID(_ context.Context, id db.UUID) (db.Engine, error) {
	if !q.engine.ID.Valid || q.engine.ID != id {
		return db.Engine{}, db.ErrNoRows
	}
	return q.engine, nil
}
func (q *engineQuerier) CreateEngine(_ context.Context, p db.CreateEngineParams) (db.Engine, error) {
	q.created = append(q.created, p)
	return db.Engine{ID: db.UUID{Bytes: [16]byte{0xE1}, Valid: true}, Name: p.Name, Kind: p.Kind, Class: p.Class, ConnectionID: p.ConnectionID, IdentityMode: p.IdentityMode, Enabled: true}, nil
}
func (q *engineQuerier) UpsertNativeCatalog(_ context.Context, p db.UpsertNativeCatalogParams) (db.Catalog, error) {
	q.natives = append(q.natives, p)
	return db.Catalog{ID: db.UUID{Bytes: [16]byte{byte(len(q.natives))}, Valid: true}, ConnectionID: p.ConnectionID, Name: p.Name, Origin: "native"}, nil
}
func (q *engineQuerier) UpsertNativeBinding(_ context.Context, p db.UpsertNativeBindingParams) (db.CatalogBinding, error) {
	q.bindings = append(q.bindings, p)
	return db.CatalogBinding{}, nil
}
func (q *engineQuerier) CountEngineBlockers(context.Context, db.UUID) (db.CountEngineBlockersRow, error) {
	return q.blockers, nil
}
func (q *engineQuerier) UpdateEngine(_ context.Context, p db.UpdateEngineParams) (db.Engine, error) {
	q.updated = append(q.updated, p)
	e := q.engine
	e.ID = p.ID
	if p.Enabled != nil {
		e.Enabled = *p.Enabled
	}
	if p.DataPolicies != nil {
		e.DataPolicies = *p.DataPolicies
	}
	if p.CostRoutingEnabled != nil {
		e.CostRoutingEnabled = *p.CostRoutingEnabled
	}
	if p.ClearCostThreshold != nil && *p.ClearCostThreshold {
		e.CostThresholdBytes = nil
	} else if p.CostThresholdBytes != nil {
		e.CostThresholdBytes = p.CostThresholdBytes
	}
	return e, nil
}
func (q *engineQuerier) DeleteNativeCatalogsOfEngine(context.Context, db.UUID) error {
	q.deletedNat++
	return nil
}
func (q *engineQuerier) DeleteEngine(context.Context, db.UUID) error {
	q.deletedEng++
	return nil
}

func engineHandlers(t *testing.T, q *engineQuerier, providers ...connections.Provider) *API {
	t.Helper()
	reg, err := connections.NewRegistry(providers...)
	if err != nil {
		t.Fatal(err)
	}
	return testAPI(handlerFields{dialects: dialect.NewRegistry(), queries: q, tx: directTx{q: q}, connections: reg, catalogCache: NewTTLStore[[]workspaceCatalogEntry](time.Minute)})
}

func ownedConnection(t *testing.T, typ string, owner string) db.CatalogConnection {
	return db.CatalogConnection{
		ID: db.UUID{Bytes: [16]byte{0xC1}, Valid: true}, Name: "warehouse-db", Type: typ,
		Config: []byte(`{"database":"sales"}`), CreatedBy: ownerUUID(t, owner),
	}
}

func TestNativeCatalogNames_PerKind(t *testing.T) {
	t.Parallel()
	cases := map[connections.Kind]string{
		connections.KindPostgreSQL: "sales",        // the configured database
		connections.KindMySQL:      "warehouse-db", // one catalog named after the connection
	}
	for kind, want := range cases {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			p := &fakeEngineProvider{kind: kind, roles: []connections.Role{connections.RoleDirect}, catalogs: []string{"ignored"}}
			cfg := connections.Config{Values: map[string]string{"database": "sales"}}
			got, err := catalogs.NativeNames(context.Background(), p, cfg, "warehouse-db")
			if err != nil || len(got) != 1 || got[0] != want {
				t.Fatalf("native catalogs = %v, %v, want %q", got, err, want)
			}
		})
	}
}

func engineFixture(t *testing.T, owner string) *engineQuerier {
	conn := ownedConnection(t, "clickhouse", owner)
	return &engineQuerier{conn: conn, engine: db.Engine{ID: db.UUID{Bytes: [16]byte{0xE1}, Valid: true}, Name: "ch", ConnectionID: conn.ID}}
}

func deleteEngine(t *testing.T, h *API) *httptest.ResponseRecorder {
	t.Helper()
	resp, err := h.DeleteEngine(testContext(), DeleteEngineRequestObject{Id: [16]byte{0xE1}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitDeleteEngineResponse(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestDeleteEngineWithBindings409(t *testing.T) {
	t.Parallel()
	for name, blockers := range map[string]db.CountEngineBlockersRow{
		"managed bindings":   {ManagedBindings: 1},
		"running executions": {RunningExecutions: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := engineFixture(t, testUserID)
			q.blockers = blockers
			rec := deleteEngine(t, engineHandlers(t, q))
			if rec.Code != 409 || !strings.Contains(rec.Body.String(), "engine_in_use") {
				t.Fatalf("response = %d %s", rec.Code, rec.Body)
			}
			if q.deletedEng != 0 {
				t.Fatal("engine deleted")
			}
		})
	}
}

func TestDeleteEngine_RemovesNativeCatalogs(t *testing.T) {
	t.Parallel()
	q := engineFixture(t, testUserID)
	if rec := deleteEngine(t, engineHandlers(t, q)); rec.Code != 204 {
		t.Fatalf("response = %d %s", rec.Code, rec.Body)
	}
	if q.deletedNat != 1 || q.deletedEng != 1 {
		t.Fatalf("deleted natives=%d engine=%d", q.deletedNat, q.deletedEng)
	}
}

func TestEngineAccess(t *testing.T) {
	t.Parallel()
	stranger := "00000000-0000-0000-0000-00000000beef"

	t.Run("a stranger gets 404", func(t *testing.T) {
		t.Parallel()
		q := engineFixture(t, stranger)
		resp, err := engineHandlers(t, q).GetEngine(testContext(), GetEngineRequestObject{Id: [16]byte{0xE1}})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := resp.(GetEngine404JSONResponse); !ok {
			t.Fatalf("response = %T", resp)
		}
	})

	t.Run("a member is not on the admin plane", func(t *testing.T) {
		t.Parallel()
		q := engineFixture(t, stranger)
		h := engineHandlers(t, q)
		resp, err := h.GetEngine(testContext(), GetEngineRequestObject{Id: [16]byte{0xE1}})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := resp.(GetEngine404JSONResponse); !ok {
			t.Fatalf("get = %T, want 404", resp)
		}
		if rec := deleteEngine(t, h); rec.Code != 404 {
			t.Fatalf("delete = %d %s, want 404", rec.Code, rec.Body)
		}
		if q.deletedEng != 0 {
			t.Fatal("a non-owner deleted the engine")
		}
	})
}

func TestNativeCatalogsReaderError(t *testing.T) {
	t.Parallel()
	p := &fakeEngineProvider{kind: "clickhouse", roles: []connections.Role{connections.RoleDirect}}
	bad := &errReaderProvider{fakeEngineProvider: p}
	_, err := catalogs.NativeNames(context.Background(), bad, connections.Config{}, "")
	if !errors.Is(err, errReader) {
		t.Fatalf("err = %v", err)
	}
}

var errReader = errors.New("reader down")

type errReaderProvider struct{ *fakeEngineProvider }

func (p *errReaderProvider) OpenMetadata(context.Context, connections.Config) (connections.MetadataReader, error) {
	return nil, errReader
}

type deleteConnQuerier struct {
	db.Querier
	conn db.CatalogConnection
	err  error
}

func (q *deleteConnQuerier) GetCatalogConnectionByID(context.Context, db.UUID) (db.CatalogConnection, error) {
	return q.conn, nil
}
func (q *deleteConnQuerier) DeleteCatalogConnection(context.Context, db.UUID) error { return q.err }
func (q *deleteConnQuerier) CatalogConnectionBacksEngine(context.Context, db.UUID) (bool, error) {
	return true, nil
}

// TestDeleteConnectionBackingEngine409: engines reference their connection
// ON DELETE RESTRICT, which Postgres reports as 23001.
func TestDeleteConnectionBackingEngine409(t *testing.T) {
	t.Parallel()
	q := &deleteConnQuerier{
		conn: ownedConnection(t, "postgresql", testUserID),
		err:  &db.PGError{Code: "23001", ConstraintName: "fk_engines_connection"},
	}
	h := engineHandlers(t, nil)
	h.queries = q
	h.access = wsaccess.New(h.queries)
	h.topology = topology.New(h.queries)
	h.conns = conns.New(q)
	resp, err := h.DeleteCatalogConnection(testContext(), DeleteCatalogConnectionRequestObject{Id: [16]byte{0xC1}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitDeleteCatalogConnectionResponse(rec); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "connection_in_use") {
		t.Fatalf("response = %d %s", rec.Code, rec.Body)
	}
}

// The describeEngine reads: these fakes have no catalog bound to the engine.
func (q *engineQuerier) ListBindingsByEngine(context.Context, db.UUID) ([]db.CatalogBinding, error) {
	return nil, nil
}

func (q *deleteConnQuerier) ListBindingsByEngine(context.Context, db.UUID) ([]db.CatalogBinding, error) {
	return nil, nil
}

func updateEngine(t *testing.T, h *API, body *UpdateEngineRequest) *httptest.ResponseRecorder {
	t.Helper()
	resp, err := h.UpdateEngine(testContext(), UpdateEngineRequestObject{Id: [16]byte{0xE1}, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitUpdateEngineResponse(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// TestUpdateEngine_CostRouting: the PATCH applies enabled and the cost settings
// in one write, can clear the threshold, and refuses an invalid threshold
// before writing (#591).
func TestUpdateEngine_CostRouting(t *testing.T) {
	t.Parallel()
	q := engineFixture(t, testUserID)
	h := engineHandlers(t, q)

	if rec := updateEngine(t, h, &UpdateEngineRequest{
		CostRoutingEnabled: ptr(true),
		CostThresholdBytes: ptr(int64(1000)),
	}); rec.Code != 200 {
		t.Fatalf("update = %d %s", rec.Code, rec.Body)
	}
	if len(q.updated) != 1 || q.updated[0].CostThresholdBytes == nil || *q.updated[0].CostThresholdBytes != 1000 {
		t.Fatalf("update params = %+v", q.updated)
	}

	q.updated = nil
	if rec := updateEngine(t, h, &UpdateEngineRequest{ClearCostThreshold: ptr(true)}); rec.Code != 200 {
		t.Fatalf("clear = %d %s", rec.Code, rec.Body)
	}
	if len(q.updated) != 1 || q.updated[0].ClearCostThreshold == nil || !*q.updated[0].ClearCostThreshold {
		t.Fatalf("clear params = %+v", q.updated)
	}

	// A refused request writes nothing, not even `enabled` (#591).
	q.updated = nil
	if rec := updateEngine(t, h, &UpdateEngineRequest{Enabled: ptr(true), CostThresholdBytes: ptr(int64(0))}); rec.Code != 422 {
		t.Fatalf("invalid threshold = %d %s", rec.Code, rec.Body)
	}
	if len(q.updated) != 0 {
		t.Fatal("a refused request wrote to the engine")
	}
	if rec := updateEngine(t, h, &UpdateEngineRequest{CostThresholdBytes: ptr(int64(1)), ClearCostThreshold: ptr(true)}); rec.Code != 422 {
		t.Fatalf("ambiguous = %d %s", rec.Code, rec.Body)
	}
}

// fakePolicyGuard answers the data policy checks with fixed values.
type fakePolicyGuard struct{ catalog, engine bool }

func (g fakePolicyGuard) CatalogHasPolicies(context.Context, uuid.UUID) (bool, error) {
	return g.catalog, nil
}

func (g fakePolicyGuard) EngineServesPoliciedCatalogs(context.Context, uuid.UUID) (bool, error) {
	return g.engine, nil
}

func (g fakePolicyGuard) PolicyWithheld(context.Context) func(uuid.UUID) bool {
	return func(uuid.UUID) bool { return g.catalog }
}

func (g fakePolicyGuard) PoliciedWithheld(context.Context) func(uuid.UUID) bool {
	return func(uuid.UUID) bool { return g.catalog }
}

// TestUpdateEngine_DataPolicies: the flag is stored and returned, and it
// cannot be turned off while the engine serves a catalog with data policies
// (ADR 0028).
func TestUpdateEngine_DataPolicies(t *testing.T) {
	t.Parallel()
	q := engineFixture(t, testUserID)
	h := engineHandlers(t, q)

	rec := updateEngine(t, h, &UpdateEngineRequest{DataPolicies: ptr(true)})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"data_policies":true`) {
		t.Fatalf("turn on = %d %s", rec.Code, rec.Body)
	}
	if len(q.updated) != 1 || q.updated[0].DataPolicies == nil || !*q.updated[0].DataPolicies {
		t.Fatalf("turn on params = %+v", q.updated)
	}

	q.updated = nil
	h.dataPolicies = fakePolicyGuard{engine: true}
	rec = updateEngine(t, h, &UpdateEngineRequest{Enabled: ptr(true), DataPolicies: ptr(false)})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "data_policies_unenforced") {
		t.Fatalf("turn off while serving policies = %d %s", rec.Code, rec.Body)
	}
	if len(q.updated) != 0 {
		t.Fatal("a refused request wrote to the engine")
	}
	if rec := updateEngine(t, h, &UpdateEngineRequest{DataPolicies: ptr(true)}); rec.Code != 200 {
		t.Fatalf("keeping it on while serving policies = %d %s", rec.Code, rec.Body)
	}

	h.dataPolicies = fakePolicyGuard{}
	if rec := updateEngine(t, h, &UpdateEngineRequest{DataPolicies: ptr(false)}); rec.Code != 200 {
		t.Fatalf("turn off = %d %s", rec.Code, rec.Body)
	}
}

func (q *engineQuerier) LockEngineForUpdate(_ context.Context, id db.UUID) (db.Engine, error) {
	e := q.engine
	e.ID = id
	return e, nil
}
