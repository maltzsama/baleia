package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	credcat "github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/metadata"
	"github.com/maltzsama/baleia/internal/monitoring"
	"github.com/maltzsama/baleia/internal/monitoring/events"
	"github.com/maltzsama/baleia/internal/monitoring/maintenance"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/temporal/schedules"
	"github.com/maltzsama/baleia/internal/trino/monitor"
	"github.com/maltzsama/baleia/internal/workload"
	"go.temporal.io/sdk/activity"
)

// lensMonitor reads the Trino coordinator's runtime state for Lens;
// *trino/monitor.Monitor implements it.
type lensMonitor interface {
	ListQueries(ctx context.Context) ([]monitor.QueryInfo, error)
	GetQuery(ctx context.Context, queryID string) (*monitor.QueryInfo, error)
	ClusterStats(ctx context.Context) (*monitor.ClusterStats, error)
}

// queryProfileWindow bounds the detail fetch: only a recently finished query
// needs it; an older one already has its profile stored (#532).
const queryProfileWindow = 15 * time.Minute

func isTerminalState(state string) bool {
	return state == "FINISHED" || state == "FAILED" || state == "CANCELED"
}

type LensPollTrinoQueriesParams struct{}

func LensPollTrinoQueries(ctx context.Context, params LensPollTrinoQueriesParams) error {
	err := defaultActivities.lensPollTrinoQueries(ctx)
	defaultActivities.passDone(schedules.LensQueryPoller, err)
	return err
}

// SetLensMonitor wires the reader of the default coordinator's runtime state.
// A nil m (no Trino) stays a nil interface, which the pollers test.
func (a *Activities) SetLensMonitor(m *monitor.Monitor) {
	if m != nil {
		a.monitor = m
	}
}

func (a *Activities) lensPollTrinoQueries(ctx context.Context) error {
	if a.monitor == nil {
		return nil // no Trino to poll
	}
	logger := activity.GetLogger(ctx)

	eng, err := a.engines.DefaultTrino(ctx)
	if err != nil {
		return err
	}
	engineID := engineUUID(eng.ID())

	queries, err := a.monitor.ListQueries(ctx)
	if err != nil {
		logger.Error("failed to list trino queries", "err", err)
		return err
	}

	anyActive := false
	for _, listed := range queries {
		// Catalog DDL and the cluster poller's own statement are not user
		// activity (monitor.Observable, I4/CR-017).
		if !monitor.Observable(listed.Query) {
			continue
		}
		q := listed
		createdAt, ok := q.CreatedAt()
		if !ok {
			createdAt = time.Now()
		}
		// The list entry has no timeline; fetch the detail for a query that just
		// finished so its profile is stored (#532). Older ones already have it.
		var detail []byte
		if isTerminalState(q.State) && time.Since(createdAt) < queryProfileWindow {
			if d, derr := a.monitor.GetQuery(ctx, q.QueryID); derr == nil {
				q = *d
				detail, _ = json.Marshal(q)
			}
		}

		var elapsedMs *int32
		var cpuMs *int32
		var errMsg *string

		if v := q.ElapsedMs(); v != nil {
			val := int32(*v)
			elapsedMs = &val
		}
		if v := q.CPUMs(); v != nil {
			val := int32(*v)
			cpuMs = &val
		}
		physBytes := q.PhysicalInputBytes()
		if msg := q.FailureMessage(); msg != "" {
			errMsg = &msg
		}

		rawPayload, _ := json.Marshal(q)

		state := monitor.SnapshotState(q.State)
		if state == "running" {
			anyActive = true
		}
		origin := "trino_direct"

		_, err := a.monitoring().UpsertTrinoQuerySnapshot(ctx, db.UpsertTrinoQuerySnapshotParams{
			TrinoQueryID:       q.QueryID,
			EngineID:           engineID,
			Origin:             origin,
			User:               q.User(),
			State:              state,
			Sql:                q.Query,
			Catalog:            strPtr(q.Catalog()),
			Schema:             strPtr(q.Schema()),
			CreatedAt:          db.Timestamptz{Time: createdAt, Valid: true},
			ElapsedMs:          elapsedMs,
			CpuMs:              cpuMs,
			PhysicalInputBytes: physBytes,
			OutputRows:         nil, // not exposed by Trino's query list
			ErrorMessage:       errMsg,
			RawTrinoPayload:    rawPayload,
		})
		if err != nil {
			logger.Error("failed to upsert query snapshot", "query_id", q.QueryID, "err", err)
		}
		if detail != nil {
			if err := a.monitoring().SetTrinoQueryProfile(ctx, db.SetTrinoQueryProfileParams{
				TrinoQueryID: q.QueryID, RawTrinoPayload: detail,
			}); err != nil {
				logger.Error("failed to store query profile", "query_id", q.QueryID, "err", err)
			}
		}
	}

	// Only notify while queries are active: an idle list does not change, so the
	// poller must not re-trigger clients every 30 s (#733). A query finishing
	// without the event ingester is caught by the client's fallback poll.
	if anyActive {
		if err := events.Notify(ctx, a.notify, uuid.UUID(engineID.Bytes).String(), events.KindQueries); err != nil {
			logger.Warn("monitoring notify failed", "err", err)
		}
	}
	return nil
}

