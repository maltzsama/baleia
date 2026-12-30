package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"
)

// publishPolicyOn puts a policy in force on a catalog, as the first revision.
func publishPolicyOn(t *testing.T, gdb *gorm.DB, catalog openapi_types.UUID) {
	t.Helper()
	raw, err := json.Marshal(datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{
		catalog.String(): {Tables: map[string]map[string]*datapolicy.TablePolicies{"s": {"t": {}}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.NewDataPolicies(gdb).PublishRevision(context.Background(),
		datapolicy.NewRevision(datapolicy.ReasonPublish, raw, time.Now().Add(time.Hour), nil), uuid.Nil); err != nil {
		t.Fatal(err)
	}
}

// wantWarehouseShared asserts a 409 that names the other catalog.
func wantWarehouseShared(t *testing.T, visit func(http.ResponseWriter) error, other string) {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := visit(rec); err != nil {
		t.Fatal(err)
	}
	var body Error
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
	if rec.Code != http.StatusConflict || body.Code != ErrorCodeWarehouseShared || body.Params == nil ||
		(*body.Params)["catalog"] != other || !strings.Contains(body.Message, other) {
		t.Errorf("response = %d %s, want 409 warehouse_shared that names %s", rec.Code, rec.Body, other)
	}
}

func TestWarehouseShared_Registration(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, true)
	trino := newFakeTrino(t)
	_, f.h.binder = trinoBackends(trino.srv.URL)
	f.h.binder = f.h.binder.WithStore(f.q)
	conn, policied := f.registeredCatalog(t)
	resp, err := f.createCatalog(t, conn, `{"catalogs":[{"name":"free"}],"warehouse":"wh2"}`)
	free, ok := resp.(CreateCatalog201JSONResponse)
	if err != nil || !ok {
		t.Fatalf("free = %#v, %v", resp, err)
	}
	resp2, err := f.createConnection(t, strings.Replace(polarisBody("away", `{"catalogs":[{"name":"far"}],"warehouse":"wh"}`), "polaris.test", "away.test", 1))
	away, ok := resp2.(CreateCatalogConnection201JSONResponse)
	if err != nil || !ok {
		t.Fatalf("away = %#v, %v", resp2, err)
	}
	publishPolicyOn(t, f.gdb, policied)
	catalogs, connections := f.rows(t, &model.Catalog{}), f.rows(t, &model.CatalogConnection{})

	for name, body := range map[string]string{
		"a catalog":                `{"catalogs":[{"name":"second"}],"warehouse":"WH"}`,
		"a catalog with a binding": `{"catalogs":[{"name":"second","trino_catalog_name":"second"}],"warehouse":"wh"}`,
	} {
		got, err := f.createCatalog(t, conn, body)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		wantWarehouseShared(t, got.VisitCreateCatalogResponse, "sales")
	}
	created, err := f.createConnection(t, polarisBody("again", `{"catalogs":[{"name":"second"}],"warehouse":"wh"}`))
	if err != nil {
		t.Fatal(err)
	}
	wantWarehouseShared(t, created.VisitCreateCatalogConnectionResponse, "sales")
	wantWarehouseShared(t, f.update(t, conn, *free[0].Id, `{"warehouse":"wh"}`).VisitUpdateCatalogResponse, "sales")
	readdress := func(url string) UpdateCatalogConnectionResponseObject {
		t.Helper()
		got, err := f.h.UpdateCatalogConnection(f.admin, UpdateCatalogConnectionRequestObject{
			Id: away.Id, Body: request[UpdateCatalogConnectionRequest](t, `{"config":{"url":"`+url+`","client_id":"root"}}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	wantWarehouseShared(t, readdress("http://POLARIS.test/api/catalog").VisitUpdateCatalogConnectionResponse, "sales")

	if c, n := f.rows(t, &model.Catalog{}), f.rows(t, &model.CatalogConnection{}); c != catalogs || n != connections {
		t.Errorf("the refusals left %d catalogs and %d connections, want %d and %d", c, n, catalogs, connections)
	}
	if sent := trino.statements(); len(sent) != 0 {
		t.Errorf("the refusals sent %q to Trino", sent)
	}
	if got, ok := readdress("http://new.test").(UpdateCatalogConnection200JSONResponse); !ok {
		t.Errorf("a free address = %#v", got)
	}
}

// TestWarehouseShared_Trino: a catalog with a binding of its own on Trino is
// refused before anything reaches the engine.
func TestWarehouseShared_Trino(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	trino := newFakeTrino(t)
	ctx := context.Background()
	q := repo.New(f.gdb)
	_, f.h.binder = trinoBackends(trino.srv.URL)
	f.h.binder = f.h.binder.WithStore(q)
	lake, err := q.GetCatalogByID(ctx, db.UUID{Bytes: f.catalog, Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	other, connector := "wh2", "iceberg"
	name := "second"
	second, err := q.CreateCatalog(ctx, db.CreateCatalogParams{
		ConnectionID: lake.ConnectionID, Name: name, TrinoCatalogName: &name, ClusterID: lake.ClusterID, Warehouse: &other, Connector: &connector,
	})
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := q.GetDefaultTrinoCluster(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The catalog's cluster runs on the fixture's engine.
	if err := q.LinkTrinoClusterEngine(ctx, db.LinkTrinoClusterEngineParams{ID: cluster.ID, EngineID: f.engineID}); err != nil {
		t.Fatal(err)
	}
	version := "v1"
	binding, err := q.UpsertManagedBinding(ctx, db.UpsertManagedBindingParams{
		CatalogID: second.ID, EngineID: f.engineID, EngineCatalogName: name, Connector: &connector,
		Enabled: true, LifecycleState: "active", DesiredVersion: &version,
	})
	if err != nil {
		t.Fatal(err)
	}
	publishPolicyOn(t, f.gdb, f.catalog)

	update, err := f.h.UpdateCatalog(f.admin, UpdateCatalogRequestObject{
		ConnectionId: lake.ConnectionID.Bytes, CatalogId: second.ID.Bytes, Body: request[UpdateCatalogRequest](t, `{"warehouse":"wh"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantWarehouseShared(t, update.VisitUpdateCatalogResponse, "lake")

	// A removed catalog may move there, but its binding cannot bring it back.
	if err := q.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: second.ID}); err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Model(&model.CatalogBinding{}).Where("id = ?", binding.ID.String()).
		Updates(map[string]any{"enabled": false, "lifecycle_state": "disabled"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Model(&model.Catalog{}).Where("id = ?", second.ID.String()).
		Updates(map[string]any{"warehouse": "wh", "source_ref": "wh"}).Error; err != nil {
		t.Fatal(err)
	}
	enable, err := f.h.UpdateCatalogBinding(f.admin, UpdateCatalogBindingRequestObject{
		Id: binding.ID.Bytes, Body: request[UpdateBindingRequest](t, `{"enabled":true}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantWarehouseShared(t, enable.VisitUpdateCatalogBindingResponse, "lake")
	if sent := trino.statements(); len(sent) != 0 {
		t.Errorf("the refusals sent %q to Trino", sent)
	}
}

func TestWarehouseShared_FirstPublish(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := context.Background()
	q := repo.New(f.gdb)
	lake, err := q.GetCatalogByID(ctx, db.UUID{Bytes: f.catalog, Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	warehouse, connector := "wh", "iceberg"
	if _, err := q.CreateCatalog(ctx, db.CreateCatalogParams{
		ConnectionID: lake.ConnectionID, Name: "second", Warehouse: &warehouse, Connector: &connector,
	}); err != nil {
		t.Fatal(err)
	}
	if code, body, _ := f.create(t, f.admin, rowFilterBody("eu", "region = 'EU'")); code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, body)
	}
	resp, err := f.h.PublishCatalogDataPolicies(f.admin, PublishCatalogDataPoliciesRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	refused, ok := resp.(PublishCatalogDataPolicies422JSONResponse)
	if !ok || refused.Code != ErrorCodeDataPolicyInvalid || len(refused.Problems) != 1 ||
		refused.Problems[0].Code != DataPolicyProblemWarehouseShared || derefString(refused.Problems[0].Detail) != "second" {
		t.Errorf("publish = %#v, want a refusal that names second", resp)
	}
}

// TestWarehouseShared_RemovedCatalog: the published policies of a removed
// catalog still hold its warehouse, and an admin frees it by publishing their
// removal.
func TestWarehouseShared_RemovedCatalog(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := context.Background()
	q := repo.New(f.gdb)
	id := db.UUID{Bytes: f.catalog, Valid: true}
	lake, err := q.GetCatalogByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	publishPolicyOn(t, f.gdb, f.catalog)
	if err := q.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: id}); err != nil {
		t.Fatal(err)
	}
	if err := q.DisableManagedBindingsOfCatalog(ctx, id); err != nil {
		t.Fatal(err)
	}
	warehouse, connector := "wh", "iceberg"
	again := db.CreateCatalogParams{ConnectionID: lake.ConnectionID, Name: "again", Warehouse: &warehouse, Connector: &connector}
	var shared *datapolicy.SharedWarehouseError
	if _, err := q.CreateCatalog(ctx, again); !errors.As(err, &shared) || shared.Other != "lake" {
		t.Errorf("create = %v, want a refusal that names lake", err)
	}
	resp, err := f.h.PublishCatalogDataPolicies(f.admin, PublishCatalogDataPoliciesRequestObject{Id: f.catalog})
	if _, ok := resp.(PublishCatalogDataPolicies201JSONResponse); err != nil || !ok {
		t.Fatalf("publish without policies = %#v, %v", resp, err)
	}
	if _, err := q.CreateCatalog(ctx, again); err != nil {
		t.Errorf("create after the policies are gone = %v", err)
	}
}
