// Package monitoring reads what the engines report and runs Iceberg table
// maintenance (#117): cluster snapshots, query snapshots, table health, and
// maintenance runs with their validation and binding choice. The caller
// checks access to the engine or catalog and starts the maintenance
// workflow.
package monitoring

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/trino"
)

// Engines reads engine snapshots; *repo.Repo implements it.
type Engines interface {
	ListEngines(ctx context.Context) ([]db.Engine, error)
	GetLatestClusterSnapshotByEngine(ctx context.Context, engineID db.UUID) (db.ClusterSnapshot, error)
	ListClusterSnapshotsByEngine(ctx context.Context, arg db.ListClusterSnapshotsByEngineParams) ([]db.ClusterSnapshot, error)
	ListTrinoQuerySnapshotsByEngine(ctx context.Context, arg db.ListTrinoQuerySnapshotsByEngineParams) ([]db.TrinoQuerySnapshot, error)
	GetTrinoQuerySnapshotByEngine(ctx context.Context, arg db.GetTrinoQuerySnapshotByEngineParams) (db.TrinoQuerySnapshot, error)
}

// Catalogs reads catalog health and maintenance and records runs;
// *repo.Repo implements it.
type Catalogs interface {
	GetCatalogByID(ctx context.Context, id db.UUID) (db.Catalog, error)
	ListTableHealthByCatalog(ctx context.Context, arg db.ListTableHealthByCatalogParams) ([]db.TableHealthSnapshot, error)
	ListBindingsByCatalog(ctx context.Context, catalogID db.UUID) ([]db.CatalogBinding, error)
	ListMaintenanceRuns(ctx context.Context, arg db.ListMaintenanceRunsParams) ([]db.MaintenanceRun, error)
	CreateMaintenanceRun(ctx context.Context, arg db.CreateMaintenanceRunParams) (db.MaintenanceRun, error)
	UpdateMaintenanceRun(ctx context.Context, arg db.UpdateMaintenanceRunParams) (db.MaintenanceRun, error)
}

// Store is Engines and Catalogs.
type Store interface {
	Engines
	Catalogs
	Policies
}

// Operations are the maintenance operations, in the order they run.
var Operations = []string{"optimize", "expire_snapshots", "remove_orphan_files"}

// RetentionRe is a retention such as 7d, 12h or 30m.
var RetentionRe = regexp.MustCompile(`^[1-9][0-9]{0,4}[dhm]$`)

// Page defaults.
const (
	DefaultQueries     = 20
	DefaultTableHealth = 50
	DefaultRuns        = 20
	// MaxClusterPoints bounds a cluster series: what the page draws.
	MaxClusterPoints = 300
	// maxClusterRows bounds what one window reads before it is thinned to
	// MaxClusterPoints; about a day of samples at the shortest poll interval.
	maxClusterRows = 20000
	// ClusterSnapshotRetention is how long a cluster sample is kept. The poll
	// interval can be as short as 5 seconds (#1335), so samples are pruned
	// rather than kept for ever.
	ClusterSnapshotRetention = 7 * 24 * time.Hour
)

var (
	// ErrQueryNotFound: the engine has no snapshot of the query.
	ErrQueryNotFound = errors.New("query not found")
	// ErrCatalogNotFound: no catalog has the id.
	ErrCatalogNotFound = errors.New("catalog not found")
	// ErrNoCapableBinding: no enabled binding of the catalog supports Iceberg
	// maintenance.
	ErrNoCapableBinding = errors.New("no enabled binding of this catalog supports Iceberg maintenance")
)

// InvalidError says why a maintenance request was refused.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// Service reads monitoring data and records maintenance runs.
type Service struct{ store Store }

// New builds the service.
func New(store Store) *Service { return &Service{store: store} }

// Engines lists every engine; the caller keeps the ones the user may see.
func (s *Service) Engines(ctx context.Context) ([]db.Engine, error) {
	return s.store.ListEngines(ctx)
}

// Cluster is an engine's latest snapshot and its series over a window.
type Cluster struct {
	// Latest is nil when the engine has no snapshot yet.
	Latest *db.ClusterSnapshot
	// LatestRates are the rates of the latest sample against the one before it,
	// the current load; empty with fewer than two samples in the window, or when
	// a poll landed between the two reads and the window does not end at Latest.
	LatestRates Rates
	Series      []db.ClusterSnapshot
	// SeriesRates are the rates of each Series point against the sample read
	// just before it, worked out on every sample of the window before the
	// series is thinned, so a counter reset between two kept points is seen.
	SeriesRates []Rates
}

