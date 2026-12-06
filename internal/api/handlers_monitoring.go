package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/monitoring"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/temporal/workflows"
	"github.com/maltzsama/baleia/internal/trino"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"go.temporal.io/sdk/client"
)

// ListMonitoringEngines returns the engines with runtime monitoring the caller
// may view (#117).
func (h *OpsHandlers) ListMonitoringEngines(ctx context.Context, _ ListMonitoringEnginesRequestObject) (ListMonitoringEnginesResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ListMonitoringEngines401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	engines, err := h.monitor.Engines(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]MonitoringEngine, 0, len(engines))
	for _, e := range engines {
		if !e.Enabled {
			continue
		}
		if _, _, err := h.authz().Engine(ctx, p, e.ID, authz.ActRead); err != nil {
			continue
		}
		if h.engines == nil {
			continue
		}
		eng, err := h.engines.Get(ctx, e.ID)
		if err != nil || !eng.Capabilities().Monitoring {
			continue
		}
		out = append(out, MonitoringEngine{
			Id: openapi_types.UUID(e.ID.Bytes), Name: e.Name, Kind: e.Kind,
			Class: e.Class,
		})
	}
	return ListMonitoringEngines200JSONResponse(out), nil
}

func (h *core) engineForMonitoring(ctx context.Context, p authz.Principal, id db.UUID, act authz.Action) (db.Engine, bool) {
	if h.engines == nil {
		return db.Engine{}, false
	}
	engine, _, err := h.authz().Engine(ctx, p, id, act)
	if err != nil {
		return db.Engine{}, false
	}
	return engine, true
}

// GetEngineCluster returns the latest snapshot and a downsampled window.
func (h *OpsHandlers) GetEngineCluster(ctx context.Context, request GetEngineClusterRequestObject) (GetEngineClusterResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return GetEngineCluster401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	engineID := db.UUID{Bytes: request.Id, Valid: true}
	if _, ok := h.engineForMonitoring(ctx, p, engineID, authz.ActRead); !ok {
		return GetEngineCluster404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "engine not found"}}, nil
	}

	window := ""
	if request.Params.Window != nil {
		window = string(*request.Params.Window)
	}
	cluster, err := h.monitor.Cluster(ctx, engineID, window)
	if err != nil {
		return nil, err
	}
	series := ClusterSeries{Series: make([]ClusterPoint, 0, len(cluster.Series))}
	if cluster.Latest != nil {
		point := clusterPoint(*cluster.Latest)
		series.Latest = &point
	}
	for i, row := range cluster.Series {
		point := clusterPoint(row)
		applyRates(&point, cluster.SeriesRates[i])
		series.Series = append(series.Series, point)
	}
	if series.Latest != nil {
		applyRates(series.Latest, cluster.LatestRates)
	}
	return GetEngineCluster200JSONResponse(series), nil
}

func applyRates(p *ClusterPoint, r monitoring.Rates) {
	p.RowsPerSecond, p.BytesPerSecond, p.CpuSecondsPerSecond = r.RowsPerSecond, r.BytesPerSecond, r.CPUSecondsPerSecond
}

// GetEngineWorkers returns the nodes of the engine's latest cluster sample.
func (h *OpsHandlers) GetEngineWorkers(ctx context.Context, request GetEngineWorkersRequestObject) (GetEngineWorkersResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return GetEngineWorkers401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	engineID := db.UUID{Bytes: request.Id, Valid: true}
	if _, ok := h.engineForMonitoring(ctx, p, engineID, authz.ActRead); !ok {
		return GetEngineWorkers404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "engine not found"}}, nil
	}
	workers, err := h.monitor.Workers(ctx, engineID)
	if err != nil {
		return nil, err
	}
	out := ClusterWorkers{Reported: workers.Reported, Items: make([]ClusterWorker, 0, len(workers.Items))}
	if !workers.CapturedAt.IsZero() {
		at := workers.CapturedAt
		out.CapturedAt = &at
	}
	for _, w := range workers.Items {
		out.Items = append(out.Items, clusterWorker(w))
	}
	return GetEngineWorkers200JSONResponse(out), nil
}

