package activities

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	qtrino "github.com/maltzsama/baleia/internal/queryengine/trino"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	"github.com/maltzsama/baleia/internal/trino/monitor"
	"gorm.io/gorm"
)

// clusterEngine is the default engine under its real id, so the sample it
// records belongs to a row of the engines table.
type clusterEngine struct {
	*qtrino.Engine
	id string
}

func (e *clusterEngine) ID() string { return e.id }

func (e *clusterEngine) Get(context.Context, db.UUID) (queryengine.Engine, error) { return e, nil }

func (e *clusterEngine) DefaultTrino(context.Context) (queryengine.Engine, error) { return e, nil }

// scriptedMonitor answers ClusterStats with what a test sets.
type scriptedMonitor struct {
	lensMonitor
	stats *monitor.ClusterStats
	err   error
}

func (m scriptedMonitor) ClusterStats(context.Context) (*monitor.ClusterStats, error) {
	return m.stats, m.err
}

func clusterPollFixture(t *testing.T) (*Activities, *repo.Repo, *gorm.DB, db.UUID) {
	t.Helper()
	gdb := testdb.New(t)
	store := repo.New(gdb)
	user := seedUser(t, gdb, "cluster", "cluster@poll.test")
	engineID := seedEngine(t, gdb, "cluster-e", seedConnection(t, gdb, "cluster-c", user), user)
	a := &Activities{
		store: store, logger: slog.New(slog.DiscardHandler),
		engines: &clusterEngine{Engine: testTrino, id: repo.UUIDString(engineID)},
	}
	return a, store, gdb, engineID
}

// TestLensPollTrinoCluster_StoresWhatTheUIReports: the sample keeps the UI-only
// figures, and a REST-only sample keeps them empty rather than zero (#1336).
func TestLensPollTrinoCluster_StoresWhatTheUIReports(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, store, _, engineID := clusterPollFixture(t)

	drivers, procs := 7, 32
	reserved, rows, bytes := int64(2048), int64(1000), int64(5000)
	cpu := 12.5
	total, free := int64(4000), int64(3400)
	a.monitor = scriptedMonitor{stats: &monitor.ClusterStats{
		RunningQueries: 2, ActiveWorkers: 2, TotalMemoryBytes: &total, FreeMemoryBytes: &free,
		RunningDrivers: &drivers, TotalProcessors: &procs, ReservedMemoryBytes: &reserved,
		InputRowsTotal: &rows, InputBytesTotal: &bytes, CPUSecondsTotal: &cpu,
	}}
	if err := a.lensPollTrinoCluster(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetLatestClusterSnapshotByEngine(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	if got.RunningDrivers == nil || *got.RunningDrivers != 7 || *got.TotalProcessors != 32 ||
		*got.ReservedMemoryBytes != 2048 || *got.InputRowsTotal != 1000 || *got.InputBytesTotal != 5000 ||
		*got.CPUSecondsTotal != 12.5 || *got.TotalMemoryBytes != 4000 || *got.FreeMemoryBytes != 3400 {
		t.Fatalf("snapshot = %+v", got)
	}

	// The REST fallback reports none of them.
	a.monitor = scriptedMonitor{stats: &monitor.ClusterStats{RunningQueries: 1, ActiveWorkers: 1}}
	if err := a.lensPollTrinoCluster(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = store.GetLatestClusterSnapshotByEngine(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	if got.RunningDrivers != nil || got.ReservedMemoryBytes != nil || got.InputRowsTotal != nil || got.CPUSecondsTotal != nil {
		t.Fatalf("a REST-only sample holds UI figures: %+v", got)
	}
}

// TestLensPollTrinoCluster_PrunesOldSamples: samples past their retention are
// removed, at most once an hour, and a failed monitor read removes nothing.
func TestLensPollTrinoCluster_PrunesOldSamples(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, store, gdb, engineID := clusterPollFixture(t)
	a.monitor = scriptedMonitor{stats: &monitor.ClusterStats{ActiveWorkers: 1}}

	old := model.ClusterSnapshot{
		ID: model.UUID(repo.NewUUID()), EngineID: model.UUID(repo.UUIDString(engineID)),
		CapturedAt: time.Now().Add(-8 * 24 * time.Hour).UTC(),
	}
	if err := gdb.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	healthy := a.monitor
	a.monitor = scriptedMonitor{err: errors.New("down")}
	if err := a.lensPollTrinoCluster(ctx); err == nil {
		t.Fatal("a failed read should fail the pass")
	}
	a.monitor = healthy
	if n := countSnapshots(t, store, engineID); n != 1 {
		t.Fatalf("snapshots after a failed pass = %d, want the old one only", n)
	}

	if err := a.lensPollTrinoCluster(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countSnapshots(t, store, engineID); n != 1 {
		t.Fatalf("snapshots after the pass = %d, want the new one only", n)
	}

	// An hour has not passed: an old sample added now survives the next pass.
	again := old
	again.ID = model.UUID(repo.NewUUID())
	if err := gdb.Create(&again).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.lensPollTrinoCluster(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countSnapshots(t, store, engineID); n != 3 {
		t.Fatalf("snapshots = %d, want 3: pruning runs at most once an hour", n)
	}
}

func countSnapshots(t *testing.T, store *repo.Repo, engineID db.UUID) int {
	t.Helper()
	rows, err := store.ListClusterSnapshotsByEngine(context.Background(), db.ListClusterSnapshotsByEngineParams{
		EngineID: engineID, Lim: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}