type LensPollTrinoClusterParams struct{}

func LensPollTrinoCluster(ctx context.Context, params LensPollTrinoClusterParams) error {
	err := defaultActivities.lensPollTrinoCluster(ctx)
	defaultActivities.passDone(schedules.LensClusterPoller, err)
	return err
}

func (a *Activities) lensPollTrinoCluster(ctx context.Context) error {
	if a.monitor == nil {
		// No Trino to poll; the samples of one that is gone still expire.
		a.pruneClusterSnapshots(ctx)
		return nil
	}
	eng, err := a.engines.DefaultTrino(ctx)
	if err != nil {
		return err
	}
	stats, err := a.monitor.ClusterStats(ctx)
	if err != nil {
		return err
	}

	totalMem, freeMem := stats.TotalMemoryBytes, stats.FreeMemoryBytes

	rawPayload, _ := json.Marshal(stats)

	engineID := engineUUID(eng.ID())
	_, err = a.monitoring().InsertClusterSnapshot(ctx, db.InsertClusterSnapshotParams{
		EngineID:         engineID,
		ActiveWorkers:    clampInt32(int64(stats.ActiveWorkers)),
		RunningQueries:   clampInt32(int64(stats.RunningQueries)),
		QueuedQueries:    clampInt32(int64(stats.QueuedQueries)),
		BlockedQueries:   clampInt32(int64(stats.BlockedQueries)),
		TotalMemoryBytes: totalMem,
		FreeMemoryBytes:  freeMem,

		ReservedMemoryBytes: stats.ReservedMemoryBytes,
		RunningDrivers:      int32Of(stats.RunningDrivers),
		TotalProcessors:     int32Of(stats.TotalProcessors),
		InputRowsTotal:      stats.InputRowsTotal,
		InputBytesTotal:     stats.InputBytesTotal,
		CPUSecondsTotal:     stats.CPUSecondsTotal,
		RawPayload:          rawPayload,
	})
	if err != nil {
		return err
	}
	a.pruneClusterSnapshots(ctx)
	if a.metrics.monitoring != nil {
		var used *float64
		if totalMem != nil && freeMem != nil && *totalMem > 0 {
			ratio := 1 - float64(*freeMem)/float64(*totalMem)
			used = &ratio
		}
		a.metrics.monitoring.Cluster(eng.Kind(), stats.ActiveWorkers, stats.RunningQueries, stats.QueuedQueries, stats.BlockedQueries, used)
	}
	if err := events.Notify(ctx, a.notify, uuid.UUID(engineID.Bytes).String(), events.KindCluster); err != nil {
		a.logger.WarnContext(ctx, "monitoring notify failed", "err", err)
	}
	a.applyAdaptiveGate(ctx, engineID, stats)
	return nil
}

// int32Of narrows an optional count; nil stays nil.
func int32Of(v *int) *int32 {
	if v == nil || *v < 0 || *v > math.MaxInt32 {
		return nil
	}
	n := int32(*v)
	return &n
}