// loadFraction is a CPU load as the node reported it, or nil when the JVM had
// none to report: it answers a negative number for "unavailable".
func loadFraction(v float64) *float64 {
	if v < 0 {
		return nil
	}
	return &v
}

func clusterWorker(w trino.WorkerStats) ClusterWorker {
	out := ClusterWorker{
		NodeId: w.NodeID, NodeIp: &w.NodeIP, Version: &w.Version, Coordinator: &w.Coordinator,
		State: w.State, Reported: w.Reported,
	}
	if !w.Reported {
		return out
	}
	uptime := float64(w.UptimeSeconds)
	processors := w.Processors
	out.UptimeSeconds, out.Processors = &uptime, &processors
	out.ProcessCpuLoad, out.SystemCpuLoad = loadFraction(w.ProcessCPU), loadFraction(w.SystemCPU)
	out.HeapUsedBytes, out.HeapAvailableBytes, out.NonHeapUsedBytes = &w.HeapUsed, &w.HeapAvailable, &w.NonHeapUsed
	out.PoolMaxBytes, out.PoolReservedBytes, out.PoolFreeBytes = &w.PoolMax, &w.PoolReserved, &w.PoolFree
	return out
}

func clusterPoint(s db.ClusterSnapshot) ClusterPoint {
	out := ClusterPoint{
		CapturedAt:     pgTimestampToTime(s.CapturedAt),
		ActiveWorkers:  int(s.ActiveWorkers),
		RunningQueries: int(s.RunningQueries),
		QueuedQueries:  int(s.QueuedQueries),
		BlockedQueries: int(s.BlockedQueries),
	}
	if s.TotalMemoryBytes != nil {
		v := int(*s.TotalMemoryBytes)
		out.TotalMemoryBytes = &v
	}
	if s.FreeMemoryBytes != nil {
		v := int(*s.FreeMemoryBytes)
		out.FreeMemoryBytes = &v
	}
	out.ReservedMemoryBytes = s.ReservedMemoryBytes
	if s.RunningDrivers != nil {
		v := int(*s.RunningDrivers)
		out.RunningDrivers = &v
	}
	if s.TotalProcessors != nil {
		v := int(*s.TotalProcessors)
		out.TotalProcessors = &v
	}
	return out
}

// ListMonitoringQueries returns query snapshots of one engine. Members see
// their own Trino identity; only admins may ask for everyone.
func (h *OpsHandlers) ListMonitoringQueries(ctx context.Context, request ListMonitoringQueriesRequestObject) (ListMonitoringQueriesResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ListMonitoringQueries401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	engineID := db.UUID{Bytes: request.Id, Valid: true}
	if _, ok := h.engineForMonitoring(ctx, p, engineID, authz.ActRead); !ok {
		return ListMonitoringQueries404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "engine not found"}}, nil
	}

	scope := "mine"
	if request.Params.Scope != nil {
		scope = string(*request.Params.Scope)
	}
	var userName *string
	if scope == "all" {
		if !p.IsAdmin() {
			return ListMonitoringQueries403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only administrators may see every query"}}, nil
		}
	} else {
		identity, err := h.trinoIdentityFor(ctx, p.UserID)
		if err != nil {
			return nil, err
		}
		userName = &identity
	}

	filter := monitoring.QueryFilter{UserName: userName, Q: request.Params.Q, Limit: request.Params.Limit, Offset: request.Params.Offset}
	if request.Params.State != nil {
		state := string(*request.Params.State)
		filter.State = &state
	}
	if request.Params.Sort != nil {
		switch *request.Params.Sort {
		case CreatedAt:
		case ElapsedMs, CpuMs:
			filter.Sort = string(*request.Params.Sort)
		default:
			// The enum is not enforced by the router: a misspelled field must not
			// come back as a page in the wrong order.
			return ListMonitoringQueries422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
				"sort must be created_at, elapsed_ms or cpu_ms", FieldError{Field: "sort", Code: FieldCodeNotAllowed},
			)}, nil
		}
	}
	rows, err := h.monitor.Queries(ctx, engineID, filter)
	if err != nil {
		return nil, err
	}
	// The workload class lives on the execution, not the engine snapshot.
	byExecution, byQuery, err := h.queryClasses(ctx, rows)
	if err != nil {
		return nil, err
	}
	limit, offset := monitoring.DefaultQueries, 0
	if request.Params.Limit != nil {
		limit = *request.Params.Limit
	}
	if request.Params.Offset != nil {
		offset = *request.Params.Offset
	}
	page := MonitoringQueryPage{Items: make([]MonitoringQuery, 0, len(rows))}
	for _, row := range rows {
		item := monitoringQuery(row)
		item.QueueClass = queryClass(byExecution, byQuery, row)
		page.Items = append(page.Items, item)
	}
	if len(rows) == limit {
		next := offset + limit
		page.NextOffset = &next
	}
	return ListMonitoringQueries200JSONResponse(page), nil
}

