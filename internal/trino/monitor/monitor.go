// Package monitor is the Trino cluster monitor Lens reads (#20): the query
// list and cluster stats of a coordinator. It is a Trino-specific extension,
// not part of the engine contract.
package monitor

import (
	"context"

	"github.com/maltzsama/baleia/internal/policy"
	"github.com/maltzsama/baleia/internal/trino"
	"github.com/maltzsama/baleia/internal/trino/ui"
)

// QueryInfo is one entry of Trino's query list.
type QueryInfo = trino.QueryInfo

// ClusterStats is the coordinator's cluster summary.
type ClusterStats = trino.ClusterStats

// ClusterNodesSQL is the statement the cluster poller runs; Lens excludes it
// from user activity.
const ClusterNodesSQL = trino.ClusterNodesSQL

// UIReader is the coordinator's UI API; *ui.Client implements it.
type UIReader interface {
	Stats(ctx context.Context) (*ui.Stats, error)
	Workers(ctx context.Context) ([]ui.Worker, error)
}

// Monitor reads a coordinator's runtime state.
type Monitor struct {
	c  *trino.Client
	ui UIReader
}

// New returns a monitor over a client built at a wiring site.
func New(c *trino.Client) *Monitor { return &Monitor{c: c} }

// WithUI makes the monitor read the cluster from the coordinator's UI API when
// it can (#1336), and from the REST API when it cannot.
func (m *Monitor) WithUI(u UIReader) *Monitor {
	m.ui = u
	return m
}

// ListQueries returns the coordinator's query list.
func (m *Monitor) ListQueries(ctx context.Context) ([]QueryInfo, error) { return m.c.ListQueries(ctx) }

// GetQuery returns one query's detail: the timeline, spilled bytes and the
// per-input-table reads the list omits (#407, #532).
func (m *Monitor) GetQuery(ctx context.Context, queryID string) (*QueryInfo, error) {
	return m.c.GetQuery(ctx, queryID)
}

// ClusterStats returns the coordinator's cluster summary. With the UI API
// available it is what the Trino UI shows, in two or more cheap requests and
// without listing every query; otherwise it is the summary the REST API allows
// (query counts from /v1/query, the node count from system.runtime.nodes), and
// the fields only the UI has stay nil.
func (m *Monitor) ClusterStats(ctx context.Context) (*ClusterStats, error) {
	if m.ui != nil {
		// Any failure falls back to REST: ui.ErrUnavailable is the expected
		// answer of a coordinator without a usable UI, and anything else may
		// be a blip that the REST path reports as an engine that is down.
		if cs, err := m.uiStats(ctx); err == nil {
			return cs, nil
		}
	}
	return m.c.GetClusterStats(ctx)
}

func (m *Monitor) uiStats(ctx context.Context) (*ClusterStats, error) {
	stats, err := m.ui.Stats(ctx)
	if err != nil {
		return nil, err
	}
	drivers, processors := stats.RunningDrivers, stats.TotalAvailableProcessors
	reserved := int64(stats.ReservedMemory)
	rows, bytes, cpu := stats.TotalInputRows, stats.TotalInputBytes, stats.TotalCPUTimeSecs
	cs := &ClusterStats{
		RunningQueries: stats.RunningQueries, QueuedQueries: stats.QueuedQueries,
		BlockedQueries: stats.BlockedQueries, ActiveWorkers: stats.ActiveWorkers,
		RunningDrivers: &drivers, TotalProcessors: &processors, ReservedMemoryBytes: &reserved,
		InputRowsTotal: &rows, InputBytesTotal: &bytes, CPUSecondsTotal: &cpu,
	}
	// The node list is best effort: the totals above are worth keeping when it
	// cannot be read.
	if nodes, err := m.ui.Workers(ctx); err == nil {
		cs.Workers, cs.TotalMemoryBytes, cs.FreeMemoryBytes = workerStats(nodes)
	}
	return cs, nil
}

// workerStats maps the nodes and sums their memory pools into the cluster's
// total and free memory; the sums stay nil when no node reported a pool.
func workerStats(nodes []ui.Worker) (workers []trino.WorkerStats, total, free *int64) {
	var sumTotal, sumFree int64
	var pools int
	for _, n := range nodes {
		w := trino.WorkerStats{
			NodeID: n.NodeID, NodeIP: n.NodeIP, Version: n.NodeVersion,
			Coordinator: n.Coordinator, State: n.State,
		}
		if st := n.Status; st != nil {
			w.Reported = true
			w.UptimeSeconds = int64(st.Uptime.Seconds())
			w.Processors = st.Processors
			w.ProcessCPU, w.SystemCPU = st.ProcessCPULoad, st.SystemCPULoad
			w.HeapUsed, w.HeapAvailable, w.NonHeapUsed = st.HeapUsed, st.HeapAvailable, st.NonHeapUsed
			w.PoolMax, w.PoolReserved, w.PoolFree = st.Pool.MaxBytes, st.Pool.ReservedBytes, st.Pool.FreeBytes
			sumTotal += st.Pool.MaxBytes
			sumFree += st.Pool.FreeBytes
			pools++
		}
		workers = append(workers, w)
	}
	if pools > 0 {
		total, free = &sumTotal, &sumFree
	}
	return workers, total, free
}

// Observable reports whether a statement belongs in the query snapshots.
// Catalog DDL is infrastructure, not user activity, and it can carry
// credentials in clear (I4, CR-017); the cluster poller's own statement is
// not user activity either. The poller and the event ingestion (#406) both
// apply it.
func Observable(sql string) bool {
	return !policy.IsCatalogDDL(sql) && sql != ClusterNodesSQL
}

// SnapshotState maps a Trino query state to a snapshot state: running,
// finished or failed.
func SnapshotState(trinoState string) string {
	switch trinoState {
	case "FINISHED":
		return "finished"
	case "FAILED":
		return "failed"
	default:
		// RUNNING, QUEUED, PLANNING, STARTING, and anything newer.
		return "running"
	}
}
