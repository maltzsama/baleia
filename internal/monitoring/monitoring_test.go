package monitoring

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/trino"
)

func newID() db.UUID { return db.UUID{Bytes: uuid.New(), Valid: true} }

type fakeStore struct {
	// Policies is not used by these tests (see policies_test.go).
	Policies
	bindings  []db.CatalogBinding
	queries   db.ListTrinoQuerySnapshotsByEngineParams
	snapshot  error
	failed    []db.UpdateMaintenanceRunParams
	clusterTo db.Timestamptz
}

func (f *fakeStore) ListEngines(context.Context) ([]db.Engine, error) { return nil, nil }

func (f *fakeStore) GetLatestClusterSnapshotByEngine(context.Context, db.UUID) (db.ClusterSnapshot, error) {
	return db.ClusterSnapshot{}, db.ErrNoRows
}

func (f *fakeStore) ListClusterSnapshotsByEngine(_ context.Context, arg db.ListClusterSnapshotsByEngineParams) ([]db.ClusterSnapshot, error) {
	f.clusterTo = arg.FromTime
	return nil, nil
}

func (f *fakeStore) ListTrinoQuerySnapshotsByEngine(_ context.Context, arg db.ListTrinoQuerySnapshotsByEngineParams) ([]db.TrinoQuerySnapshot, error) {
	f.queries = arg
	return nil, nil
}

func (f *fakeStore) GetTrinoQuerySnapshotByEngine(context.Context, db.GetTrinoQuerySnapshotByEngineParams) (db.TrinoQuerySnapshot, error) {
	return db.TrinoQuerySnapshot{}, f.snapshot
}

func (f *fakeStore) GetCatalogByID(context.Context, db.UUID) (db.Catalog, error) {
	return db.Catalog{}, db.ErrNoRows
}

func (f *fakeStore) ListTableHealthByCatalog(context.Context, db.ListTableHealthByCatalogParams) ([]db.TableHealthSnapshot, error) {
	return nil, nil
}

func (f *fakeStore) ListBindingsByCatalog(context.Context, db.UUID) ([]db.CatalogBinding, error) {
	return f.bindings, nil
}

func (f *fakeStore) ListMaintenanceRuns(context.Context, db.ListMaintenanceRunsParams) ([]db.MaintenanceRun, error) {
	return nil, nil
}

func (f *fakeStore) CreateMaintenanceRun(_ context.Context, arg db.CreateMaintenanceRunParams) (db.MaintenanceRun, error) {
	return db.MaintenanceRun{ID: newID(), BindingID: arg.BindingID, Retention: arg.Retention}, nil
}

func (f *fakeStore) UpdateMaintenanceRun(_ context.Context, arg db.UpdateMaintenanceRunParams) (db.MaintenanceRun, error) {
	f.failed = append(f.failed, arg)
	return db.MaintenanceRun{}, nil
}

func TestClusterWindow(t *testing.T) {
	t.Parallel()
	cases := map[string]time.Duration{
		"5m":       5 * time.Minute,
		"1h":       time.Hour,
		"6h":       6 * time.Hour,
		"24h":      24 * time.Hour,
		"90m":      90 * time.Minute,
		"36h":      36 * time.Hour,
		"7d":       7 * 24 * time.Hour,
		"1m":       time.Minute,
		"31d":      time.Hour,
		"":         time.Hour,
		"nonsense": time.Hour,
	}
	for window, want := range cases {
		st := &fakeStore{}
		before := time.Now()
		if _, err := New(st).Cluster(context.Background(), newID(), window); err != nil {
			t.Fatalf("%q: %v", window, err)
		}
		got := before.Sub(st.clusterTo.Time)
		if got < want-time.Minute || got > want+time.Minute {
			t.Errorf("%q: from = %v ago, want %v", window, got, want)
		}
	}
}