// queryClasses maps an execution id and a Trino query id to the workload class
// recorded for the linked execution (#828). Engine-direct snapshots have no
// execution id, so the query id is the fallback.
func (h *OpsHandlers) queryClasses(ctx context.Context, rows []db.TrinoQuerySnapshot) (map[string]string, map[string]string, error) {
	byExecution := map[string]string{}
	byQuery := map[string]string{}
	executions := make([]db.UUID, 0, len(rows))
	queries := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.ExecutionID.Valid {
			executions = append(executions, row.ExecutionID)
		}
		if row.TrinoQueryID != "" {
			queries = append(queries, row.TrinoQueryID)
		}
	}
	if len(executions) == 0 && len(queries) == 0 {
		return byExecution, byQuery, nil
	}
	found, err := h.opsStore().ListQueryClasses(ctx, db.ListQueryClassesParams{
		ExecutionIds: executions,
		QueryIds:     queries,
	})
	if err != nil {
		return nil, nil, err
	}
	for _, class := range found {
		if class.QueueClass == nil {
			continue
		}
		byExecution[uuid.UUID(class.ID.Bytes).String()] = *class.QueueClass
		if class.EngineQueryID != nil {
			byQuery[*class.EngineQueryID] = *class.QueueClass
		}
	}
	return byExecution, byQuery, nil
}

// queryClass picks the class of one snapshot, by execution id when present.
func queryClass(byExecution, byQuery map[string]string, row db.TrinoQuerySnapshot) *string {
	if row.ExecutionID.Valid {
		if class, ok := byExecution[uuid.UUID(row.ExecutionID.Bytes).String()]; ok {
			return &class
		}
	}
	if class, ok := byQuery[row.TrinoQueryID]; ok {
		return &class
	}
	return nil
}

func monitoringQuery(s db.TrinoQuerySnapshot) MonitoringQuery {
	first := firstSQLine(s.Sql)
	out := MonitoringQuery{
		TrinoQueryId: s.TrinoQueryID,
		State:        s.State,
		User:         s.User,
		SqlFirstLine: &first,
		Catalog:      strOrEmpty(s.Catalog),
		Schema:       s.Schema,
		CreatedAt:    pgTimestampToTime(s.CreatedAt),
		Origin:       &s.Origin,
	}
	if s.ExecutionID.Valid {
		id := openapi_types.UUID(s.ExecutionID.Bytes)
		out.ExecutionId = &id
	}
	if s.ElapsedMs != nil {
		v := int(*s.ElapsedMs)
		out.ElapsedMs = &v
	}
	if s.CpuMs != nil {
		v := int(*s.CpuMs)
		out.CpuMs = &v
	}
	if s.PhysicalInputBytes != nil {
		v := int(*s.PhysicalInputBytes)
		out.PhysicalInputBytes = &v
	}
	if s.OutputRows != nil {
		v := int(*s.OutputRows)
		out.OutputRows = &v
	}
	if s.RawTrinoPayload != nil {
		var profile struct {
			PeakMemoryBytes int64 `json:"peakMemoryBytes"`
		}
		if json.Unmarshal(s.RawTrinoPayload, &profile) == nil && profile.PeakMemoryBytes > 0 {
			out.PeakMemoryBytes = &profile.PeakMemoryBytes
		}
	}
	return out
}

