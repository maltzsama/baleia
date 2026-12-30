package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	bindtrino "github.com/maltzsama/baleia/internal/bindings/trino"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"
)

type registrationFixture struct {
	h        *API
	gdb      *gorm.DB
	q        *repo.Repo
	audit    *auditLog
	temporal *fakeTemporalClient
	admin    context.Context
	owner    db.UUID
	ws       uuid.UUID
}

// newRegistrationFixture is a store with no Trino engine, unless keepTrino leaves
// the seeded one.
func newRegistrationFixture(t *testing.T, keepTrino bool) *registrationFixture {
	t.Helper()
	ctx := context.Background()
	gdb := testdb.New(t)
	if !keepTrino {
		for _, seeded := range []any{&model.TrinoCluster{}, &model.Engine{}} {
			if err := gdb.Where("1 = 1").Delete(seeded).Error; err != nil {
				t.Fatalf("delete %T: %v", seeded, err)
			}
		}
	}
	d, err := connections.NewDialer(connections.DialerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := providers.New(d, providers.Options{})
	if err != nil {
		t.Fatal(err)
	}
	q := repo.New(gdb)
	password := "x"
	user, err := q.CreateUser(ctx, db.CreateUserParams{Name: "a", Email: "a@lake.test", PasswordHash: &password, Role: "admin", AuthProvider: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := q.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "lake", Type: "personal", OwnerUserID: user.ID})
	if err != nil {
		t.Fatal(err)
	}
	f := &registrationFixture{
		gdb: gdb, q: q, audit: &auditLog{}, temporal: &fakeTemporalClient{},
		admin: ctxAs(user.ID.String(), "admin"), owner: user.ID, ws: ws.ID.Bytes,
	}
	f.h = testAPI(handlerFields{
		store: gdb, tx: storeTx{db: gdb}, keyring: testKeyring(t), connections: reg, audit: f.audit,
		temporalClient: f.temporal, catalogCache: NewTTLStore[[]workspaceCatalogEntry](time.Minute),
	})
	return f
}

func (f *registrationFixture) connection(t *testing.T, kind string) openapi_types.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := f.q.CreateCatalogConnection(context.Background(), db.CreateCatalogConnectionParams{
		ID: db.UUID{Bytes: id, Valid: true}, Name: kind + " source", Type: kind, Url: "http://source.test", Config: []byte(`{}`), CreatedBy: f.owner,
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *registrationFixture) rows(t *testing.T, m any) int64 {
	t.Helper()
	var n int64
	if err := f.gdb.Model(m).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// request decodes a request body from its wire form, where a field can be absent.
func request[T any](t *testing.T, body string) *T {
	t.Helper()
	out := new(T)
	if err := json.Unmarshal([]byte(body), out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return out
}

// cached puts an entry in the catalog cache and reports whether it is still there.
func (f *registrationFixture) cached() func() bool {
	f.h.catalogCache.Set("k", nil)
	return func() bool { _, ok := f.h.catalogCache.Get("k"); return ok }
}

func (f *registrationFixture) createCatalog(t *testing.T, conn openapi_types.UUID, body string) (CreateCatalogResponseObject, error) {
	t.Helper()
	return f.h.CreateCatalog(f.admin, CreateCatalogRequestObject{ConnectionId: conn, Body: request[CreateCatalogRequest](t, body)})
}

func (f *registrationFixture) createConnection(t *testing.T, body string) (CreateCatalogConnectionResponseObject, error) {
	t.Helper()
	return f.h.CreateCatalogConnection(f.admin, CreateCatalogConnectionRequestObject{Body: request[CreateCatalogConnectionRequest](t, body)})
}

func polarisBody(name, registration string) string {
	return `{"name":"` + name + `","type":"polaris","access_mode":"federated",
		"config":{"url":"http://polaris.test/api/catalog","client_id":"root"},
		"credentials":{"client_secret":"s3cret"},"catalog_registration":` + registration + `}`
}

// checkStored asserts that got is one catalog of connection registered without
// Trino, and that nothing for an engine was written.
func (f *registrationFixture) checkStored(t *testing.T, got []Catalog, shared bool) {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("catalogs = %+v", got)
	}
	c := got[0]
	if c.TrinoCatalogName != nil || c.SyncStatus != nil || c.CatalogVersion != nil || *c.Name != "sales" || *c.Warehouse != "wh" || *c.Connector != "iceberg" {
		t.Errorf("catalog = %+v", c)
	}
	var row model.Catalog
	if err := f.gdb.First(&row, "id = ?", c.Id.String()).Error; err != nil {
		t.Fatal(err)
	}
	if row.TrinoCatalogName != nil || row.ClusterID != nil {
		t.Errorf("stored Trino columns = %v, %v", row.TrinoCatalogName, row.ClusterID)
	}
	if b, r := f.rows(t, &model.CatalogBinding{}), f.rows(t, &model.TrinoCatalogRegistry{}); b != 0 || r != 0 {
		t.Errorf("bindings = %d, registry rows = %d", b, r)
	}
	var grants []model.WorkspaceCatalogGrant
	if err := f.gdb.Find(&grants).Error; err != nil {
		t.Fatal(err)
	}
	if shared != (len(grants) == 1 && string(grants[0].CatalogID) == c.Id.String() && string(grants[0].WorkspaceID) == f.ws.String()) || !shared && len(grants) != 0 {
		t.Errorf("shared = %v, grants = %+v", shared, grants)
	}
	if want := "metadata-sync-" + c.Id.String(); f.temporal.startedID != want {
		t.Errorf("started workflow %q, want %q", f.temporal.startedID, want)
	}
}

func TestRegisterCatalog(t *testing.T) {
	t.Parallel()
	for _, shared := range []bool{false, true} {
		name := map[bool]string{false: "unshared", true: "shared"}[shared]
		f := func(t *testing.T) (*registrationFixture, string) {
			t.Helper()
			f := newRegistrationFixture(t, false)
			share := ""
			if shared {
				share = `,"share_with_workspace_id":"` + f.ws.String() + `"`
			}
			return f, `{"catalogs":[{"name":"sales"}],"warehouse":"wh","extra_props":{}` + share + `}`
		}
		t.Run("on a connection, "+name, func(t *testing.T) {
			t.Parallel()
			f, registration := f(t)
			stillCached := f.cached()
			resp, err := f.createCatalog(t, f.connection(t, "polaris"), registration)
			got, ok := resp.(CreateCatalog201JSONResponse)
			if err != nil || !ok {
				t.Fatalf("response = %#v, %v", resp, err)
			}
			f.checkStored(t, got, shared)
			if stillCached() {
				t.Error("the catalog cache was not cleared")
			}
			if !slices.Contains(f.audit.actions(), audit.CatalogCreate) {
				t.Errorf("audit = %v", f.audit.actions())
			}
		})
		t.Run("with its connection, "+name, func(t *testing.T) {
			t.Parallel()
			f, registration := f(t)
			stillCached := f.cached()
			resp, err := f.createConnection(t, polarisBody("lake", registration))
			got, ok := resp.(CreateCatalogConnection201JSONResponse)
			if err != nil || !ok {
				t.Fatalf("response = %#v, %v", resp, err)
			}
			f.checkStored(t, got.Catalogs, shared)
			if stillCached() {
				t.Error("the catalog cache was not cleared")
			}
			if !slices.Contains(f.audit.actions(), audit.ConnectionCreate) {
				t.Errorf("audit = %v", f.audit.actions())
			}
		})
	}
}

func TestRegisterCatalog_Refusals(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, false)
	polaris, glue, postgres := f.connection(t, "polaris"), f.connection(t, "glue"), f.connection(t, "postgresql")
	connectionsBefore := f.rows(t, &model.CatalogConnection{})
	t.Cleanup(func() { // runs once the parallel subtests are done
		if c, n := f.rows(t, &model.Catalog{}), f.rows(t, &model.CatalogConnection{}); c != 0 || n != connectionsBefore {
			t.Errorf("refused requests left %d catalogs and %d connections, want 0 and %d", c, n, connectionsBefore)
		}
	})

	const ok = `{"catalogs":[{"name":"sales"}],"warehouse":"wh"}`
	registry := f.h.connections.CatalogTypes(connections.KindGlue)
	mixed := `{"catalogs":[{"name":"c0","trino_catalog_name":"c0"}`
	for i := 1; i < len(registry); i++ {
		mixed += `,{"name":"c` + string(rune('0'+i)) + `"}`
	}
	mixed += `],"warehouse":"wh"}`
	if len(registry) < 2 {
		t.Fatalf("glue exposes %v; the mixed case needs two outputs", registry)
	}

	tests := []struct {
		name  string
		conn  openapi_types.UUID
		body  string
		field string // of the 422
	}{
		{"empty Trino name", polaris, `{"catalogs":[{"name":"sales","trino_catalog_name":""}],"warehouse":"wh"}`, "trino_catalog_name"},
		{"some names", glue, mixed, "trino_catalog_name"},
		{"not Iceberg", postgres, ok, "trino_catalog_name"},
		{"no warehouse", polaris, `{"catalogs":[{"name":"sales"}]}`, "warehouse"},
		{"empty warehouse", polaris, `{"catalogs":[{"name":"sales"}],"warehouse":""}`, "warehouse"},
		{"extra_props", polaris, `{"catalogs":[{"name":"sales"}],"warehouse":"wh","extra_props":{"a":"b"}}`, "extra_props"},
		{"catalog config", polaris, `{"catalogs":[{"name":"sales"}],"warehouse":"wh","config":{"a":"b"}}`, "config.a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resp, err := f.createCatalog(t, tt.conn, tt.body)
			if err != nil {
				t.Fatal(err)
			}
			checkRefused(t, resp.VisitCreateCatalogResponse, http.StatusUnprocessableEntity, tt.field)
		})
	}
	t.Run("unknown workspace", func(t *testing.T) {
		t.Parallel()
		resp, err := f.createCatalog(t, polaris, `{"catalogs":[{"name":"sales"}],"warehouse":"wh","share_with_workspace_id":"`+uuid.NewString()+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		checkRefused(t, resp.VisitCreateCatalogResponse, http.StatusNotFound, "")
	})

	registrations := []struct {
		name, body string
		status     int
		field      string
	}{
		{"no warehouse", polarisBody("lake", `{"catalogs":[{"name":"sales"}]}`), 422, "warehouse"},
		{"extra_props", polarisBody("lake", `{"catalogs":[{"name":"sales"}],"warehouse":"wh","extra_props":{"a":"b"}}`), 422, "extra_props"},
		{"catalog config", polarisBody("lake", `{"catalogs":[{"name":"sales"}],"warehouse":"wh","config":{"a":"b"}}`), 422, "config.a"},
		{"empty Trino name", polarisBody("lake", `{"catalogs":[{"name":"sales","trino_catalog_name":""}],"warehouse":"wh"}`), 422, "engine_ids"},
		{"names without engines", polarisBody("lake", `{"catalogs":[{"name":"sales","trino_catalog_name":"sales"}],"warehouse":"wh"}`), 422, "engine_ids"},
		{"no catalogs", polarisBody("lake", `{"catalogs":[]}`), 422, "engine_ids"},
		{"empty engine list", `{"engine_ids":[],` + polarisBody("lake", ok)[1:], 422, "engine_ids"},
		{"unknown workspace", polarisBody("lake", `{"catalogs":[{"name":"sales"}],"warehouse":"wh","share_with_workspace_id":"`+uuid.NewString()+`"}`), 404, ""},
		{"not Iceberg", `{"name":"pg","type":"postgresql","access_mode":"federated",
			"config":{"url":"jdbc:postgresql://pg:5432/shop","username":"u"},"catalog_registration":` + ok + `}`, 422, "trino_catalog_name"},
		{"taken connection name", polarisBody("polaris source", ok), 409, ""},
	}
	for _, tt := range registrations {
		t.Run("with its connection, "+tt.name, func(t *testing.T) {
			t.Parallel()
			resp, err := f.createConnection(t, tt.body)
			if err != nil {
				t.Fatal(err)
			}
			checkRefused(t, resp.VisitCreateCatalogConnectionResponse, tt.status, tt.field)
		})
	}
}

// TestRegisterCatalog_TakenName: a taken catalog name fails as it
// does with Trino, with the unique violation.
func TestRegisterCatalog_TakenName(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, false)
	polaris := f.connection(t, "polaris")
	const ok = `{"catalogs":[{"name":"sales"}],"warehouse":"wh"}`
	if _, err := f.createCatalog(t, polaris, ok); err != nil {
		t.Fatal(err)
	}
	_, err := f.createCatalog(t, polaris, `{"catalogs":[{"name":"sales"}],"warehouse":"wh2"}`)
	if pg, isPG := db.AsPGError(err); !isPG || pg.Code != "23505" {
		t.Errorf("a taken catalog name = %v, want a unique violation", err)
	}
}

// TestRegisterCatalog_EnginesNeedNames: engines and Trino names go
// together, in a store that has an engine.
func TestRegisterCatalog_EnginesNeedNames(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, true)
	f.h.binder = bindtrino.New(discardLogger, nil, f.q)
	var engine model.Engine
	if err := f.gdb.First(&engine).Error; err != nil {
		t.Fatal(err)
	}
	body := `{"engine_ids":["` + string(engine.ID) + `"],` + polarisBody("lake", `{"catalogs":[{"name":"sales"}],"warehouse":"wh"}`)[1:]
	resp, err := f.createConnection(t, body)
	if err != nil {
		t.Fatal(err)
	}
	checkRefused(t, resp.VisitCreateCatalogConnectionResponse, http.StatusUnprocessableEntity, "trino_catalog_name")
	if n := f.rows(t, &model.Catalog{}); n != 0 {
		t.Errorf("catalogs = %d", n)
	}
}

// checkRefused asserts a response's status and, on a 422, the field it names.
func checkRefused(t *testing.T, visit func(http.ResponseWriter) error, status int, field string) {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := visit(rec); err != nil {
		t.Fatal(err)
	}
	var body UnprocessableEntity
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range body.Errors { // config errors name their field here
		if e.Field != nil {
			got = append(got, *e.Field)
		}
	}
	if body.Fields != nil {
		for _, f := range *body.Fields {
			got = append(got, f.Field)
		}
	}
	if rec.Code != status || field != "" && !slices.Contains(got, field) {
		t.Errorf("status = %d, fields = %v (%s); want %d on %q", rec.Code, got, rec.Body, status, field)
	}
}
