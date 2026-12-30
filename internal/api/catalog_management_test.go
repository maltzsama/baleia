package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// registeredCatalog registers the catalog "sales" on a new Polaris connection.
func (f *registrationFixture) registeredCatalog(t *testing.T) (conn, id openapi_types.UUID) {
	t.Helper()
	resp, err := f.createConnection(t, polarisBody("lake", `{"catalogs":[{"name":"sales"}],"warehouse":"wh"}`))
	got, ok := resp.(CreateCatalogConnection201JSONResponse)
	if err != nil || !ok {
		t.Fatalf("response = %#v, %v", resp, err)
	}
	return got.Id, *got.Catalogs[0].Id
}

func (f *registrationFixture) update(t *testing.T, conn, id openapi_types.UUID, body string) UpdateCatalogResponseObject {
	t.Helper()
	resp, err := f.h.UpdateCatalog(f.admin, UpdateCatalogRequestObject{ConnectionId: conn, CatalogId: id, Body: request[UpdateCatalogRequest](t, body)})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// listed is what the workspace's legacy catalog list names.
func (f *registrationFixture) listed(t *testing.T) []string {
	t.Helper()
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", f.ws.String())
	req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(f.admin, chi.RouteCtxKey, rc))
	rec := httptest.NewRecorder()
	f.h.ListWorkspaceCatalogs(rec, req)
	var entries []workspaceCatalogEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.CatalogName)
	}
	return names
}

func (f *registrationFixture) grant(t *testing.T, id openapi_types.UUID) {
	t.Helper()
	resp, err := f.h.GrantCatalogAccess(f.admin, GrantCatalogAccessRequestObject{Id: f.ws, Body: &GrantCatalogAccessJSONRequestBody{CatalogId: id}})
	got, ok := resp.(GrantCatalogAccess201JSONResponse)
	if err != nil || !ok || *got.CatalogName != "sales" {
		t.Fatalf("grant = %#v, %v", resp, err)
	}
}