func firstSQLine(sql string) string {
	for _, line := range strings.Split(sql, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// GetMonitoringQuery returns the full statement of one query, scoped like the
// list.
func (h *OpsHandlers) GetMonitoringQuery(ctx context.Context, request GetMonitoringQueryRequestObject) (GetMonitoringQueryResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return GetMonitoringQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	engineID := db.UUID{Bytes: request.Id, Valid: true}
	if _, ok := h.engineForMonitoring(ctx, p, engineID, authz.ActRead); !ok {
		return GetMonitoringQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "query not found"}}, nil
	}
	snapshot, err := h.monitor.Query(ctx, engineID, request.QueryId)
	if errors.Is(err, monitoring.ErrQueryNotFound) {
		return GetMonitoringQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: err.Error()}}, nil
	}
	if err != nil {
		return nil, err
	}
	if !h.maySeeQuery(ctx, p, snapshot) {
		return GetMonitoringQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "query not found"}}, nil
	}
	// The detail carries what the list carries (#407), plus the SQL, the
	// error and what the query used, read from the engine now.
	base := monitoringQuery(snapshot)
	byExecution, byQuery, err := h.queryClasses(ctx, []db.TrinoQuerySnapshot{snapshot})
	if err != nil {
		return nil, err
	}
	base.QueueClass = queryClass(byExecution, byQuery, snapshot)
	detail := MonitoringQueryDetail{
		TrinoQueryId:       base.TrinoQueryId,
		ExecutionId:        base.ExecutionId,
		State:              base.State,
		User:               base.User,
		SqlFirstLine:       base.SqlFirstLine,
		Catalog:            base.Catalog,
		Schema:             base.Schema,
		CreatedAt:          base.CreatedAt,
		Origin:             base.Origin,
		ElapsedMs:          base.ElapsedMs,
		CpuMs:              base.CpuMs,
		PhysicalInputBytes: base.PhysicalInputBytes,
		OutputRows:         base.OutputRows,
		QueueClass:         base.QueueClass,
		Sql:                &snapshot.Sql,
		ErrorMessage:       snapshot.ErrorMessage,
		Resources:          h.queryResources(ctx, engineID, request.QueryId),
	}
	return GetMonitoringQuery200JSONResponse(detail), nil
}

// queryResourcesTimeout bounds the call to the engine: the detail answers
// without the resources rather than wait.
const queryResourcesTimeout = 3 * time.Second

// queryResources reads what the query used from its engine, best effort: nil
// when the engine does not report it, no longer knows the query, or fails.
func (h *OpsHandlers) queryResources(ctx context.Context, engineID db.UUID, queryID string) *MonitoringQueryResources {
	eng, err := h.engines.Get(ctx, engineID)
	if err != nil {
		h.logger.WarnContext(ctx, "query resources: engine unavailable", "engine_id", engineID.String(), "err", err)
		return nil
	}
	reader, ok := queryengine.As[queryengine.QueryResourcesReader](eng)
	if !ok {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, queryResourcesTimeout)
	defer cancel()
	r, err := reader.QueryResources(rctx, queryID)
	if errors.Is(err, queryengine.ErrQueryUnknown) {
		return nil
	}
	if err != nil {
		h.logger.WarnContext(ctx, "query resources not read", "engine_id", engineID.String(), "err", err)
		return nil
	}
	return &MonitoringQueryResources{
		PeakMemoryBytes: r.PeakMemoryBytes,
		ProcessedRows:   r.ProcessedRows,
		ProcessedBytes:  r.ProcessedBytes,
		OutputRows:      r.OutputRows,
		OutputBytes:     r.OutputBytes,
		QueuedMs:        r.QueuedMs,
		PlanningMs:      r.PlanningMs,
	}
}