// Cluster returns an engine's cluster snapshots over window: 5m, 1h (the
// default), 6h, 24h, or any duration between 1m and 30d (for example 90m).
func (s *Service) Cluster(ctx context.Context, engineID db.UUID, window string) (Cluster, error) {
	duration := clusterWindowDuration(window)
	var out Cluster
	if latest, err := s.store.GetLatestClusterSnapshotByEngine(ctx, engineID); err == nil {
		out.Latest = &latest
	}
	rows, err := s.store.ListClusterSnapshotsByEngine(ctx, db.ListClusterSnapshotsByEngineParams{
		EngineID: engineID,
		FromTime: db.Timestamptz{Time: time.Now().Add(-duration), Valid: true},
		Lim:      maxClusterRows,
	})
	if err != nil {
		return Cluster{}, err
	}
	rates := SeriesRates(rows)
	if n := len(rows); n >= 2 && out.Latest != nil && out.Latest.ID == rows[n-1].ID {
		out.LatestRates = rates[n-1]
	}
	out.Series, out.SeriesRates = Downsample(rows, MaxClusterPoints), ThinRates(rows, rates, MaxClusterPoints)
	return out, nil
}

// Workers is the node list of an engine's latest cluster sample.
type Workers struct {
	// CapturedAt is when the sample was taken; the zero time with no sample.
	CapturedAt time.Time
	// Reported is false when the coordinator's UI API did not report the nodes
	// (it is disabled, or it authenticates another way), or when no sample
	// exists yet.
	Reported bool
	Items    []Worker
}

// Worker is one node as the monitoring page shows it. The load fractions are
// nil when the node's JVM had none to report.
type Worker struct {
	NodeID, NodeIP, Version, State string
	Coordinator, Reported          bool
	UptimeSeconds                  int64
	Processors                     int
	ProcessCPU, SystemCPU          *float64
	HeapUsed, HeapAvailable        int64
	NonHeapUsed                    int64
	PoolMax, PoolReserved          int64
	PoolFree                       int64
}

func workerOf(w trino.WorkerStats) Worker {
	out := Worker{
		NodeID: w.NodeID, NodeIP: w.NodeIP, Version: w.Version, State: w.State,
		Coordinator: w.Coordinator, Reported: w.Reported, UptimeSeconds: w.UptimeSeconds,
		Processors: w.Processors, HeapUsed: w.HeapUsed, HeapAvailable: w.HeapAvailable,
		NonHeapUsed: w.NonHeapUsed, PoolMax: w.PoolMax, PoolReserved: w.PoolReserved, PoolFree: w.PoolFree,
	}
	if w.ProcessCPU >= 0 {
		out.ProcessCPU = &w.ProcessCPU
	}
	if w.SystemCPU >= 0 {
		out.SystemCPU = &w.SystemCPU
	}
	return out
}

// Workers returns the nodes of an engine's latest cluster sample.
func (s *Service) Workers(ctx context.Context, engineID db.UUID) (Workers, error) {
	latest, err := s.store.GetLatestClusterSnapshotByEngine(ctx, engineID)
	if errors.Is(err, db.ErrNoRows) {
		return Workers{}, nil
	}
	if err != nil {
		return Workers{}, err
	}
	out := Workers{CapturedAt: latest.CapturedAt.Time}
	var payload trino.ClusterStats
	if json.Unmarshal(latest.RawPayload, &payload) == nil && len(payload.Workers) > 0 {
		out.Reported = true
		for _, w := range payload.Workers {
			out.Items = append(out.Items, workerOf(w))
		}
	}
	return out, nil
}

// Downsample thins a series to at most limit points, oldest first, keeping the
// last sample of each equal-sized run and always the newest one. The totals in
// a sample are cumulative, so a rate between two kept points is the mean rate
// over everything between them.
func Downsample[T any](rows []T, limit int) []T {
	if limit <= 0 || len(rows) <= limit {
		return rows
	}
	out := make([]T, 0, limit)
	for i := 1; i <= limit; i++ {
		out = append(out, rows[i*len(rows)/limit-1])
	}
	return out
}