// seedTable stores what a metadata sync of catalog id would, one table.
func (f *registrationFixture) seedTable(t *testing.T, id openapi_types.UUID) openapi_types.UUID {
	t.Helper()
	ctx := context.Background()
	catalog := db.UUID{Bytes: id, Valid: true}
	ns := []string{"shop"}
	if err := f.q.UpsertMetadataNamespace(ctx, db.UpsertMetadataNamespaceParams{CatalogID: catalog, Namespace: ns}); err != nil {
		t.Fatal(err)
	}
	table, err := f.q.UpsertMetadataTable(ctx, db.UpsertMetadataTableParams{
		CatalogID: catalog, Namespace: ns, Name: "orders", Kind: "table", Fingerprint: "fp", Properties: []byte(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return openapi_types.UUID(table.ID.Bytes)
}

func TestManageCatalog(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, false)
	conn, id := f.registeredCatalog(t)
	f.grant(t, id)
	table := f.seedTable(t, id)
	if got := f.listed(t); !slices.Equal(got, []string{"sales"}) {
		t.Errorf("listed = %v", got)
	}

	catalogs, err := f.h.ListMetadataCatalogs(f.admin, ListMetadataCatalogsRequestObject{Id: f.ws})
	if got, ok := catalogs.(ListMetadataCatalogs200JSONResponse); err != nil || !ok || len(got) != 1 || got[0].Name != "sales" || len(got[0].Bindings) != 0 {
		t.Errorf("catalogs = %#v, %v", catalogs, err)
	}
	namespaces, err := f.h.ListMetadataNamespaces(f.admin, ListMetadataNamespacesRequestObject{Id: f.ws, CatalogId: id})
	if got, ok := namespaces.(ListMetadataNamespaces200JSONResponse); err != nil || !ok || len(got.Items) != 1 {
		t.Errorf("namespaces = %#v, %v", namespaces, err)
	}
	tables, err := f.h.ListMetadataTables(f.admin, ListMetadataTablesRequestObject{Id: f.ws, CatalogId: id, Params: ListMetadataTablesParams{Ns: &[]string{"shop"}}})
	if got, ok := tables.(ListMetadataTables200JSONResponse); err != nil || !ok || len(got.Items) != 1 {
		t.Errorf("tables = %#v, %v", tables, err)
	}
	detail, err := f.h.GetMetadataTable(f.admin, GetMetadataTableRequestObject{Id: f.ws, TableId: table})
	if got, ok := detail.(GetMetadataTable200JSONResponse); err != nil || !ok || got.BindingId != nil || got.QualifiedName != nil || got.PreviewSql != nil {
		t.Errorf("table = %#v, %v", detail, err)
	}
	found, err := f.h.SearchMetadata(f.admin, SearchMetadataRequestObject{Id: f.ws, Params: SearchMetadataParams{Q: "orders"}})
	if got, ok := found.(SearchMetadata200JSONResponse); err != nil || !ok || len(got) != 1 || got[0].TableId != table {
		t.Errorf("search = %#v, %v", found, err)
	}
	if targets, err := f.q.ListWorkspaceTargets(context.Background(), db.UUID{Bytes: f.ws, Valid: true}); err != nil || len(targets) != 0 {
		t.Errorf("query targets = %v, %v", targets, err)
	}

	// The whole form, with the stored connector and empty Trino fields.
	f.temporal.startedID = ""
	stillCached := f.cached()
	resp := f.update(t, conn, id, `{"name":"Sales","description":"d","connector":"iceberg","trino_catalog_name":"","extra_props":{}}`)
	if got, ok := resp.(UpdateCatalog200JSONResponse); !ok || *got.Name != "Sales" || *got.Description != "d" || got.TrinoCatalogName != nil {
		t.Fatalf("rename = %#v", resp)
	}
	if stillCached() || f.temporal.startedID != "metadata-sync-"+id.String() || !slices.Contains(f.audit.actions(), audit.CatalogUpdate) {
		t.Errorf("cached = %v, workflow = %q, audit = %v", stillCached(), f.temporal.startedID, f.audit.actions())
	}
	resp = f.update(t, conn, id, `{"warehouse":"wh2"}`)
	if got, ok := resp.(UpdateCatalog200JSONResponse); !ok || *got.Warehouse != "wh2" || *got.Name != "Sales" || *got.Description != "d" {
		t.Fatalf("warehouse = %#v", resp)
	}
	var row model.Catalog
	if err := f.gdb.First(&row, "id = ?", id.String()).Error; err != nil || *row.SourceRef != "wh2" {
		t.Errorf("source_ref = %v, %v; the metadata sync reads it", row.SourceRef, err)
	}
	for field, body := range map[string]string{
		"trino_catalog_name": `{"trino_catalog_name":"sales"}`,
		"connector":          `{"connector":"hive"}`,
		"extra_props":        `{"extra_props":{"a":"b"}}`,
		"config.a":           `{"config":{"a":"b"}}`,
	} {
		checkRefused(t, f.update(t, conn, id, body).VisitUpdateCatalogResponse, http.StatusUnprocessableEntity, field)
	}

	synced, err := f.h.SyncCatalog(f.admin, SyncCatalogRequestObject{CatalogId: id})
	if got, ok := synced.(SyncCatalog422JSONResponse); err != nil || !ok || got.Code != ErrorCodeNotSupported {
		t.Errorf("sync = %#v, %v", synced, err)
	}
	impact, err := f.h.GetCatalogImpact(f.admin, GetCatalogImpactRequestObject{CatalogId: id})
	if got, ok := impact.(GetCatalogImpact200JSONResponse); err != nil || !ok || got.Grants != 1 || got.Bindings != 0 {
		t.Errorf("impact = %#v, %v", impact, err)
	}

	if _, err := f.h.RevokeCatalogAccess(f.admin, RevokeCatalogAccessRequestObject{Id: f.ws, CatalogId: id}); err != nil {
		t.Fatal(err)
	}
	if got := f.listed(t); len(got) != 0 {
		t.Errorf("listed after revoke = %v", got)
	}
	deleted, err := f.h.DeleteCatalog(f.admin, DeleteCatalogRequestObject{ConnectionId: conn, CatalogId: id})
	if _, ok := deleted.(DeleteCatalog204Response); err != nil || !ok {
		t.Fatalf("delete = %#v, %v", deleted, err)
	}
	if err := f.gdb.First(&row, "id = ?", id.String()).Error; err != nil || row.Enabled {
		t.Errorf("enabled = %v, %v after delete", row.Enabled, err)
	}
	gone, err := f.h.DeleteCatalogConnection(f.admin, DeleteCatalogConnectionRequestObject{Id: conn})
	if _, ok := gone.(DeleteCatalogConnection204Response); err != nil || !ok {
		t.Fatalf("delete connection = %#v, %v", gone, err)
	}
	if n := f.rows(t, &model.Catalog{}); n != 0 {
		t.Errorf("catalogs = %d after removing the connection", n)
	}
}

func TestManageBoundCatalog(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, true)
	trino := newFakeTrino(t)
	_, f.h.binder = trinoBackends(trino.srv.URL)
	f.h.binder = f.h.binder.WithStore(f.q)
	conn, id := f.registeredCatalog(t)
	var engine model.Engine
	if err := f.gdb.First(&engine).Error; err != nil {
		t.Fatal(err)
	}
	bind := func() openapi_types.UUID {
		t.Helper()
		resp, err := f.h.CreateCatalogBinding(f.admin, CreateCatalogBindingRequestObject{Id: id, Body: request[CreateBindingRequest](t,
			`{"engine_id":"`+string(engine.ID)+`","engine_catalog_name":"sales_sqe"}`)})
		got, ok := resp.(CreateCatalogBinding201JSONResponse)
		if err != nil || !ok {
			t.Fatalf("bind = %#v, %v", resp, err)
		}
		return got.Id
	}
	remove := func() DeleteCatalogResponseObject {
		t.Helper()
		resp, err := f.h.DeleteCatalog(f.admin, DeleteCatalogRequestObject{ConnectionId: conn, CatalogId: id})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	binding := bind()
	var row model.Catalog
	if err := f.gdb.First(&row, "id = ?", id.String()).Error; err != nil || row.TrinoCatalogName != nil || row.ClusterID != nil {
		t.Fatalf("binding filled the Trino columns: %v, %v, %v", row.TrinoCatalogName, row.ClusterID, err)
	}

	projected, err := f.h.GetCatalogBindingProjection(f.admin, GetCatalogBindingProjectionRequestObject{Id: binding})
	if _, ok := projected.(GetCatalogBindingProjection200JSONResponse); err != nil || !ok {
		t.Errorf("projection = %#v, %v", projected, err)
	}
	conflict, ok := f.update(t, conn, id, `{"warehouse":"wh2"}`).(UpdateCatalog409JSONResponse)
	if !ok || conflict.Code != ErrorCodeCatalogInUse {
		t.Errorf("warehouse of a bound catalog = %#v", conflict)
	}
	if got, ok := f.update(t, conn, id, `{"name":"Sales","warehouse":"wh","config":{}}`).(UpdateCatalog200JSONResponse); !ok || *got.Name != "Sales" {
		t.Errorf("rename of a bound catalog = %#v", got)
	}

	// A catalog with a Trino name sorts first, whatever the display names.
	created, err := f.createCatalog(t, conn, `{"catalogs":[{"name":"zeta","trino_catalog_name":"zeta"}],"warehouse":"wh3"}`)
	named, ok := created.(CreateCatalog201JSONResponse)
	if err != nil || !ok {
		t.Fatalf("create with a Trino name = %#v, %v", created, err)
	}
	for _, c := range []openapi_types.UUID{id, *named[0].Id} {
		if _, err := f.h.GrantCatalogAccess(f.admin, GrantCatalogAccessRequestObject{Id: f.ws, Body: &GrantCatalogAccessJSONRequestBody{CatalogId: c}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.listed(t); !slices.Equal(got, []string{"zeta", "Sales"}) {
		t.Errorf("listed = %v", got)
	}

	removed, err := f.h.DeleteCatalogBinding(f.admin, DeleteCatalogBindingRequestObject{Id: binding})
	if _, ok := removed.(DeleteCatalogBinding204Response); err != nil || !ok {
		t.Fatalf("unbind = %#v, %v", removed, err)
	}
	if err := f.gdb.First(&row, "id = ?", id.String()).Error; err != nil || !row.Enabled {
		t.Errorf("enabled = %v, %v after unbinding", row.Enabled, err)
	}

	bind()
	setState := func(state string) {
		t.Helper()
		if err := f.gdb.Model(&model.CatalogBinding{}).Where("catalog_id = ?", id.String()).Update("lifecycle_state", state).Error; err != nil {
			t.Fatal(err)
		}
	}
	setState("updating")
	if busy, ok := remove().(DeleteCatalog409JSONResponse); !ok || busy.Code != ErrorCodeBindingBusy {
		t.Errorf("delete with a busy binding = %#v", busy)
	}
	setState("active")
	if _, ok := remove().(DeleteCatalog204Response); !ok {
		t.Fatal("delete refused")
	}
	var b model.CatalogBinding
	if err := f.gdb.First(&b, "catalog_id = ?", id.String()).Error; err != nil || b.Enabled || b.LifecycleState != "disabled" {
		t.Errorf("binding = enabled %v, %s, %v; want deprovisioned", b.Enabled, b.LifecycleState, err)
	}
	if !slices.ContainsFunc(trino.sqls, func(s string) bool { return strings.HasPrefix(s, "DROP CATALOG") && strings.Contains(s, "sales_sqe") }) {
		t.Errorf("statements = %v", trino.sqls)
	}
}

// interleavedTx runs before between a handler's reads and its transaction.
type interleavedTx struct {
	storeTx
	before func()
}

func (x interleavedTx) InTx(ctx context.Context, fn func(q db.Querier) error) error {
	x.before()
	return x.storeTx.InTx(ctx, fn)
}

// TestUpdateCatalog_Overlapping: a change of the name keeps the warehouse and
// description another request has just stored.
func TestUpdateCatalog_Overlapping(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, false)
	conn, id := f.registeredCatalog(t)
	f.h.tx = interleavedTx{storeTx{db: f.gdb}, func() {
		f.h.tx = storeTx{db: f.gdb}
		if resp, ok := f.update(t, conn, id, `{"warehouse":"wh2","description":"d"}`).(UpdateCatalog200JSONResponse); !ok {
			t.Errorf("the other request = %#v", resp)
		}
	}}
	got, ok := f.update(t, conn, id, `{"name":"Sales"}`).(UpdateCatalog200JSONResponse)
	if !ok || *got.Name != "Sales" || *got.Warehouse != "wh2" || got.Description == nil || *got.Description != "d" {
		t.Errorf("catalog = %#v", got)
	}
}

// TestCreateBinding_Overlapping: a catalog that changes while it is being bound
// is not bound with its old definition.
func TestCreateBinding_Overlapping(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, true)
	trino := newFakeTrino(t)
	_, f.h.binder = trinoBackends(trino.srv.URL)
	f.h.binder = f.h.binder.WithStore(f.q)
	conn, id := f.registeredCatalog(t)
	var engine model.Engine
	if err := f.gdb.First(&engine).Error; err != nil {
		t.Fatal(err)
	}
	bind := func() CreateCatalogBindingResponseObject {
		t.Helper()
		resp, err := f.h.CreateCatalogBinding(f.admin, CreateCatalogBindingRequestObject{Id: id, Body: request[CreateBindingRequest](t,
			`{"engine_id":"`+string(engine.ID)+`","engine_catalog_name":"sales"}`)})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	f.h.tx = interleavedTx{storeTx{db: f.gdb}, func() {
		f.h.tx = storeTx{db: f.gdb}
		if resp, ok := f.update(t, conn, id, `{"warehouse":"wh2"}`).(UpdateCatalog200JSONResponse); !ok {
			t.Errorf("the other request = %#v", resp)
		}
	}}
	if got, ok := bind().(CreateCatalogBinding409JSONResponse); !ok || got.Code != ErrorCodeConcurrentChange || f.rows(t, &model.CatalogBinding{}) != 0 {
		t.Errorf("bind during an edit = %#v", got)
	}
	if got, ok := bind().(CreateCatalogBinding201JSONResponse); !ok {
		t.Errorf("bind again = %#v", got)
	}
}

// TestListWorkspaceCatalogs_SameName: names are unique per connection, so the
// list keeps two catalogs that share one.
func TestListWorkspaceCatalogs_SameName(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, false)
	for _, conn := range []string{"lake", "lake2"} {
		resp, err := f.createConnection(t, polarisBody(conn, `{"catalogs":[{"name":"sales"}],"warehouse":"`+conn+`"}`))
		got, ok := resp.(CreateCatalogConnection201JSONResponse)
		if err != nil || !ok {
			t.Fatalf("response = %#v, %v", resp, err)
		}
		f.grant(t, *got.Catalogs[0].Id)
	}
	if got := f.listed(t); !slices.Equal(got, []string{"sales", "sales"}) {
		t.Errorf("listed = %v", got)
	}
}