func (h *core) maySeeQuery(ctx context.Context, p authz.Principal, snapshot db.TrinoQuerySnapshot) bool {
	if p.IsAdmin() {
		return true
	}
	identity, err := h.trinoIdentityFor(ctx, p.UserID)
	return err == nil && snapshot.User == identity
}

// KillMonitoringQuery cancels a running query through the engine's kill.
func (h *OpsHandlers) KillMonitoringQuery(ctx context.Context, request KillMonitoringQueryRequestObject) (KillMonitoringQueryResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return KillMonitoringQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	ev := audit.Event{Action: audit.QueryKill, ResourceType: "query", ResourceID: request.QueryId}
	engineID := db.UUID{Bytes: request.Id, Valid: true}
	if _, ok := h.engineForMonitoring(ctx, p, engineID, authz.ActWrite); !ok {
		h.audited(ctx, ev.Denied(audit.ReasonNotFound))
		return KillMonitoringQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "query not found"}}, nil
	}
	snapshot, err := h.monitor.Query(ctx, engineID, request.QueryId)
	if err != nil && !errors.Is(err, monitoring.ErrQueryNotFound) {
		return nil, err
	}
	if err != nil || !h.maySeeQuery(ctx, p, snapshot) {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return KillMonitoringQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "query not found"}}, nil
	}
	if snapshot.State != "running" {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return KillMonitoringQuery409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeNotRunning, Message: "the query is no longer running"}}, nil
	}
	eng, err := h.engines.Get(ctx, engineID)
	if err != nil {
		return nil, err
	}
	if err := eng.Cancel(ctx, queryengine.QueryHandle{QueryID: request.QueryId}); err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return KillMonitoringQuery409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeCancelFailed, Message: "the engine did not cancel the query"}}, nil
	}
	h.audited(ctx, ev.Allowed())
	return KillMonitoringQuery202Response{}, nil
}

func (h *OpsHandlers) catalogForMonitoring(ctx context.Context, p authz.Principal, id db.UUID, act authz.Action) (db.Catalog, bool, error) {
	catalog, err := h.monitor.Catalog(ctx, id)
	if errors.Is(err, monitoring.ErrCatalogNotFound) {
		return db.Catalog{}, false, nil
	}
	if err != nil {
		return db.Catalog{}, false, err
	}
	if _, _, err := h.authz().CatalogOfConnection(ctx, p, catalog.ConnectionID, id, act); err != nil {
		if errors.Is(err, authz.ErrNotFound) || errors.Is(err, authz.ErrForbidden) {
			return db.Catalog{}, false, nil
		}
		return db.Catalog{}, false, err
	}
	return catalog, true, nil
}

