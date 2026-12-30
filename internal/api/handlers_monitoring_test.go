package api

import (
	"context"
	"errors"
	"testing"

	"github.com/maltzsama/baleia/internal/catalogs/topology"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/monitoring"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/fake"
	wsaccess "github.com/maltzsama/baleia/internal/workspaces/access"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// snapshotFake answers the query snapshot lookup with err.
type snapshotFake struct {
	*authzFake
	err error
}

// GetEngineByID puts the engine on the fake's connection, so the engine
// access check passes.
func (q snapshotFake) GetEngineByID(_ context.Context, id db.UUID) (db.Engine, error) {
	return db.Engine{ID: id, Name: "default", Kind: "trino", ConnectionID: q.conn.ID, Enabled: true}, nil
}

func (q snapshotFake) GetTrinoQuerySnapshotByEngine(context.Context, db.GetTrinoQuerySnapshotByEngineParams) (db.TrinoQuerySnapshot, error) {
	return db.TrinoQuerySnapshot{}, q.err
}

// No cluster sample has been taken.
func (q snapshotFake) GetLatestClusterSnapshotByEngine(context.Context, db.UUID) (db.ClusterSnapshot, error) {
	return db.ClusterSnapshot{}, db.ErrNoRows
}

func (q snapshotFake) ListClusterSnapshotsByEngine(context.Context, db.ListClusterSnapshotsByEngineParams) ([]db.ClusterSnapshot, error) {
	return nil, nil
}

// TestMonitoringQuery_LookupErrors: an unknown query is a 404, and a failed
// lookup is a server error, not "query not found".
func TestQueryClassFallback(t *testing.T) {
	t.Parallel()
	row := db.TrinoQuerySnapshot{TrinoQueryID: "q1"}
	if got := queryClass(map[string]string{}, map[string]string{"q1": "heavy"}, row); got == nil || *got != "heavy" {
		t.Errorf("class by query id = %v", got)
	}
	row.ExecutionID = db.UUID{Bytes: [16]byte{0xE2}, Valid: true}
	if got := queryClass(map[string]string{"e2000000-0000-0000-0000-000000000000": "interactive"}, map[string]string{"q1": "heavy"}, row); got == nil || *got != "interactive" {
		t.Errorf("class by execution id = %v", got)
	}
	if got := queryClass(map[string]string{}, map[string]string{}, db.TrinoQuerySnapshot{TrinoQueryID: "q2"}); got != nil {
		t.Errorf("unknown class = %v, want nil", got)
	}
}

func TestMaintenanceRun_WorkflowURL(t *testing.T) {
	t.Parallel()
	h := &core{settings: Settings{Ops: OpsSettings{
		TemporalUIURL:     "https://temporal.example/",
		TemporalNamespace: "baleia",
	}}}
	got := h.maintenanceRun(db.MaintenanceRun{WorkflowID: "wf-1"})
	if got.WorkflowUrl == nil || *got.WorkflowUrl != "https://temporal.example/namespaces/baleia/workflows/wf-1" {
		t.Errorf("workflow url = %v", got.WorkflowUrl)
	}
	h.settings.Ops.TemporalUIURL = ""
	if got := h.maintenanceRun(db.MaintenanceRun{WorkflowID: "wf-1"}); got.WorkflowUrl != nil {
		t.Errorf("workflow url without a UI base = %v, want nil", got.WorkflowUrl)
	}
}

func TestMonitoringQuery_PeakMemory(t *testing.T) {
	t.Parallel()
	q := monitoringQuery(db.TrinoQuerySnapshot{
		RawTrinoPayload: []byte(`{"peakMemoryBytes":4096}`),
	})
	if q.PeakMemoryBytes == nil || *q.PeakMemoryBytes != 4096 {
		t.Errorf("peak memory = %v, want 4096", q.PeakMemoryBytes)
	}
	if got := monitoringQuery(db.TrinoQuerySnapshot{}); got.PeakMemoryBytes != nil {
		t.Errorf("empty payload peak memory = %v, want nil", got.PeakMemoryBytes)
	}
}

func TestMonitoringQuery_LookupErrors(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	admin := ctxAs(ownerID, "admin")
	engine := [16]byte{0xE1}

	h.queries = snapshotFake{authzFake: q, err: db.ErrNoRows}
	h.access = wsaccess.New(h.queries)
	h.topology = topology.New(h.queries)
	h.monitor = monitoring.New(h.queries)
	if resp, err := h.GetMonitoringQuery(admin, GetMonitoringQueryRequestObject{Id: engine, QueryId: "q1"}); err != nil || !isType[GetMonitoringQuery404JSONResponse](resp) {
		t.Errorf("unknown query = %T, %v; want 404", resp, err)
	}
	if resp, err := h.KillMonitoringQuery(admin, KillMonitoringQueryRequestObject{Id: engine, QueryId: "q1"}); err != nil || !isType[KillMonitoringQuery404JSONResponse](resp) {
		t.Errorf("kill unknown query = %T, %v; want 404", resp, err)
	}

	h.queries = snapshotFake{authzFake: q, err: errors.New("connection reset")}
	h.access = wsaccess.New(h.queries)
	h.topology = topology.New(h.queries)
	h.monitor = monitoring.New(h.queries)
	if _, err := h.GetMonitoringQuery(admin, GetMonitoringQueryRequestObject{Id: engine, QueryId: "q1"}); err == nil {
		t.Error("GetMonitoringQuery answered a store failure with a response")
	}
	if _, err := h.KillMonitoringQuery(admin, KillMonitoringQueryRequestObject{Id: engine, QueryId: "q1"}); err == nil {
		t.Error("KillMonitoringQuery answered a store failure with a response")
	}
}

// brokenCatalogLookup fails the catalog lookup.
type brokenCatalogLookup struct{ *authzFake }

func (brokenCatalogLookup) GetCatalogByID(context.Context, db.UUID) (db.Catalog, error) {
	return db.Catalog{}, errors.New("connection reset")
}

// TestCatalogForMonitoring_LookupFailureIsAnError: table health and
// maintenance answer a failed catalog lookup with a server error, not
// "catalog not found".
func TestCatalogForMonitoring_LookupFailureIsAnError(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	h.queries = brokenCatalogLookup{q}
	h.access = wsaccess.New(h.queries)
	h.topology = topology.New(h.queries)
	h.monitor = monitoring.New(h.queries)
	admin := ctxAs(ownerID, "admin")
	cat := q.cat.ID.Bytes
	if _, err := h.ListTableHealth(admin, ListTableHealthRequestObject{CatalogId: cat}); err == nil {
		t.Error("ListTableHealth answered a store failure with a response")
	}
	if _, err := h.ListMaintenanceRuns(admin, ListMaintenanceRunsRequestObject{CatalogId: cat}); err == nil {
		t.Error("ListMaintenanceRuns answered a store failure with a response")
	}
	if _, err := h.CreateMaintenanceRun(admin, CreateMaintenanceRunRequestObject{CatalogId: cat}); err == nil {
		t.Error("CreateMaintenanceRun answered a store failure with a response")
	}
}

// catalogBindings lists one enabled binding for the fake's catalog.
type catalogBindings struct{ *authzFake }

func (q catalogBindings) ListBindingsByCatalog(_ context.Context, catalogID db.UUID) ([]db.CatalogBinding, error) {
	return []db.CatalogBinding{{ID: db.UUID{Bytes: [16]byte{0xB0}, Valid: true}, CatalogID: catalogID, EngineID: db.UUID{Bytes: [16]byte{0xE1}, Valid: true}, Enabled: true}}, nil
}

// TestCreateMaintenanceRun_RejectsForeignBinding: an explicit binding_id that
// is not a binding of the catalog is a 422, and no run is recorded.
func TestCreateMaintenanceRun_RejectsForeignBinding(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	h.monitor = monitoring.New(catalogBindings{q})
	admin := ctxAs(ownerID, "admin")
	foreign := openapi_types.UUID{0xB1}
	resp, err := h.CreateMaintenanceRun(admin, CreateMaintenanceRunRequestObject{
		CatalogId: q.cat.ID.Bytes,
		Body:      &CreateMaintenanceRunJSONRequestBody{Namespace: "n", Table: "t", Operations: []string{"optimize"}, BindingId: &foreign},
	})
	if err != nil || !isType[CreateMaintenanceRun422JSONResponse](resp) {
		t.Fatalf("foreign binding = %T, %v; want 422", resp, err)
	}
}

// detailFake answers the snapshot lookup with snap.
type detailFake struct {
	snapshotFake
	snap db.TrinoQuerySnapshot
}

func (q detailFake) GetTrinoQuerySnapshotByEngine(context.Context, db.GetTrinoQuerySnapshotByEngineParams) (db.TrinoQuerySnapshot, error) {
	return q.snap, nil
}

// resourcesEngine reports res, or err, for any query.
type resourcesEngine struct {
	queryengine.Engine
	res queryengine.QueryResources
	err error
}

func (e resourcesEngine) QueryResources(context.Context, string) (queryengine.QueryResources, error) {
	return e.res, e.err
}

// TestMonitoringQuery_DetailCarriesResources: the detail carries the list's
// CPU, time and I/O, plus what the engine reports the query used; an engine
// that no longer knows the query leaves the resources out (#407).
func TestMonitoringQuery_DetailCarriesResources(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	admin := ctxAs(ownerID, "admin")
	cpu, peak := int32(840), int64(1<<20)
	h.queries = detailFake{snapshotFake: snapshotFake{authzFake: q}, snap: db.TrinoQuerySnapshot{TrinoQueryID: "q1", State: "FINISHED", User: "ada", CpuMs: &cpu}}
	h.access = wsaccess.New(h.queries)
	h.topology = topology.New(h.queries)
	h.monitor = monitoring.New(h.queries)
	req := GetMonitoringQueryRequestObject{Id: [16]byte{0xE1}, QueryId: "q1"}

	h.engines = fixedEngines{resourcesEngine{Engine: fake.New(fake.Options{}), res: queryengine.QueryResources{PeakMemoryBytes: &peak}}}
	resp, err := h.GetMonitoringQuery(admin, req)
	detail, ok := resp.(GetMonitoringQuery200JSONResponse)
	if err != nil || !ok {
		t.Fatalf("detail = %T, %v", resp, err)
	}
	if detail.CpuMs == nil || *detail.CpuMs != 840 {
		t.Errorf("cpu_ms = %v, want the snapshot's 840", detail.CpuMs)
	}
	if detail.Resources == nil || detail.Resources.PeakMemoryBytes == nil || *detail.Resources.PeakMemoryBytes != peak {
		t.Errorf("resources = %+v, want the engine's peak memory", detail.Resources)
	}

	// The engine's error text can quote data values: an admin reading someone
	// else's query does not get it.
	message := "Cannot cast 'ada@example.com' to integer"
	h.queries = detailFake{snapshotFake: snapshotFake{authzFake: q}, snap: db.TrinoQuerySnapshot{TrinoQueryID: "q1", State: "FAILED", User: "ada", ErrorMessage: &message}}
	h.monitor = monitoring.New(h.queries)
	resp, err = h.GetMonitoringQuery(admin, req)
	if detail, ok := resp.(GetMonitoringQuery200JSONResponse); err != nil || !ok || detail.ErrorMessage != nil {
		t.Errorf("another user's failed query = %+v, %v, want no error text", resp, err)
	}

	h.engines = fixedEngines{resourcesEngine{Engine: fake.New(fake.Options{}), err: queryengine.ErrQueryUnknown}}
	resp, err = h.GetMonitoringQuery(admin, req)
	if detail, ok := resp.(GetMonitoringQuery200JSONResponse); err != nil || !ok || detail.Resources != nil {
		t.Errorf("forgotten query = %T %v, want 200 without resources", resp, err)
	}
}

// TestListMonitoringQueries_RejectsUnknownSort: the router does not enforce the
// sort enum, so a misspelled field is a 422 and never a page in the default order.
func TestListMonitoringQueries_RejectsUnknownSort(t *testing.T) {
	t.Parallel()
	h, _, _ := newAuthzHandlers(t)
	admin := ctxAs(adminID, "admin")
	scope := "all"
	for _, sort := range []ListMonitoringQueriesParamsSort{"elapsed", "", "created_at;drop"} {
		resp, err := h.ListMonitoringQueries(admin, ListMonitoringQueriesRequestObject{
			Id:     [16]byte{0xE1},
			Params: ListMonitoringQueriesParams{Scope: &scope, Sort: &sort},
		})
		if err != nil || !isType[ListMonitoringQueries422JSONResponse](resp) {
			t.Errorf("sort %q = %T, %v; want 422", sort, resp, err)
		}
	}
}

// TestEngineCluster_NoAccessSeesNothing: a caller without access to the engine
// gets a 404 from the cluster series and the nodes, while its owner and an
// admin reach them (#1336). The engine exists and is enabled, so the 404 is the
// access check and not a missing engine.
func TestEngineCluster_NoAccessSeesNothing(t *testing.T) {
	t.Parallel()
	h, q, _ := newAuthzHandlers(t)
	h.queries = snapshotFake{authzFake: q, err: db.ErrNoRows}
	h.access = wsaccess.New(h.queries)
	h.topology = topology.New(h.queries)
	h.monitor = monitoring.New(h.queries)
	engine := [16]byte{0xE1}
	for name, tc := range map[string]struct {
		ctx  context.Context
		deny bool
	}{
		"owner":    {ctxAs(ownerID, "member"), false},
		"admin":    {ctxAs(adminID, "admin"), false},
		"stranger": {ctxAs(strangerID, "member"), true},
	} {
		cluster, err := h.GetEngineCluster(tc.ctx, GetEngineClusterRequestObject{Id: engine})
		if denied := isType[GetEngineCluster404JSONResponse](cluster); err != nil || denied != tc.deny {
			t.Errorf("%s cluster = %T, %v; denied should be %v", name, cluster, err, tc.deny)
		}
		workers, err := h.GetEngineWorkers(tc.ctx, GetEngineWorkersRequestObject{Id: engine})
		if denied := isType[GetEngineWorkers404JSONResponse](workers); err != nil || denied != tc.deny {
			t.Errorf("%s workers = %T, %v; denied should be %v", name, workers, err, tc.deny)
		}
	}
}

func TestClusterWorker_UnreadNodeCarriesNoFigures(t *testing.T) {
	t.Parallel()
	got := clusterWorker(monitoring.Worker{NodeID: "w1", State: "active"})
	if got.Reported || got.HeapUsedBytes != nil || got.ProcessCpuLoad != nil || got.Processors != nil {
		t.Errorf("unread node = %+v", got)
	}
	read := clusterWorker(monitoring.Worker{NodeID: "w2", State: "active", Reported: true, Processors: 8, HeapUsed: 5})
	if read.Processors == nil || *read.Processors != 8 || read.HeapUsedBytes == nil || *read.HeapUsedBytes != 5 {
		t.Errorf("read node = %+v", read)
	}
}