// The window bounds a custom duration: shorter than a minute is noise and
// longer than 30 days is more than any sample is kept for.
const (
	clusterMinWindow = time.Minute
	clusterMaxWindow = 30 * 24 * time.Hour
)

// clusterWindowDuration maps a window value to a duration; an unknown or
// out-of-range value falls back to the 1h default. It accepts a Go duration
// (90m, 36h) or a whole number of days (7d).
func clusterWindowDuration(window string) time.Duration {
	var d time.Duration
	if days, ok := strings.CutSuffix(window, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return time.Hour
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		parsed, err := time.ParseDuration(window)
		if err != nil {
			return time.Hour
		}
		d = parsed
	}
	if d < clusterMinWindow || d > clusterMaxWindow {
		return time.Hour
	}
	return d
}

// QueryFilter narrows a query list. A nil UserName lists every user's
// queries; a nil Limit is DefaultQueries.
type QueryFilter struct {
	UserName *string
	State    *string
	Q        *string
	// Sort is "elapsed_ms" or "cpu_ms"; empty orders newest first.
	Sort   string
	Limit  *int
	Offset *int
}

// Queries lists an engine's query snapshots.
func (s *Service) Queries(ctx context.Context, engineID db.UUID, f QueryFilter) ([]db.TrinoQuerySnapshot, error) {
	limit, offset := page(f.Limit, f.Offset, DefaultQueries)
	return s.store.ListTrinoQuerySnapshotsByEngine(ctx, db.ListTrinoQuerySnapshotsByEngineParams{
		EngineID: engineID, UserName: f.UserName, Q: f.Q, State: f.State, Sort: f.Sort, Lim: limit, Off: offset,
	})
}

// Query returns one query snapshot of an engine.
func (s *Service) Query(ctx context.Context, engineID db.UUID, queryID string) (db.TrinoQuerySnapshot, error) {
	q, err := s.store.GetTrinoQuerySnapshotByEngine(ctx, db.GetTrinoQuerySnapshotByEngineParams{EngineID: engineID, TrinoQueryID: queryID})
	if errors.Is(err, db.ErrNoRows) {
		return db.TrinoQuerySnapshot{}, ErrQueryNotFound
	}
	return q, err
}

// Catalog returns a catalog, before the caller checks access to it.
func (s *Service) Catalog(ctx context.Context, id db.UUID) (db.Catalog, error) {
	c, err := s.store.GetCatalogByID(ctx, id)
	if errors.Is(err, db.ErrNoRows) {
		return db.Catalog{}, ErrCatalogNotFound
	}
	return c, err
}

// HealthFilter narrows table health. A nil Limit is DefaultTableHealth.
type HealthFilter struct {
	Namespace *string
	// Table narrows to one table by its exact name.
	Table    *string
	Needs    *string
	MaxScore *int
	Limit    *int
	Offset   *int
}

// TableHealth lists a catalog's table health snapshots.
func (s *Service) TableHealth(ctx context.Context, catalogID db.UUID, f HealthFilter) ([]db.TableHealthSnapshot, error) {
	limit, offset := page(f.Limit, f.Offset, DefaultTableHealth)
	params := db.ListTableHealthByCatalogParams{CatalogID: catalogID, Ns: f.Namespace, Tbl: f.Table, Needs: f.Needs, Lim: limit, Off: offset}
	if f.MaxScore != nil {
		score := toInt32(*f.MaxScore)
		params.MaxScore = &score
	}
	return s.store.ListTableHealthByCatalog(ctx, params)
}

// RunFilter narrows a catalog's runs; nil fields do not filter.
type RunFilter struct {
	Trigger   *string
	Operation *string
	Status    *string
	Namespace *string
	Table     *string
	Limit     *int
	Offset    *int
}

// Runs lists a catalog's maintenance runs. A nil limit is DefaultRuns.
func (s *Service) Runs(ctx context.Context, catalogID db.UUID, f RunFilter) ([]db.MaintenanceRun, error) {
	lim, off := page(f.Limit, f.Offset, DefaultRuns)
	return s.store.ListMaintenanceRuns(ctx, db.ListMaintenanceRunsParams{
		CatalogID: catalogID, Trigger: f.Trigger, Operation: f.Operation, Status: f.Status,
		Ns: f.Namespace, Tbl: f.Table, Lim: lim, Off: off,
	})
}