// ListTableHealth returns the Iceberg health rows of one logical catalog.
func (h *OpsHandlers) ListTableHealth(ctx context.Context, request ListTableHealthRequestObject) (ListTableHealthResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ListTableHealth401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	catalogID := db.UUID{Bytes: request.CatalogId, Valid: true}
	catalog, ok, err := h.catalogForMonitoring(ctx, p, catalogID, authz.ActRead)
	if err != nil {
		return nil, err
	}
	if !ok {
		return ListTableHealth404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}}, nil
	}
	filter := monitoring.HealthFilter{Namespace: request.Params.Ns, Table: request.Params.Table, MaxScore: request.Params.MaxScore, Limit: request.Params.Limit, Offset: request.Params.Offset}
	if request.Params.Needs != nil {
		needs := string(*request.Params.Needs)
		filter.Needs = &needs
	}
	rows, err := h.monitor.TableHealth(ctx, catalogID, filter)
	if err != nil {
		return nil, err
	}
	policies, err := h.opsStore().ListTableMaintenancePolicies(ctx, catalogID)
	if err != nil {
		return nil, err
	}
	modes := make(map[string]MaintenanceMode, len(policies))
	for _, p := range policies {
		modes[p.Namespace+"\x00"+p.TableName] = MaintenanceMode(p.Mode)
	}
	namespaces := make([]string, 0, len(rows))
	tables := make([]string, 0, len(rows))
	for _, row := range rows {
		namespaces = append(namespaces, row.Namespace)
		tables = append(tables, row.TableName)
	}
	var finished []db.ListLastMaintenancePerOperationRow
	if len(rows) > 0 {
		finished, err = h.opsStore().ListLastMaintenancePerOperation(ctx, db.ListLastMaintenancePerOperationParams{
			CatalogID:  catalogID,
			Namespaces: namespaces,
			Tables:     tables,
		})
		if err != nil {
			return nil, err
		}
	}
	lastRuns := make(map[string]map[string]time.Time, len(finished))
	for _, run := range finished {
		operation, ok := run.Operation.(string)
		if !ok || !run.LastAt.Valid {
			continue
		}
		key := run.Namespace + "\x00" + run.TableName
		if lastRuns[key] == nil {
			lastRuns[key] = map[string]time.Time{}
		}
		lastRuns[key][operation] = run.LastAt.Time
	}
	out := make([]TableHealth, 0, len(rows))
	for _, row := range rows {
		item := tableHealth(catalog, row)
		if mode, ok := modes[row.Namespace+"\x00"+row.TableName]; ok {
			item.MaintenanceMode = &mode
		}
		if byOperation, ok := lastRuns[row.Namespace+"\x00"+row.TableName]; ok {
			if at, ok := byOperation["optimize"]; ok {
				item.LastOptimizeAt = &at
			}
			if at, ok := byOperation["optimize_manifests"]; ok {
				item.LastOptimizeManifestsAt = &at
			}
			if at, ok := byOperation["expire_snapshots"]; ok {
				item.LastExpireSnapshotsAt = &at
			}
			if at, ok := byOperation["remove_orphan_files"]; ok {
				item.LastRemoveOrphanFilesAt = &at
			}
		}
		out = append(out, item)
	}
	return ListTableHealth200JSONResponse(out), nil
}

func tableHealth(catalog db.Catalog, s db.TableHealthSnapshot) TableHealth {
	out := TableHealth{
		CatalogId:           openapi_types.UUID(catalog.ID.Bytes),
		CatalogName:         catalog.Name,
		Namespace:           s.Namespace,
		TableName:           s.TableName,
		SnapshotCount:       intPtrValue(int(s.SnapshotCount)),
		HealthScore:         int(s.HealthScore),
		NeedsCompaction:     s.NeedsCompaction,
		NeedsSnapshotExpiry: s.NeedsSnapshotExpiry,
		DueOperations:       make([]MaintenanceOperation, 0, len(s.DueOperations)),
		PolicyRevision:      s.PolicyRevision,
	}
	for _, op := range s.DueOperations {
		out.DueOperations = append(out.DueOperations, MaintenanceOperation(op))
	}
	if s.CapturedAt.Valid {
		v := s.CapturedAt.Time
		out.CapturedAt = &v
	}
	out.DeleteFileCount = intFrom64(s.DeleteFileCount)
	out.EqualityDeleteCount = intFrom64(s.EqualityDeleteCount)
	out.PositionDeleteCount = intFrom64(s.PositionDeleteCount)
	out.SmallFileCount = intFrom64(s.SmallFileCount)
	out.AvgFileSizeBytes = intFrom64(s.AvgFileSizeBytes)
	out.CommitsLastHour = intFrom32(s.CommitsLastHour)
	out.CommitsLastDay = intFrom32(s.CommitsLastDay)
	out.ManifestCount = intFrom32(s.ManifestCount)
	out.FormatVersion = intFrom32(s.FormatVersion)
	if s.FileCount != nil {
		v := int(*s.FileCount)
		out.FileCount = &v
	}
	if s.TotalSizeBytes != nil {
		v := int(*s.TotalSizeBytes)
		out.TotalSizeBytes = &v
	}
	if s.OldestSnapshotAgeHours != nil {
		v := int(*s.OldestSnapshotAgeHours)
		out.OldestSnapshotAgeHours = &v
	}
	if s.LastMaintenanceAt.Valid {
		v := s.LastMaintenanceAt.Time
		out.LastMaintenanceAt = &v
	}
	return out
}