// clusterPruneEvery is how often a poll pass removes the samples past their
// retention: the poll can run every few seconds, the pruning need not.
const clusterPruneEvery = time.Hour

// pruneClusterSnapshots removes the cluster samples older than their retention
// (monitoring.ClusterSnapshotRetention), at most once an hour. Best effort: a
// failure is logged and tried again on a later pass, and never fails the poll.
func (a *Activities) pruneClusterSnapshots(ctx context.Context) {
	now := time.Now()
	last := a.clusterPrunedAt.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < clusterPruneEvery {
		return
	}
	if !a.clusterPrunedAt.CompareAndSwap(last, now.UnixNano()) {
		return // another pass took it
	}
	pruner, ok := a.store.(clusterPruner)
	if !ok {
		return
	}
	cutoff := now.Add(-monitoring.ClusterSnapshotRetention)
	if _, err := pruner.DeleteClusterSnapshotsBefore(ctx, cutoff); err != nil {
		a.clusterPrunedAt.Store(last) // try again on the next pass
		a.logger.WarnContext(ctx, "prune cluster snapshots", "err", err)
	}
}

// applyAdaptiveGate signals the engine's admission workflow when the latest
// snapshot crosses a threshold (#551, #579). It is best effort: a missing
// workflow (no run has needed admission yet) or a failed signal must not fail
// the Lens poll.
func (a *Activities) applyAdaptiveGate(ctx context.Context, engineID db.UUID, stats *monitor.ClusterStats) {
	if a.temporalClient == nil {
		return
	}
	thresholds := workload.AdaptiveThresholds{
		QueuedQueries:  a.cfg.WorkloadAdaptiveQueuedThreshold,
		BlockedQueries: a.cfg.WorkloadAdaptiveBlockedThreshold,
		MemoryHeadroom: float64(a.cfg.WorkloadAdaptiveMemoryHeadroomPct) / 100,
	}
	throttled, reason := thresholds.Throttled(workload.ClusterPressure{
		QueuedQueries:    stats.QueuedQueries,
		BlockedQueries:   stats.BlockedQueries,
		TotalMemoryBytes: stats.TotalMemoryBytes,
		FreeMemoryBytes:  stats.FreeMemoryBytes,
	})
	engine := uuid.UUID(engineID.Bytes).String()
	if err := a.temporalClient.SignalWorkflow(ctx,
		workload.AdmissionWorkflowID(engine), "",
		workload.AdmissionThrottleSignal,
		workload.AdmissionThrottle{Throttled: throttled, Reason: reason},
	); err != nil {
		activity.GetLogger(ctx).Debug("could not signal the adaptive gate", "engine_id", engine, "err", err)
	}
}

type LensAnalyzeTableHealthParams struct {
	CatalogID           string
	CatalogConnectionID string
	Catalog             string
	// Namespace and Table limit the pass to one table ("analyze now", #500).
	Namespace string
	Table     string
}

type ListEnabledIcebergCatalogsParams struct{}

// EnabledIcebergCatalog is one target for the table-health fan-out.
type EnabledIcebergCatalog struct {
	ID                  string
	CatalogConnectionID string
	// Catalog is the Baleia display name; SourceRef is the catalog's reference
	// inside its connection (the warehouse), which the metadata reader lists.
	Catalog          string
	SourceRef        string
	TrinoCatalogName string
}

func ListEnabledIcebergCatalogs(ctx context.Context, params ListEnabledIcebergCatalogsParams) ([]EnabledIcebergCatalog, error) {
	return defaultActivities.listEnabledIcebergCatalogs(ctx)
}

func (a *Activities) listEnabledIcebergCatalogs(ctx context.Context) ([]EnabledIcebergCatalog, error) {
	rows, err := a.monitoring().ListTableHealthCatalogs(ctx, a.connections.TableHealthKinds(), a.connections.EngineTableHealthKinds())
	if err != nil {
		return nil, fmt.Errorf("list enabled iceberg catalogs: %w", err)
	}

	out := make([]EnabledIcebergCatalog, 0, len(rows))
	for _, r := range rows {
		src := r.Name
		if r.SourceRef != nil && *r.SourceRef != "" {
			src = *r.SourceRef
		} else if r.Warehouse != nil && *r.Warehouse != "" {
			src = *r.Warehouse
		}
		out = append(out, EnabledIcebergCatalog{
			ID:                  r.ID.String(),
			CatalogConnectionID: r.ConnectionID.String(),
			Catalog:             r.Name,
			SourceRef:           src,
			TrinoCatalogName:    r.TrinoCatalogName,
		})
	}
	return out, nil
}

