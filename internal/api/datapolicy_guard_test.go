package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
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
	wantCatalogConflict(t, visit, ErrorCodeWarehouseShared, other)
}

// wantAlreadyRegistered asserts a 409 that names the catalog that registers the
// Polaris catalog.
func wantAlreadyRegistered(t *testing.T, visit func(http.ResponseWriter) error, existing string) {
	t.Helper()
	wantCatalogConflict(t, visit, ErrorCodeCatalogAlreadyRegistered, existing)
}

func wantCatalogConflict(t *testing.T, visit func(http.ResponseWriter) error, code ErrorCode, other string) {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := visit(rec); err != nil {
		t.Fatal(err)
	}
	var body Error
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
	if rec.Code != http.StatusConflict || body.Code != code || body.Params == nil ||
		(*body.Params)["catalog"] != other || !strings.Contains(body.Message, other) {
		t.Errorf("response = %d %s, want 409 %s that names %s", rec.Code, rec.Body, code, other)
	}
}

// TestCatalogAlreadyRegistered: every endpoint that would register a Polaris
// catalog twice answers 409, without data policies.
func TestCatalogAlreadyRegistered(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, false)
	conn, _ := f.registeredCatalog(t)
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
	resp3, err := f.createConnection(t, strings.Replace(polarisBody("tenant", `{"catalogs":[{"name":"theirs"}],"warehouse":"wh"}`),
		`"client_id":"root"`, `"client_id":"root","realm":"tenant"`, 1))
	tenant, ok := resp3.(CreateCatalogConnection201JSONResponse)
	if err != nil || !ok {
		t.Fatalf("another realm = %#v, %v", resp3, err)
	}
	catalogs, connections := f.rows(t, &model.Catalog{}), f.rows(t, &model.CatalogConnection{})

	second, err := f.createCatalog(t, conn, `{"catalogs":[{"name":"second"}],"warehouse":"WH"}`)
	if err != nil {
		t.Fatal(err)
	}
	wantAlreadyRegistered(t, second.VisitCreateCatalogResponse, "sales")
	created, err := f.createConnection(t, polarisBody("again", `{"catalogs":[{"name":"second"}],"warehouse":"wh"}`))
	if err != nil {
		t.Fatal(err)
	}
	wantAlreadyRegistered(t, created.VisitCreateCatalogConnectionResponse, "sales")
	wantAlreadyRegistered(t, f.update(t, conn, *free[0].Id, `{"warehouse":"wh"}`).VisitUpdateCatalogResponse, "sales")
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
	wantAlreadyRegistered(t, readdress("http://POLARIS.test/api/catalog").VisitUpdateCatalogConnectionResponse, "sales")

	rejoin, err := f.h.UpdateCatalogConnection(f.admin, UpdateCatalogConnectionRequestObject{
		Id: tenant.Id, Body: request[UpdateCatalogConnectionRequest](t, `{"config":{"url":"http://polaris.test/api/catalog","client_id":"root","realm":"POLARIS"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantAlreadyRegistered(t, rejoin.VisitUpdateCatalogConnectionResponse, "sales")

	for _, action := range []audit.Action{audit.CatalogCreate, audit.ConnectionCreate, audit.CatalogUpdate, audit.ConnectionUpdate} {
		if !slices.ContainsFunc(f.audit.events, func(e audit.Event) bool {
			return e.Action == action && e.Outcome == audit.Error && e.Reason == audit.ReasonConflict
		}) {
			t.Errorf("no failed %s in the audit", action)
		}
	}
	if c, n := f.rows(t, &model.Catalog{}), f.rows(t, &model.CatalogConnection{}); c != catalogs || n != connections {
		t.Errorf("the refusals left %d catalogs and %d connections, want %d and %d", c, n, catalogs, connections)
	}
	if got, ok := readdress("http://new.test").(UpdateCatalogConnection200JSONResponse); !ok {
		t.Errorf("a free address = %#v", got)
	}
}

// TestWarehouseShared_Registration: a Polaris catalog of another realm is
// another catalog, but it cannot share the warehouse of one with policies.
func TestWarehouseShared_Registration(t *testing.T) {
	t.Parallel()
	f := newRegistrationFixture(t, false)
	_, policied := f.registeredCatalog(t)
	publishPolicyOn(t, f.gdb, policied)
	body := polarisBody("tenant", `{"catalogs":[{"name":"second"}],"warehouse":"WH"}`)
	got, err := f.createConnection(t, strings.Replace(body, `"client_id":"root"`, `"client_id":"root","realm":"tenant"`, 1))
	if err != nil {
		t.Fatal(err)
	}
	wantWarehouseShared(t, got.VisitCreateCatalogConnectionResponse, "sales")
}

// servedCatalogs is a Polaris connection, lake, with the catalogs sales on
// "wh" and ops on "wh2", which one kind of engine serves, or none.
type servedCatalogs struct {
	h         *API
	gdb       *gorm.DB // only where bindings are managed
	q         *repo.Repo
	admin     context.Context
	lake, ops openapi_types.UUID
	// sent counts what has reached the engine.
	sent func() int
}

// registerPolarisAt registers a Polaris connection to host with one catalog.
func (s *servedCatalogs) registerPolarisAt(t *testing.T, name, host, registration string) CreateCatalogConnection201JSONResponse {
	t.Helper()
	body := strings.Replace(polarisBody(name, registration), "polaris.test", host, 1)
	resp, err := s.h.CreateCatalogConnection(s.admin, CreateCatalogConnectionRequestObject{Body: request[CreateCatalogConnectionRequest](t, body)})
	got, ok := resp.(CreateCatalogConnection201JSONResponse)
	if err != nil || !ok {
		t.Fatalf("register %s = %#v, %v", name, resp, err)
	}
	return got
}

func (s *servedCatalogs) create(t *testing.T, body string) CreateCatalogResponseObject {
	t.Helper()
	resp, err := s.h.CreateCatalog(s.admin, CreateCatalogRequestObject{ConnectionId: s.lake, Body: request[CreateCatalogRequest](t, body)})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (s *servedCatalogs) createOps(t *testing.T, body string) {
	t.Helper()
	resp := s.create(t, body)
	got, ok := resp.(CreateCatalog201JSONResponse)
	if !ok {
		t.Fatalf("create ops = %#v", resp)
	}
	s.ops = *got[0].Id
}

const (
	salesRegistration = `{"catalogs":[{"name":"sales"}],"warehouse":"wh"}`
	opsRegistration   = `{"catalogs":[{"name":"ops"}],"warehouse":"wh2"}`
)

func servedByNoEngine(t *testing.T) *servedCatalogs {
	t.Helper()
	f := newRegistrationFixture(t, false)
	s := &servedCatalogs{h: f.h, q: f.q, admin: f.admin, sent: func() int { return 0 }}
	s.lake = s.registerPolarisAt(t, "lake", "polaris.test", salesRegistration).Id
	s.createOps(t, opsRegistration)
	return s
}

func servedByManagedBindings(t *testing.T) *servedCatalogs {
	t.Helper()
	f := newRegistrationFixture(t, true)
	trino := newFakeTrino(t)
	_, f.h.binder = trinoBackends(trino.srv.URL)
	f.h.binder = f.h.binder.WithStore(f.q)
	s := &servedCatalogs{h: f.h, gdb: f.gdb, q: f.q, admin: f.admin, sent: func() int { return len(trino.statements()) }}
	s.lake = s.registerPolarisAt(t, "lake", "polaris.test", salesRegistration).Id
	s.createOps(t, `{"catalogs":[{"name":"ops","trino_catalog_name":"ops"}],"warehouse":"wh2"}`)
	return s
}

func servedByFollowingEngine(t *testing.T) *servedCatalogs {
	t.Helper()
	f := newSQEFixture(t)
	s := &servedCatalogs{h: f.h, q: f.q, admin: f.admin, sent: func() int { return int(f.stub.calls.Load() + f.stub.statements.Load()) }}
	s.lake = s.registerPolarisAt(t, "lake", "polaris.test", salesRegistration).Id
	if code, body := f.register(f.admin, t, "sqe", f.config, &s.lake); code != http.StatusCreated {
		t.Fatalf("register the engine = %d %s", code, body)
	}
	s.createOps(t, opsRegistration)
	return s
}

// TestCatalogAlreadyRegistered_ServedCatalogs: a catalog that an engine serves,
// or none does, cannot become a second registration, and no engine hears of the
// refusal.
func TestCatalogAlreadyRegistered_ServedCatalogs(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		serve func(*testing.T) *servedCatalogs
		// second registers sales' warehouse again the way the engine does it.
		second string
	}{
		{"no engine", servedByNoEngine, `{"catalogs":[{"name":"second"}],"warehouse":"WH"}`},
		{"managed bindings", servedByManagedBindings, `{"catalogs":[{"name":"second","trino_catalog_name":"second"}],"warehouse":"WH"}`},
		{"following engine", servedByFollowingEngine, `{"catalogs":[{"name":"second"}],"warehouse":"WH"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := tt.serve(t)
			away := s.registerPolarisAt(t, "away", "away.test", `{"catalogs":[{"name":"far"}],"warehouse":"wh"}`)
			sent := s.sent()
			readdress := func(conn openapi_types.UUID, host string) UpdateCatalogConnectionResponseObject {
				t.Helper()
				resp, err := s.h.UpdateCatalogConnection(s.admin, UpdateCatalogConnectionRequestObject{
					Id: conn, Body: request[UpdateCatalogConnectionRequest](t, `{"config":{"url":"http://`+host+`/api/catalog","client_id":"root"}}`),
				})
				if err != nil {
					t.Fatal(err)
				}
				return resp
			}

			wantAlreadyRegistered(t, s.create(t, tt.second).VisitCreateCatalogResponse, "sales")
			move, err := s.h.UpdateCatalog(s.admin, UpdateCatalogRequestObject{
				ConnectionId: s.lake, CatalogId: s.ops, Body: request[UpdateCatalogRequest](t, `{"warehouse":"wh"}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			wantAlreadyRegistered(t, move.VisitUpdateCatalogResponse, "sales")
			wantAlreadyRegistered(t, readdress(away.Id, "polaris.test").VisitUpdateCatalogConnectionResponse, "sales")
			wantAlreadyRegistered(t, readdress(s.lake, "away.test").VisitUpdateCatalogConnectionResponse, "far")

			if got := s.sent(); got != sent {
				t.Errorf("the refusals reached the engine %d times", got-sent)
			}
		})
	}
}

// removeOps removes the catalog ops and returns the binding it leaves behind.
func (s *servedCatalogs) removeOps(t *testing.T) db.CatalogBinding {
	t.Helper()
	resp, err := s.h.DeleteCatalog(s.admin, DeleteCatalogRequestObject{ConnectionId: s.lake, CatalogId: s.ops})
	if _, ok := resp.(DeleteCatalog204Response); err != nil || !ok {
		t.Fatalf("remove ops = %#v, %v", resp, err)
	}
	bindings, err := s.q.ListBindingsByCatalog(context.Background(), db.UUID{Bytes: s.ops, Valid: true})
	if err != nil || len(bindings) != 1 {
		t.Fatalf("bindings of ops = %v, %v", bindings, err)
	}
	return bindings[0]
}

// wantNotBroughtBack asserts that neither enabling the binding of a removed
// catalog nor a new binding in its place brings the catalog back.
func (s *servedCatalogs) wantNotBroughtBack(t *testing.T, binding db.CatalogBinding, code ErrorCode, other string) {
	t.Helper()
	sent := s.sent()
	enable, err := s.h.UpdateCatalogBinding(s.admin, UpdateCatalogBindingRequestObject{
		Id: binding.ID.Bytes, Body: request[UpdateBindingRequest](t, `{"enabled":true}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCatalogConflict(t, enable.VisitUpdateCatalogBindingResponse, code, other)
	if err := s.gdb.Where("id = ?", binding.ID.String()).Delete(&model.CatalogBinding{}).Error; err != nil {
		t.Fatal(err)
	}
	bind, err := s.h.CreateCatalogBinding(s.admin, CreateCatalogBindingRequestObject{
		Id:   s.ops,
		Body: request[CreateBindingRequest](t, `{"engine_id":"`+idString(binding.EngineID)+`","engine_catalog_name":"ops"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCatalogConflict(t, bind.VisitCreateCatalogBindingResponse, code, other)
	if got := s.sent(); got != sent {
		t.Errorf("the refusals reached the engine %d times", got-sent)
	}
}

// TestCatalogAlreadyRegistered_BindingBringsBack: turning the binding of a
// removed catalog back on does not bring the catalog back once it has been
// registered again, whichever engine holds the binding. With no engine there is
// no binding, and no binding changes a catalog's warehouse.
func TestCatalogAlreadyRegistered_BindingBringsBack(t *testing.T) {
	t.Parallel()
	const again = `{"catalogs":[{"name":"again"}],"warehouse":"wh2"}`
	t.Run("managed binding", func(t *testing.T) {
		t.Parallel()
		s := servedByManagedBindings(t)
		binding := s.removeOps(t)
		if resp, ok := s.create(t, again).(CreateCatalog201JSONResponse); !ok {
			t.Fatalf("register again = %#v", resp)
		}
		s.wantNotBroughtBack(t, binding, ErrorCodeCatalogAlreadyRegistered, "again")
	})
	// A binding of SQE follows its connection: it never enables a catalog, and
	// it goes away with a removed catalog whose name another one takes.
	t.Run("following binding", func(t *testing.T) {
		t.Parallel()
		s := servedByFollowingEngine(t)
		ops := db.UUID{Bytes: s.ops, Valid: true}
		bindings, err := s.q.ListBindingsByCatalog(context.Background(), ops)
		if err != nil || len(bindings) != 1 {
			t.Fatalf("bindings of ops = %v, %v", bindings, err)
		}
		set := func(body string) UpdateCatalogBindingResponseObject {
			t.Helper()
			resp, err := s.h.UpdateCatalogBinding(s.admin, UpdateCatalogBindingRequestObject{
				Id: bindings[0].ID.Bytes, Body: request[UpdateBindingRequest](t, body),
			})
			if err != nil {
				t.Fatal(err)
			}
			return resp
		}
		if resp, ok := set(`{"enabled":false}`).(UpdateCatalogBinding200JSONResponse); !ok {
			t.Fatalf("take ops off = %#v", resp)
		}
		s.removeOps(t)
		if resp, ok := s.create(t, again).(CreateCatalog201JSONResponse); !ok {
			t.Fatalf("register again = %#v", resp)
		}
		sent := s.sent()
		if resp, ok := set(`{"enabled":true}`).(UpdateCatalogBinding404JSONResponse); !ok {
			t.Errorf("enable = %#v, want 404", resp)
		}
		catalogs, err := s.q.ListCatalogsByConnection(context.Background(), db.UUID{Bytes: s.lake, Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range catalogs {
			if c.ID == ops && c.Enabled {
				t.Error("ops is back")
			}
		}
		if got := s.sent(); got != sent {
			t.Errorf("enabling reached the engine %d times", got-sent)
		}
	})
}

// TestWarehouseShared_Binding: nor does it bring one back to the warehouse of a
// catalog with policies in another realm.
func TestWarehouseShared_Binding(t *testing.T) {
	t.Parallel()
	s := servedByManagedBindings(t)
	binding := s.removeOps(t)
	body := polarisBody("tenant", `{"catalogs":[{"name":"theirs"}],"warehouse":"wh2"}`)
	resp, err := s.h.CreateCatalogConnection(s.admin, CreateCatalogConnectionRequestObject{
		Body: request[CreateCatalogConnectionRequest](t, strings.Replace(body, `"client_id":"root"`, `"client_id":"root","realm":"tenant"`, 1)),
	})
	tenant, ok := resp.(CreateCatalogConnection201JSONResponse)
	if err != nil || !ok {
		t.Fatalf("another realm = %#v, %v", resp, err)
	}
	publishPolicyOn(t, s.gdb, *tenant.Catalogs[0].Id)
	s.wantNotBroughtBack(t, binding, ErrorCodeWarehouseShared, "theirs")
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
	// As a release without the registration guard left it.
	warehouse, connector := "wh2", "iceberg"
	second, err := q.CreateCatalog(ctx, db.CreateCatalogParams{
		ConnectionID: lake.ConnectionID, Name: "second", Warehouse: &warehouse, Connector: &connector,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Model(&model.Catalog{}).Where("id = ?", second.ID.String()).
		Updates(map[string]any{"warehouse": "wh", "source_ref": "wh"}).Error; err != nil {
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