// CreateMaintenanceRun starts an Iceberg maintenance run and records it.
func (h *OpsHandlers) CreateMaintenanceRun(ctx context.Context, request CreateMaintenanceRunRequestObject) (CreateMaintenanceRunResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return CreateMaintenanceRun401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	catalogID := db.UUID{Bytes: request.CatalogId, Valid: true}
	catalog, ok, err := h.catalogForMonitoring(ctx, p, catalogID, authz.ActWrite)
	if err != nil {
		return nil, err
	}
	if !ok {
		return CreateMaintenanceRun404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}}, nil
	}
	if readOnly, err := h.catalogReadOnly(ctx, catalog); err != nil {
		return nil, err
	} else if readOnly {
		return CreateMaintenanceRun409JSONResponse{ConflictJSONResponse: catalogReadOnlyConflict()}, nil
	}
	if request.Body == nil {
		return CreateMaintenanceRun422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "missing body")}, nil
	}
	m := monitoring.Maintenance{
		CatalogID: catalogID, Namespace: request.Body.Namespace, Table: request.Body.Table,
		Operations: request.Body.Operations, Retention: request.Body.Retention, StartedBy: p.UserID,
	}
	if request.Body.BindingId != nil {
		b := db.UUID{Bytes: [16]byte(*request.Body.BindingId), Valid: true}
		m.Binding = &b
	}
	plan, err := h.monitor.Prepare(ctx, m, func(ctx context.Context, engineID db.UUID) bool {
		eng, err := h.engines.Get(ctx, engineID)
		return err == nil && eng.Capabilities().IcebergMaintenance
	})
	var invalid *monitoring.InvalidError
	switch {
	case errors.As(err, &invalid):
		return CreateMaintenanceRun422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, invalid.Msg)}, nil
	case errors.Is(err, monitoring.ErrNoCapableBinding):
		return CreateMaintenanceRun422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeNotSupported, err.Error())}, nil
	case err != nil:
		return nil, err
	}

	// One id names the row, the workflow and its input, so nothing that
	// rewrites or derives an id between them can make them diverge.
	runID := uuid.New()
	workflowID := "maintenance-" + runID.String()
	run, err := h.monitor.Record(ctx, plan, db.UUID{Bytes: runID, Valid: true}, workflowID)
	if isUniqueViolation(err) {
		return CreateMaintenanceRun409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{
			Code: ErrorCodeConflict, Message: "a maintenance run is already in progress on this table"}}, nil
	}
	if err != nil {
		return nil, err
	}
	if h.temporalClient != nil {
		// The activity closes the run by this id: the recorded row's id (#883).
		_, err = h.temporalClient.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
			ID: workflowID, TaskQueue: "baleia-task-queue",
		}, workflows.MaintenanceRunWorkflow, uuid.UUID(run.ID.Bytes).String(), uuid.UUID(plan.Binding.EngineID.Bytes).String(),
			plan.Binding.EngineCatalogName, plan.Namespace, plan.Table, plan.Retention, plan.Operations)
		if err != nil {
			h.monitor.Fail(ctx, run.ID, err)
			return nil, err
		}
	}
	h.audited(ctx, audit.Event{Action: audit.MaintenanceTrigger, ResourceType: "catalog",
		ResourceID: uuid.UUID(catalogID.Bytes).String(), WorkspaceID: ""}.Allowed())
	return CreateMaintenanceRun202JSONResponse(h.maintenanceRun(run)), nil
}

