package activities

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/metrics"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/temporal/schedules"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
)

// noEngines is the engine source of a deployment with no engine; asking it for
// one is what a poller without a Trino must not do.
type noEngines struct{ asked int }

func (n *noEngines) Get(context.Context, db.UUID) (queryengine.Engine, error) {
	n.asked++
	return nil, queryengine.NewError(queryengine.CodeNotFound, "", "", "engine not found")
}

func (n *noEngines) DefaultTrino(context.Context) (queryengine.Engine, error) {
	n.asked++
	return nil, queryengine.NewError(queryengine.CodeUnavailable, "trino", "", "no default trino engine is configured")
}

// scrape reads the worker's metrics as Prometheus does.
func scrape(reg *metrics.Registry) string {
	rec := httptest.NewRecorder()
	reg.Handler("").ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	return rec.Body.String()
}

func passRecorded(reg *metrics.Registry, schedule string) bool {
	return strings.Contains(scrape(reg), `baleia_schedule_last_success_timestamp_seconds{schedule="`+schedule+`"}`)
}

// TestNoTrino_PassesDoNothingAndCount: without a Trino the pollers and the
// test-catalog sweep succeed without looking for an engine, and their schedules
// do not look stale (#1425).
//
//nolint:paralleltest // swaps the package's defaultActivities
func TestNoTrino_PassesDoNothingAndCount(t *testing.T) {
	before := defaultActivities
	defer func() { defaultActivities = before }()

	for _, tt := range []struct {
		schedule string
		activity any
		args     []any
	}{
		{schedules.LensQueryPoller, LensPollTrinoQueries, []any{LensPollTrinoQueriesParams{}}},
		{schedules.LensClusterPoller, LensPollTrinoCluster, []any{LensPollTrinoClusterParams{}}},
		{schedules.EphemeralCatalogSweeper, SweepEphemeralCatalogs, nil},
	} {
		t.Run(tt.schedule, func(t *testing.T) {
			engines := &noEngines{}
			reg := metrics.New("worker")
			a := &Activities{engines: engines, logger: slog.New(slog.DiscardHandler)}
			a.SetLensMonitor(nil)
			a.SetMetrics(reg)
			defaultActivities = a

			var ts testsuite.WorkflowTestSuite
			env := ts.NewTestActivityEnvironment()
			env.RegisterActivity(tt.activity)
			if _, err := env.ExecuteActivity(tt.activity, tt.args...); err != nil {
				t.Fatalf("pass: %v", err)
			}
			if engines.asked != 0 {
				t.Errorf("asked for an engine %d times", engines.asked)
			}
			if !passRecorded(reg, tt.schedule) {
				t.Errorf("no successful pass recorded for %s", tt.schedule)
			}
		})
	}
}

// noDefaultQuerier is a store with no default Trino engine.
type noDefaultQuerier struct {
	*retrieverFakeQuerier
	code string
}

func (q noDefaultQuerier) GetDefaultTrinoEngine(context.Context) (db.GetDefaultTrinoEngineRow, error) {
	return db.GetDefaultTrinoEngineRow{}, db.ErrNoRows
}

func (q *noDefaultQuerier) UpdateRetrieverRefreshHistory(ctx context.Context, arg db.UpdateRetrieverRefreshHistoryParams) error {
	if arg.ErrorCode != nil {
		q.code = *arg.ErrorCode
	}
	return q.retrieverFakeQuerier.UpdateRetrieverRefreshHistory(ctx, arg)
}

//nolint:paralleltest // swaps the package's defaultActivities
func TestRetrieverRefresh_NoDefaultEngine(t *testing.T) {
	before := defaultActivities
	defer func() { defaultActivities = before }()

	q := &noDefaultQuerier{retrieverFakeQuerier: &retrieverFakeQuerier{retriever: fakeRetriever()}}
	engines := &noEngines{}
	defaultActivities = &Activities{dialects: dialect.NewRegistry(), store: q, engines: engines, cfg: &config.Config{}}

	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(RetrieverRefresh, activity.RegisterOptions{Name: "RetrieverRefresh"})
	_, err := env.ExecuteActivity(RetrieverRefresh, RetrieverRefreshParams{RetrieverID: fakeRetriever().ID.String(), RefreshType: "full"})
	if err == nil {
		t.Fatal("expected the refresh to fail")
	}
	if q.historyStatus != "failed" || q.afterStatus != "error" {
		t.Fatalf("history=%q retriever=%q, want failed/error", q.historyStatus, q.afterStatus)
	}
	if q.code != string(queryengine.CodeUnavailable) {
		t.Errorf("error code = %q, want %q", q.code, queryengine.CodeUnavailable)
	}
	const want = "no destination binding and no default Trino engine exists: choose a destination catalog"
	if q.historyError == nil || !strings.Contains(*q.historyError, want) {
		t.Errorf("history error = %v, want it to say %q", q.historyError, want)
	}
}

// failedRunStore records how a maintenance run was closed.
type failedRunStore struct {
	db.Querier
	closed []db.UpdateMaintenanceRunParams
}

func (s *failedRunStore) UpdateMaintenanceRun(_ context.Context, arg db.UpdateMaintenanceRunParams) (db.MaintenanceRun, error) {
	s.closed = append(s.closed, arg)
	return db.MaintenanceRun{}, nil
}

// TestMaintenance_NoDefaultEngine: a run that names no engine where there is no
// default one ends failed, once.
//
//nolint:paralleltest // swaps the package's defaultActivities
func TestMaintenance_NoDefaultEngine(t *testing.T) {
	before := defaultActivities
	defer func() { defaultActivities = before }()

	store := &failedRunStore{}
	defaultActivities = &Activities{store: store, engines: &noEngines{}, logger: slog.New(slog.DiscardHandler)}

	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestActivityEnvironment()
	env.RegisterActivity(LensRunMaintenance)
	_, err := env.ExecuteActivity(LensRunMaintenance, LensRunMaintenanceParams{
		RunID: "11111111-1111-1111-1111-111111111111", Catalog: "c", Namespace: "n", Table: "t",
	})
	if err == nil {
		t.Fatal("expected the run to fail")
	}
	if len(store.closed) != 1 || store.closed[0].Status != "failed" || store.closed[0].ErrorMessage == nil ||
		!strings.Contains(*store.closed[0].ErrorMessage, "no default trino engine") {
		t.Fatalf("run closed as %+v", store.closed)
	}
}