func LensAnalyzeTableHealth(ctx context.Context, params LensAnalyzeTableHealthParams) error {
	return defaultActivities.lensAnalyzeTableHealth(ctx, params)
}

// resolveCatalogRef maps a catalog source ref to the reader's catalog name; a
// single-catalog reader serves its one catalog regardless of the name (like the
// metadata sync's resolveCatalog).
func resolveCatalogRef(catalogs []connections.CatalogRef, want string) (string, error) {
	for _, c := range catalogs {
		if c.Name == want {
			return c.Name, nil
		}
	}
	if len(catalogs) == 1 {
		return catalogs[0].Name, nil
	}
	return "", fmt.Errorf("%w: catalog %q", connections.ErrNotFound, want)
}

func (a *Activities) lensAnalyzeTableHealth(ctx context.Context, params LensAnalyzeTableHealthParams) error {
	var connID db.UUID
	if err := connID.Scan(params.CatalogConnectionID); err != nil {
		return err
	}
	var catalogID db.UUID
	if err := catalogID.Scan(params.CatalogID); err != nil {
		return err
	}

	conn, err := a.monitoring().GetCatalogConnectionByID(ctx, connID)
	if err != nil {
		return fmt.Errorf("get catalog connection: %w", err)
	}

	reg := a.connections

	// Open the stored envelope; the raw column value is ciphertext and must
	// never reach the catalog client.
	plain, err := credcat.OpenCredentials(conn, a.keyring)
	if err != nil {
		return fmt.Errorf("connection %s: %w", params.CatalogConnectionID, err)
	}
	provider, err := reg.Get(connections.Kind(conn.Type))
	if err != nil {
		return err
	}
	// A metastore's Iceberg tables are measured through the engine that binds
	// the catalog (#997); the provider only lists them.
	throughEngine := provider.Family() != connections.FamilyIceberg
	if throughEngine && !connections.HasEngineTableHealth(provider) {
		return fmt.Errorf("table health needs an Iceberg catalog, connection is %q: %w", conn.Type, connections.ErrUnsupported)
	}
	// A metastore without a metadata reader (Hive Metastore, #1005) is read
	// through the engine by the metadata sync too, so the catalog's snapshot
	// lists its tables.
	if throughEngine && metadata.PathFor(provider) == metadata.PathEngine {
		h := healthPass{a: a, catalogID: catalogID, connID: connID, now: time.Now()}
		h.prepare(ctx)
		return a.engineTableHealth(ctx, &h, []engineTableSource{a.snapshotTableSource(catalogID, params.Catalog)}, params)
	}
	cfg, err := providers.FromStored(reg, connections.Kind(conn.Type), conn.ID, conn.Url, conn.Config, plain)
	if err != nil {
		return err
	}
	reader, err := provider.OpenMetadata(ctx, cfg)
	if err != nil {
		return err
	}
	defer reader.Close()

	catalogs, err := reader.ListCatalogs(ctx)
	if err != nil {
		return fmt.Errorf("list catalogs: %w", err)
	}

	h := healthPass{a: a, catalogID: catalogID, connID: connID, now: time.Now()}
	h.prepare(ctx)

	// Resolve the requested catalog to the reader's catalog name; a mismatch
	// must not silently visit nothing (#750).
	target := params.Catalog
	if target != "" {
		resolved, err := resolveCatalogRef(catalogs, target)
		if err != nil {
			return err
		}
		target = resolved
	}
	if throughEngine {
		walker, ok := reader.(connections.CatalogWalker)
		if !ok {
			return fmt.Errorf("connection %s cannot list its tables with their format: %w", conn.Name, connections.ErrUnsupported)
		}
		return a.engineTableHealth(ctx, &h, walkerTableSources(walker, catalogs, target), params)
	}
	var recorded int
	var firstErr error
	recordErr := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}

	for _, cat := range catalogs {
		if target != "" && cat.Name != target {
			continue
		}

		namespaces, err := allNamespaces(ctx, reader, cat.Name)
		if err != nil {
			recordErr(fmt.Errorf("namespaces of catalog %s: %w", cat.Name, err))
			continue
		}

		for _, ns := range namespaces {
			nsName := strings.Join(ns, ".")
			if params.Namespace != "" && nsName != params.Namespace {
				continue
			}
			tables, err := allTables(ctx, reader, cat.Name, ns)
			if err != nil {
				recordErr(fmt.Errorf("tables of %s.%s: %w", cat.Name, nsName, err))
				continue
			}

			for _, tbl := range tables {
				if params.Table != "" && tbl.Name != params.Table {
					continue
				}
				if tbl.Unsupported.Is() {
					continue // listed but unreadable: no health to record, and no load to refuse
				}
				meta, err := reader.LoadTable(ctx, tbl)
				if errors.Is(err, connections.ErrTableUnsupported) {
					continue // not readable through the provider's protocol: no health to record
				}
				if err != nil {
					recordErr(fmt.Errorf("table %s.%s.%s: %w", cat.Name, nsName, tbl.Name, err))
					continue
				}
				if err := h.record(ctx, cat.Name, nsName, tbl.Name, meta); err != nil {
					return err
				}
				recorded++
			}
		}
	}

	// A pass that errored its way through every enumeration must not end green
	// with zero rows (#750).
	if recorded == 0 && firstErr != nil {
		return fmt.Errorf("table health pass recorded no tables: %w", firstErr)
	}
	// A partial pass (some tables recorded, some failed) is logged so the
	// skipped tables are not silently dropped.
	if firstErr != nil {
		a.logger.WarnContext(ctx, "table health pass had failures", "catalog", params.Catalog, "err", firstErr)
	}
	return nil
}