// ListMaintenanceRuns lists the runs of one catalog, newest first.
func (h *OpsHandlers) ListMaintenanceRuns(ctx context.Context, request ListMaintenanceRunsRequestObject) (ListMaintenanceRunsResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ListMaintenanceRuns401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	catalogID := db.UUID{Bytes: request.CatalogId, Valid: true}
	if _, ok, err := h.catalogForMonitoring(ctx, p, catalogID, authz.ActRead); err != nil {
		return nil, err
	} else if !ok {
		return ListMaintenanceRuns404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}}, nil
	}
	f := monitoring.RunFilter{Namespace: request.Params.Ns, Table: request.Params.Table, Limit: request.Params.Limit, Offset: request.Params.Offset}
	if v := request.Params.Trigger; v != nil {
		t := string(*v)
		f.Trigger = &t
	}
	if v := request.Params.Operation; v != nil {
		o := string(*v)
		f.Operation = &o
	}
	if v := request.Params.Status; v != nil {
		st := string(*v)
		f.Status = &st
	}
	rows, err := h.monitor.Runs(ctx, catalogID, f)
	if err != nil {
		return nil, err
	}
	out := make([]MaintenanceRun, 0, len(rows))
	for _, row := range rows {
		out = append(out, h.maintenanceRun(row))
	}
	return ListMaintenanceRuns200JSONResponse(out), nil
}

// workflowURL opens one workflow in the Temporal UI; nil when the UI base is
// not configured or the run has no workflow id.
func (h *core) workflowURL(workflowID string) *string {
	base := strings.TrimRight(h.settings.Ops.TemporalUIURL, "/")
	if base == "" || workflowID == "" {
		return nil
	}
	namespace := h.settings.Ops.TemporalNamespace
	if namespace == "" {
		namespace = "default"
	}
	link := fmt.Sprintf("%s/namespaces/%s/workflows/%s", base, url.PathEscape(namespace), url.PathEscape(workflowID))
	return &link
}

func (h *core) maintenanceRun(r db.MaintenanceRun) MaintenanceRun {
	out := MaintenanceRun{
		Id:             openapi_types.UUID(r.ID.Bytes),
		CatalogId:      openapi_types.UUID(r.CatalogID.Bytes),
		Namespace:      r.Namespace,
		TableName:      r.TableName,
		Operations:     r.Operations,
		Retention:      r.Retention,
		Status:         r.Status,
		ErrorCode:      r.ErrorCode,
		ErrorMessage:   r.ErrorMessage,
		StartedAt:      pgTimestampToTime(r.StartedAt),
		WorkflowId:     r.WorkflowID,
		Trigger:        MaintenanceRunTrigger(r.Trigger),
		Attempts:       int(r.Attempts),
		PolicyRevision: r.PolicyRevision,
	}
	_ = json.Unmarshal(r.Reason, &out.Reason)
	out.WorkflowUrl = h.workflowURL(r.WorkflowID)
	if len(r.Parameters) > 0 && string(r.Parameters) != "{}" {
		var params map[string]interface{}
		if json.Unmarshal(r.Parameters, &params) == nil {
			out.Parameters = &params
		}
	}
	if r.BindingID.Valid {
		id := openapi_types.UUID(r.BindingID.Bytes)
		out.BindingId = &id
	}
	if r.StartedBy.Valid {
		id := openapi_types.UUID(r.StartedBy.Bytes)
		out.StartedBy = &id
	}
	if r.FinishedAt.Valid {
		v := r.FinishedAt.Time
		out.FinishedAt = &v
	}
	return out
}

func intPtrValue(value int) *int { return &value }

func intFrom64(v *int64) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

func intFrom32(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}