// Maintenance is a maintenance request for one table.
type Maintenance struct {
	CatalogID  db.UUID
	Namespace  string
	Table      string
	Operations []string
	// Retention is required by expire_snapshots and remove_orphan_files.
	Retention *string
	// Binding names the binding to run on; nil picks the first capable one.
	Binding   *db.UUID
	StartedBy db.UUID
}

// Capable reports whether an engine supports Iceberg maintenance.
type Capable func(ctx context.Context, engineID db.UUID) bool

// Plan is a validated maintenance run, ready to record.
type Plan struct {
	Maintenance
	// Retention is trimmed; empty when no operation needs it.
	Retention string
	// Binding is the enabled, capable binding of the catalog the run uses:
	// its engine runs the statements under its engine catalog name.
	Binding db.CatalogBinding
}

// Prepare validates m and picks its binding.
func (s *Service) Prepare(ctx context.Context, m Maintenance, capable Capable) (Plan, error) {
	if len(m.Operations) == 0 {
		return Plan{}, &InvalidError{Msg: "operations are required"}
	}
	for _, op := range m.Operations {
		if !slices.Contains(Operations, op) {
			return Plan{}, &InvalidError{Msg: "unknown operation " + op}
		}
	}
	retention := ""
	if m.Retention != nil {
		retention = strings.TrimSpace(*m.Retention)
	}
	needsRetention := slices.Contains(m.Operations, "expire_snapshots") || slices.Contains(m.Operations, "remove_orphan_files")
	if needsRetention && !RetentionRe.MatchString(retention) {
		return Plan{}, &InvalidError{Msg: "retention must match ^[1-9][0-9]{0,4}[dhm]$ for expire_snapshots and remove_orphan_files"}
	}
	plan := Plan{Maintenance: m, Retention: retention}
	bindings, err := s.store.ListBindingsByCatalog(ctx, m.CatalogID)
	if err != nil {
		return Plan{}, err
	}
	if m.Binding != nil {
		i := slices.IndexFunc(bindings, func(b db.CatalogBinding) bool { return b.ID == *m.Binding })
		if i < 0 || !bindings[i].Enabled {
			return Plan{}, &InvalidError{Msg: "binding_id is not an enabled binding of this catalog"}
		}
		if !capable(ctx, bindings[i].EngineID) {
			return Plan{}, ErrNoCapableBinding
		}
		plan.Binding = bindings[i]
		return plan, nil
	}
	for _, b := range bindings {
		if b.Enabled && capable(ctx, b.EngineID) {
			plan.Binding = b
			return plan, nil
		}
	}
	return Plan{}, ErrNoCapableBinding
}

// Record stores a planned run under runID, started as workflowID. The caller
// picks runID so the row, the workflow id and the workflow input share it.
func (s *Service) Record(ctx context.Context, p Plan, runID db.UUID, workflowID string) (db.MaintenanceRun, error) {
	var retention *string
	if p.Retention != "" {
		retention = &p.Retention
	}
	return s.store.CreateMaintenanceRun(ctx, db.CreateMaintenanceRunParams{
		ID: runID, CatalogID: p.CatalogID, BindingID: p.Binding.ID, Namespace: p.Namespace, TableName: p.Table,
		Operations: p.Operations, Retention: retention, StartedBy: p.StartedBy, WorkflowID: workflowID,
	})
}

// Fail marks a run failed because its workflow did not start. It is best
// effort: the caller already has an error to return.
func (s *Service) Fail(ctx context.Context, runID db.UUID, cause error) {
	code, msg := "workflow_start_failed", cause.Error()
	_, _ = s.store.UpdateMaintenanceRun(ctx, db.UpdateMaintenanceRunParams{ID: runID, Status: "failed", ErrorCode: &code, ErrorMessage: &msg})
}

func page(limit, offset *int, def int) (lim, off int32) {
	l, o := def, 0
	if limit != nil {
		l = *limit
	}
	if offset != nil {
		o = *offset
	}
	return toInt32(l), toInt32(o)
}

// toInt32 saturates instead of wrapping.
func toInt32(v int) int32 {
	switch {
	case v > math.MaxInt32:
		return math.MaxInt32
	case v < math.MinInt32:
		return math.MinInt32
	}
	return int32(v)
}