// healthPass scores the tables of one catalog: by the default thresholds,
// or by each table's own maintenance parameters (#500).
type healthPass struct {
	a         *Activities
	catalogID db.UUID
	connID    db.UUID
	now       time.Time
	policies  map[string]db.TableMaintenancePolicy
	engine    queryengine.Engine
	binding   db.CatalogBinding
}

// prepare loads the catalog's parameters and the engine that measures what
// the metadata does not say; without either, tables keep metadata metrics.
func (h *healthPass) prepare(ctx context.Context) {
	h.policies = map[string]db.TableMaintenancePolicy{}
	rows, err := h.a.monitoring().ListTableMaintenancePolicies(ctx, h.catalogID)
	if err != nil || len(rows) == 0 {
		return
	}
	for _, r := range rows {
		h.policies[r.Namespace+"\x00"+r.TableName] = r
	}
	bindings, err := h.a.monitoring().ListBindingsByCatalog(ctx, h.catalogID)
	if err != nil {
		return
	}
	if b, ok := monitoring.MaintenanceBinding(ctx, bindings, h.a.capableEngine); ok {
		if eng, err := h.a.engines.Get(ctx, b.EngineID); err == nil {
			h.engine, h.binding = eng, b
		}
	}
}

// record scores and stores a table read from its catalog.
func (h *healthPass) record(ctx context.Context, catalog, namespace, table string, meta *connections.TableMeta) error {
	return h.save(ctx, catalog, namespace, table, clampInt32(int64(len(meta.Snapshots))), readSnapshotMetrics(meta, h.now))
}