func TestQueries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := &fakeStore{}
	s := New(st)
	if _, err := s.Queries(ctx, newID(), QueryFilter{}); err != nil || st.queries.Lim != DefaultQueries || st.queries.UserName != nil {
		t.Errorf("defaults = %+v, %v", st.queries, err)
	}
	if _, err := s.Queries(ctx, newID(), QueryFilter{Sort: "cpu_ms"}); err != nil || st.queries.Sort != "cpu_ms" {
		t.Errorf("sort = %q, %v; want it passed to the store", st.queries.Sort, err)
	}
	huge := math.MaxInt32 + 10
	_, _ = s.Queries(ctx, newID(), QueryFilter{Offset: &huge})
	if st.queries.Off != math.MaxInt32 {
		t.Errorf("offset = %d; an out-of-range offset saturates instead of wrapping", st.queries.Off)
	}

	st.snapshot = db.ErrNoRows
	if _, err := s.Query(ctx, newID(), "q"); !errors.Is(err, ErrQueryNotFound) {
		t.Errorf("unknown query = %v", err)
	}
	st.snapshot = errors.New("connection reset")
	if _, err := s.Query(ctx, newID(), "q"); !errors.Is(err, st.snapshot) {
		t.Errorf("failed lookup = %v, want it returned", err)
	}
	if _, err := s.Catalog(ctx, newID()); !errors.Is(err, ErrCatalogNotFound) {
		t.Errorf("unknown catalog = %v", err)
	}
}

func TestPrepare(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	capableEngine := newID()
	st := &fakeStore{bindings: []db.CatalogBinding{
		{ID: newID(), EngineID: newID(), Enabled: true},
		{ID: newID(), EngineID: capableEngine, Enabled: true},
		{ID: newID(), EngineID: capableEngine},
	}}
	s := New(st)
	capable := func(_ context.Context, id db.UUID) bool { return id == capableEngine }
	week := " 7d "

	var inv *InvalidError
	for name, m := range map[string]Maintenance{
		"no operations":     {},
		"unknown operation": {Operations: []string{"vacuum"}},
		"no retention":      {Operations: []string{"expire_snapshots"}},
	} {
		if _, err := s.Prepare(ctx, m, capable); !errors.As(err, &inv) {
			t.Errorf("%s = %v, want an InvalidError", name, err)
		}
	}
	plan, err := s.Prepare(ctx, Maintenance{Operations: []string{"expire_snapshots"}, Retention: &week}, capable)
	if err != nil || plan.Binding.ID != st.bindings[1].ID || plan.Retention != "7d" {
		t.Fatalf("Prepare = %+v, %v; want the capable binding and a trimmed retention", plan, err)
	}
	if _, err := s.Prepare(ctx, Maintenance{Operations: []string{"optimize"}}, func(context.Context, db.UUID) bool { return false }); !errors.Is(err, ErrNoCapableBinding) {
		t.Errorf("no capable binding = %v", err)
	}

	explicit := st.bindings[1].ID
	if plan, err := s.Prepare(ctx, Maintenance{Operations: []string{"optimize"}, Binding: &explicit}, capable); err != nil || plan.Binding.EngineID != capableEngine {
		t.Errorf("explicit capable binding = %+v, %v", plan.Binding, err)
	}
	for name, id := range map[string]db.UUID{
		"binding of another catalog": newID(),
		"disabled binding":           st.bindings[2].ID,
	} {
		if _, err := s.Prepare(ctx, Maintenance{Operations: []string{"optimize"}, Binding: &id}, capable); !errors.As(err, &inv) {
			t.Errorf("%s = %v, want an InvalidError", name, err)
		}
	}
	incapable := st.bindings[0].ID
	if _, err := s.Prepare(ctx, Maintenance{Operations: []string{"optimize"}, Binding: &incapable}, capable); !errors.Is(err, ErrNoCapableBinding) {
		t.Errorf("explicit incapable binding = %v, want ErrNoCapableBinding", err)
	}

	run, err := s.Record(ctx, Plan{Maintenance: Maintenance{Operations: []string{"optimize"}}, Binding: plan.Binding}, db.UUID{}, "maintenance-1")
	if err != nil || run.Retention != nil {
		t.Errorf("Record = %+v, %v; an empty retention is stored as NULL", run, err)
	}
	s.Fail(ctx, run.ID, errors.New("temporal down"))
	if len(st.failed) != 1 || st.failed[0].Status != "failed" || *st.failed[0].ErrorCode != "workflow_start_failed" {
		t.Errorf("Fail = %+v", st.failed)
	}
}

