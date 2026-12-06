package monitor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/trino"
	"github.com/maltzsama/baleia/internal/trino/ui"
)

// TestObservable: user statements are observed; catalog DDL and the cluster
// poller's own statement are not (I4/CR-017, #406).
func TestObservable(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]bool{
		"SELECT count(*) FROM orders":                                          true,
		"CREATE CATALOG lake USING iceberg WITH (\"s3.aws-secret-key\" = 'x')": false,
		"DROP CATALOG lake":                                                    false,
		ClusterNodesSQL:                                                        false,
	} {
		if got := Observable(sql); got != want {
			t.Errorf("Observable(%q) = %v, want %v", sql, got, want)
		}
	}
}

func TestSnapshotState(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"FINISHED": "finished", "FAILED": "failed", "RUNNING": "running", "QUEUED": "running", "PLANNING": "running",
	} {
		if got := SnapshotState(in); got != want {
			t.Errorf("SnapshotState(%q) = %q, want %q", in, got, want)
		}
	}
}

type fakeUI struct {
	stats      *ui.Stats
	statsErr   error
	nodes      []ui.Worker
	workersErr error
}

func (f fakeUI) Stats(context.Context) (*ui.Stats, error)     { return f.stats, f.statsErr }
func (f fakeUI) Workers(context.Context) ([]ui.Worker, error) { return f.nodes, f.workersErr }

// restServer counts the requests the REST path makes and answers 500, so a
// test sees both whether it was used and that its failure surfaces.
func restServer(t *testing.T) (*trino.Client, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	return trino.NewWithHTTPClient(srv.URL, "svc", srv.Client()), &hits
}

func TestMonitor_ClusterStats_FromTheUI(t *testing.T) {
	t.Parallel()
	c, hits := restServer(t)
	m := New(c).WithUI(fakeUI{
		stats: &ui.Stats{
			RunningQueries: 2, BlockedQueries: 1, QueuedQueries: 3, ActiveWorkers: 2, RunningDrivers: 7,
			TotalAvailableProcessors: 32, ReservedMemory: 2048, TotalInputRows: 100, TotalInputBytes: 500, TotalCPUTimeSecs: 1.5,
		},
		nodes: []ui.Worker{
			{NodeID: "coord", Coordinator: true, State: "active", Status: &ui.Status{
				Uptime: time.Hour, Processors: 16, HeapUsed: 10, HeapAvailable: 40,
				Pool: ui.Pool{MaxBytes: 1000, ReservedBytes: 100, FreeBytes: 900},
			}},
			{NodeID: "w1", State: "active", Status: &ui.Status{Pool: ui.Pool{MaxBytes: 3000, ReservedBytes: 500, FreeBytes: 2500}}},
			{NodeID: "w2", State: "active"}, // status not read
		},
	})
	got, err := m.ClusterStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatalf("the REST API was called %d times; the UI answered", hits.Load())
	}
	if got.RunningQueries != 2 || got.QueuedQueries != 3 || got.BlockedQueries != 1 || got.ActiveWorkers != 2 {
		t.Fatalf("counts = %+v", got)
	}
	if got.RunningDrivers == nil || *got.RunningDrivers != 7 || *got.TotalProcessors != 32 || *got.ReservedMemoryBytes != 2048 {
		t.Fatalf("ui fields = %+v", got)
	}
	if *got.InputRowsTotal != 100 || *got.InputBytesTotal != 500 || *got.CPUSecondsTotal != 1.5 {
		t.Fatalf("cumulative = %+v", got)
	}
	// Memory is the sum of the pools that were read.
	if got.TotalMemoryBytes == nil || *got.TotalMemoryBytes != 4000 || *got.FreeMemoryBytes != 3400 {
		t.Fatalf("memory = %v / %v", got.TotalMemoryBytes, got.FreeMemoryBytes)
	}
	if len(got.Workers) != 3 || !got.Workers[0].Reported || got.Workers[0].UptimeSeconds != 3600 || got.Workers[2].Reported {
		t.Fatalf("workers = %+v", got.Workers)
	}
}

// The node list is best effort: its failure keeps the totals and leaves the
// memory and the workers unreported.
func TestMonitor_ClusterStats_WorkersFail(t *testing.T) {
	t.Parallel()
	c, _ := restServer(t)
	m := New(c).WithUI(fakeUI{stats: &ui.Stats{RunningQueries: 1}, workersErr: errors.New("boom")})
	got, err := m.ClusterStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.RunningQueries != 1 || got.Workers != nil || got.TotalMemoryBytes != nil || got.FreeMemoryBytes != nil {
		t.Fatalf("stats = %+v", got)
	}
}

// Without a usable UI the REST path runs, and what only the UI has stays nil.
func TestMonitor_ClusterStats_FallsBackToREST(t *testing.T) {
	t.Parallel()
	for name, uiErr := range map[string]error{
		"unavailable": ui.ErrUnavailable,
		"a blip":      errors.New("connection reset"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, hits := restServer(t)
			m := New(c).WithUI(fakeUI{statsErr: uiErr})
			if _, err := m.ClusterStats(context.Background()); err == nil {
				t.Fatal("the REST failure should surface")
			}
			if hits.Load() == 0 {
				t.Fatal("the REST API was not tried")
			}
		})
	}
}

func TestMonitor_ClusterStats_WithoutUIUsesREST(t *testing.T) {
	t.Parallel()
	c, hits := restServer(t)
	if _, err := New(c).ClusterStats(context.Background()); err == nil || hits.Load() == 0 {
		t.Fatalf("err = %v, hits = %d", err, hits.Load())
	}
}