// save scores a table's metrics, by its parameters when it has some, and
// stores the result; the catalog read and the engine read (#997) both end here.
func (h *healthPass) save(ctx context.Context, catalog, namespace, table string, snapshotCount int32, m snapshotMetrics) error {
	score, needsCompaction, needsExpiry := defaultScore(snapshotCount, m)

	var small, manifests *int64
	due := []string{}
	var revision *int64
	if row, ok := h.policies[namespace+"\x00"+table]; ok {
		if p, err := monitoring.DecodePolicy(row); err == nil {
			if h.engine != nil {
				small, manifests = h.a.engineMetrics(ctx, h.engine, []string{h.binding.EngineCatalogName, namespace, table}, p)
			}
			due = h.dueOperations(ctx, row, p, snapshotCount, m, small, manifests)
			rev := row.Revision
			revision = &rev
			score = policyScore(due)
		}
	}

	props, err := json.Marshal(m.properties)
	if err != nil || m.properties == nil {
		props = []byte("{}")
	}
	var manifestCount *int32
	if manifests != nil {
		v := clampInt32(*manifests)
		manifestCount = &v
	}
	_, err = h.a.monitoring().UpsertTableHealthSnapshot(ctx, db.UpsertTableHealthSnapshotParams{
		CatalogID:              h.catalogID,
		CatalogConnectionID:    h.connID,
		Catalog:                catalog,
		Namespace:              namespace,
		TableName:              table,
		SnapshotCount:          snapshotCount,
		FileCount:              m.dataFiles,
		TotalSizeBytes:         m.totalSize,
		OldestSnapshotAgeHours: m.oldestAgeHours,
		HealthScore:            score,
		NeedsCompaction:        needsCompaction,
		NeedsSnapshotExpiry:    needsExpiry,
		DeleteFileCount:        m.deleteFiles,
		EqualityDeleteCount:    m.equalityDel,
		PositionDeleteCount:    m.positionDel,
		SmallFileCount:         small,
		CommitsLastHour:        m.commitsHour,
		CommitsLastDay:         m.commitsDay,
		AvgFileSizeBytes:       m.avgFileSize,
		ManifestCount:          manifestCount,
		FormatVersion:          m.formatVersion,
		TableProperties:        props,
		DueOperations:          due,
		PolicyRevision:         revision,
	})
	if err != nil {
		return fmt.Errorf("upsert table health: %w", err)
	}
	return nil
}

// dueOperations evaluates the table's parameters against this pass.
func (h *healthPass) dueOperations(ctx context.Context, row db.TableMaintenancePolicy, p maintenance.Policy, snapshots int32, m snapshotMetrics, small, manifests *int64) []string {
	count := int64(snapshots)
	metrics := maintenance.Metrics{SmallFiles: small, DeleteFiles: m.deleteFiles, Manifests: manifests, Snapshots: &count}
	if m.dataFiles != nil {
		v := int64(*m.dataFiles)
		metrics.DataFiles = &v
	}
	if m.oldestAgeHours != nil {
		v := time.Duration(*m.oldestAgeHours) * time.Hour
		metrics.OldestSnapshotAge = &v
	}
	key := monitoring.TableKey{CatalogID: h.catalogID, Namespace: row.Namespace, Table: row.TableName}
	st, err := monitoring.New(h.a.monitoring()).TableState(ctx, key, row.CreatedAt.Time)
	if err != nil {
		return []string{}
	}
	plan, err := maintenance.Evaluate(p, metrics, st, maintenance.Automatic, h.now)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, s := range plan.Steps {
		if s.Due {
			out = append(out, s.Operation)
		}
	}
	return out
}

// maxNamespaceDepth bounds the walk of nested Iceberg namespaces.
const maxNamespaceDepth = 8