func TestDownsample(t *testing.T) {
	t.Parallel()
	series := func(n int) []db.ClusterSnapshot {
		out := make([]db.ClusterSnapshot, n)
		for i := range out {
			out[i].ActiveWorkers = int32(i)
		}
		return out
	}
	t.Run("a short series is kept whole", func(t *testing.T) {
		t.Parallel()
		if got := Downsample(series(5), 300); len(got) != 5 {
			t.Fatalf("len = %d, want 5", len(got))
		}
	})
	t.Run("a long series is thinned, oldest first, ending at the newest sample", func(t *testing.T) {
		t.Parallel()
		in := series(20000)
		got := Downsample(in, MaxClusterPoints)
		if len(got) != MaxClusterPoints {
			t.Fatalf("len = %d, want %d", len(got), MaxClusterPoints)
		}
		if got[len(got)-1].ActiveWorkers != 19999 {
			t.Fatalf("the newest sample was dropped: last = %d", got[len(got)-1].ActiveWorkers)
		}
		for i := 1; i < len(got); i++ {
			if got[i].ActiveWorkers <= got[i-1].ActiveWorkers {
				t.Fatalf("not oldest first at %d", i)
			}
		}
	})
}

func TestCluster_RatesSeeAResetThinningWouldHide(t *testing.T) {
	t.Parallel()
	t0 := time.Now().Add(-time.Hour)
	total := func(v int64) *int64 { return &v }
	// 600 samples; the total climbs, resets to 0 on an odd index the thinning
	// drops, and climbs past its old value.
	rows := make([]db.ClusterSnapshot, 600)
	for i := range rows {
		v := int64(i * 10)
		if i >= 301 {
			v = int64((i - 300) * 10)
		}
		rows[i] = db.ClusterSnapshot{
			ID:             newID(),
			CapturedAt:     db.Timestamptz{Time: t0.Add(time.Duration(i) * time.Second), Valid: true},
			InputRowsTotal: total(v),
		}
	}
	rates := SeriesRates(rows)
	if rates[301].RowsPerSecond != nil {
		t.Fatalf("a reset has a rate: %v", *rates[301].RowsPerSecond)
	}
	kept := ThinRates(rows, rates, MaxClusterPoints)
	if len(kept) != MaxClusterPoints {
		t.Fatalf("kept = %d", len(kept))
	}
}

// All the work happens in one interval; thinning keeps it, spread over the
// bucket it falls in, instead of dropping it with the sample.
func TestThinRates_KeepsActivity(t *testing.T) {
	t.Parallel()
	t0 := time.Now().Add(-time.Hour)
	total := func(v int64) *int64 { return &v }
	rows := make([]db.ClusterSnapshot, 600)
	for i := range rows {
		v := int64(0)
		if i >= 300 {
			v = 3000
		}
		rows[i] = db.ClusterSnapshot{
			CapturedAt:     db.Timestamptz{Time: t0.Add(time.Duration(i) * time.Second), Valid: true},
			InputRowsTotal: total(v),
		}
	}
	var busy int
	for _, r := range ThinRates(rows, SeriesRates(rows), MaxClusterPoints) {
		if r.RowsPerSecond != nil && *r.RowsPerSecond > 0 {
			busy++
		}
	}
	if busy != 1 {
		t.Fatalf("buckets with activity = %d, want 1", busy)
	}
}

// The JVM answers a negative load when it has none to report.
func TestWorkerOf_UnavailableLoadIsNil(t *testing.T) {
	t.Parallel()
	got := workerOf(trino.WorkerStats{NodeID: "w", Reported: true, ProcessCPU: -1, SystemCPU: 0.5})
	if got.ProcessCPU != nil || got.SystemCPU == nil || *got.SystemCPU != 0.5 {
		t.Fatalf("loads = %v / %v, want none / 0.5", got.ProcessCPU, got.SystemCPU)
	}
}