// allNamespaces lists every namespace of a catalog, nested ones included.
func allNamespaces(ctx context.Context, r connections.MetadataReader, catalog string) ([]connections.Namespace, error) {
	var out []connections.Namespace
	var walk func(parent connections.Namespace, depth int) error
	walk = func(parent connections.Namespace, depth int) error {
		if depth > maxNamespaceDepth {
			return nil
		}
		children, err := r.ListNamespaces(ctx, catalog, parent)
		if err != nil {
			return err
		}
		for _, ns := range children {
			out = append(out, ns)
			if err := walk(ns, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return out, walk(nil, 1)
}

// allTables lists every table of a namespace, following pages.
func allTables(ctx context.Context, r connections.MetadataReader, catalog string, ns connections.Namespace) ([]connections.TableRef, error) {
	var out []connections.TableRef
	token := ""
	for {
		page, next, err := r.ListTables(ctx, catalog, ns, token)
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if next == "" || next == token {
			return out, nil
		}
		token = next
	}
}

func engineUUID(id string) db.UUID {
	// An unparsable id stays invalid and matches no row.
	var out db.UUID
	_ = out.Scan(id)
	return out
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type LensRunMaintenanceParams struct {
	ExecutionID string
	Catalog     string
	Namespace   string
	Table       string
	Retention   string
	// RunID and EngineID are set by the engine-aware /maintenance endpoint;
	// empty for the legacy Lens route, which records no maintenance_runs row.
	RunID      string
	EngineID   string
	Operations []string
}

func LensRunMaintenance(ctx context.Context, params LensRunMaintenanceParams) error {
	return defaultActivities.lensRunMaintenance(ctx, params)
}

func (a *Activities) lensRunMaintenance(ctx context.Context, params LensRunMaintenanceParams) error {
	logger := activity.GetLogger(ctx)

	eng, commands, selected, err := a.planMaintenance(ctx, params)
	if err != nil {
		// Nothing ran: the run row must not stay "running".
		finishMaintenanceRun(ctx, a.monitoring(), params.RunID, "failed", "maintenance_failed", err.Error())
		return err
	}
	engineID := engineUUID(params.EngineID)

	// Heartbeats make the run cancellable: without them a long OPTIMIZE is
	// declared dead after the heartbeat timeout and re-executed.
	var lastBeat time.Time
	cb := queryengine.Callbacks{OnProgress: func(queryengine.Progress) {
		now := time.Now()
		if now.Sub(lastBeat) >= heartbeatInterval {
			lastBeat = now
			activity.RecordHeartbeat(ctx)
		}
	}}
	spec := queryengine.SessionSpec{Tags: queryengine.Tags{Source: "maintenance", ExecutionID: params.ExecutionID}}

	names := []string{"optimize", "expire_snapshots", "remove_orphan_files"}

	for i, cmd := range commands {
		if len(selected) > 0 && i < len(names) && !selected[names[i]] {
			continue
		}
		logger.Info("running maintenance", "sql", cmd)

		result, err := queryengine.CollectStringsWith(ctx, eng, spec, cmd, maintenanceMaxResultRows, cb)
		if err != nil {
			if snapErr := recordMaintenanceSnapshot(ctx, a.monitoring(), engineID, params.ExecutionID, params.ExecutionID, cmd, "failed", 0, 0, err.Error()); snapErr != nil {
				a.logger.ErrorContext(ctx, "record maintenance snapshot", "run", params.RunID, "err", snapErr)
			}
			finishMaintenanceRun(ctx, a.monitoring(), params.RunID, "failed", "maintenance_failed", err.Error())
			return fmt.Errorf("maintenance %q: %w", cmd, err)
		}
		if ctx.Err() != nil {
			finishMaintenanceRun(ctx, a.monitoring(), params.RunID, "failed", "cancelled", "the run was cancelled")
			return ctx.Err()
		}

		if snapErr := recordMaintenanceSnapshot(ctx, a.monitoring(), engineID, params.ExecutionID, params.ExecutionID, cmd, "finished", int64(len(result)), 0, ""); snapErr != nil {
			a.logger.ErrorContext(ctx, "record maintenance snapshot", "run", params.RunID, "err", snapErr)
		}
	}

	finishMaintenanceRun(ctx, a.monitoring(), params.RunID, "finished", "", "")
	return nil
}

// planMaintenance resolves the run's engine and renders its statements.
// The identifiers and retention reach this activity from an HTTP request:
// rendering validates them again (the API checks first, but a workflow
// input is not a trust boundary) and quotes instead of concatenating.
func (a *Activities) planMaintenance(ctx context.Context, params LensRunMaintenanceParams) (queryengine.Engine, []string, map[string]bool, error) {
	eng, err := a.maintenanceEngine(ctx, params.EngineID)
	if err != nil {
		return nil, nil, nil, err
	}
	maintainer, ok := queryengine.As[queryengine.IcebergMaintainer](eng)
	if !ok {
		return nil, nil, nil, fmt.Errorf("engine %s has no Iceberg maintenance", eng.Kind())
	}
	selected := map[string]bool{}
	for _, op := range params.Operations {
		selected[op] = true
	}
	// No selection is the legacy Lens route, which runs all three.
	if params.Retention == "" && (len(selected) == 0 || selected["expire_snapshots"] || selected["remove_orphan_files"]) {
		return nil, nil, nil, errors.New("invalid retention: expire_snapshots and remove_orphan_files need one")
	}
	commands, err := maintainer.MaintenanceStatements([]string{params.Catalog, params.Namespace, params.Table}, params.Retention)
	if err != nil {
		return nil, nil, nil, err
	}
	return eng, commands, selected, nil
}

// maintenanceEngine is the engine a run was planned on; the legacy Lens route
// names none and runs on the default Trino.
func (a *Activities) maintenanceEngine(ctx context.Context, engineID string) (queryengine.Engine, error) {
	if engineID == "" {
		return a.engines.DefaultTrino(ctx)
	}
	id := engineUUID(engineID)
	if !id.Valid {
		return nil, fmt.Errorf("invalid engine id %q", engineID)
	}
	return a.engines.Get(ctx, id)
}

// finishMaintenanceRun records the terminal state of an engine-aware run.
func finishMaintenanceRun(ctx context.Context, queries monitoringStore, runID, status, code, message string) {
	// Best effort: the run's own outcome is returned to the workflow.
	_ = closeRunningMaintenanceRun(ctx, queries, runID, status, code, message)
}

// closeRunningMaintenanceRun closes a run that is still running and reports a
// write that failed. A run already closed keeps its outcome and is not an
// error.
func closeRunningMaintenanceRun(ctx context.Context, queries monitoringStore, runID, status, code, message string) error {
	if runID == "" {
		return nil
	}
	var id db.UUID
	if err := id.Scan(runID); err != nil {
		return nil
	}
	var codePtr, messagePtr *string
	if code != "" {
		codePtr = &code
	}
	if message != "" {
		messagePtr = &message
	}
	_, err := queries.UpdateMaintenanceRun(context.WithoutCancel(ctx), db.UpdateMaintenanceRunParams{
		ID: id, Status: status, ErrorCode: codePtr, ErrorMessage: messagePtr,
	})
	if errors.Is(err, db.ErrNoRows) {
		return nil
	}
	return err
}

// maintenanceMaxResultRows bounds what a maintenance statement may return.
const maintenanceMaxResultRows = 10000

// recordMaintenanceSnapshot stores the snapshot of one maintenance statement.
// executionID is the query execution the statement belongs to, when there is
// one; a planned run has no query_executions row, so it passes empty and only
// snapshotID (its run id) identifies the snapshot. Persistence failures are
// returned to the caller, never discarded.
func recordMaintenanceSnapshot(ctx context.Context, queries monitoringStore, engineID db.UUID, executionID, snapshotID, sql, state string, rows int64, elapsedMs int32, errMsg string) error {
	var execID db.UUID
	if executionID != "" {
		if err := execID.Scan(executionID); err != nil {
			execID = db.UUID{}
		}
	}

	rawPayload, _ := json.Marshal(map[string]string{"sql": sql, "state": state})

	prefix := snapshotID
	if len(prefix) > 8 {
		prefix = prefix[:8]
	}
	if prefix == "" {
		prefix = uuid.NewString()[:8]
	}
	trinoQueryID := fmt.Sprintf("lens-maint-%s-%d", prefix, time.Now().UnixMilli())

	var errorMsg *string
	if errMsg != "" {
		errorMsg = &errMsg
	}

	var outputRows *int64
	if rows > 0 {
		outputRows = &rows
	}

	var elapsed *int32
	if elapsedMs > 0 {
		elapsed = &elapsedMs
	}

	_, err := queries.UpsertTrinoQuerySnapshot(ctx, db.UpsertTrinoQuerySnapshotParams{
		TrinoQueryID:    trinoQueryID,
		EngineID:        engineID,
		ExecutionID:     execID,
		Origin:          "baleia",
		User:            "lens",
		State:           state,
		Sql:             sql,
		CreatedAt:       db.Timestamptz{Time: time.Now(), Valid: true},
		ElapsedMs:       elapsed,
		OutputRows:      outputRows,
		ErrorMessage:    errorMsg,
		RawTrinoPayload: rawPayload,
	})
	return err
}
