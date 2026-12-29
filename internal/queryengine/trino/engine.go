// Package trino is the Trino adapter of the engine contract (#25). Trino has
// no connections: a session is client-side state (catalog, schema, session
// properties, prepared statements) replayed on every request and updated
// from the X-Trino-Set-* response headers.
package trino

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/maltzsama/baleia/internal/connections"
	trinoprovider "github.com/maltzsama/baleia/internal/connections/trino"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/obs"
	"github.com/maltzsama/baleia/internal/queryengine"
	trinoclient "github.com/maltzsama/baleia/internal/trino"
)

// Kind is the registered engine kind.
const Kind = "trino"

// Default identities when the engine's connection config names none.
const (
	defaultServiceUser = "baleia"
	defaultAdminUser   = "baleia_admin"
)

// requestTimeout bounds one HTTP request (one page), not a statement.
const requestTimeout = 60 * time.Second

// Spec is the kind's entry for a queryengine.Registry (#364). Its engines
// log through logger; nil discards.
func Spec(dl queryengine.Dialect, logger *slog.Logger) queryengine.KindSpec {
	return queryengine.KindSpec{Name: Kind, Class: queryengine.ClassFederated, Factory: newEngine(dl, logger)}
}

// newEngine builds the engine from its connection config: url, and the
// service_user (fallback identity) and admin_user (kills queries by handle)
// that bootstrap keeps in step with the environment.
func newEngine(dl queryengine.Dialect, logger *slog.Logger) queryengine.Factory {
	return func(_ context.Context, row queryengine.EngineRow, cfg connections.Config, d *connections.Dialer) (queryengine.Engine, error) {
		url := cfg.Value("url")
		if url == "" {
			return nil, fmt.Errorf("trino engine %s: connection has no url", row.Name)
		}
		service := valueOr(cfg.Value("service_user"), defaultServiceUser)
		admin := valueOr(cfg.Value("admin_user"), defaultAdminUser)
		hc, err := trinoprovider.HTTPClient(d, cfg, requestTimeout)
		if err != nil {
			return nil, fmt.Errorf("trino engine %s: %w", row.Name, err)
		}
		hc = obs.WrapHTTPClient(hc)
		return &Engine{
			logger:    cmp.Or(logger, slog.New(slog.DiscardHandler)),
			dialect:   dl,
			id:        row.ID,
			url:       url,
			proxyHTTP: hc,
			client:    trinoclient.NewWithHTTPClient(url, service, hc),
			admin:     trinoclient.NewWithHTTPClient(url, admin, hc),
		}, nil
	}
}

// New builds an engine for a coordinator URL that speaks dl; tests and tools
// use it.
func New(id, url, serviceUser, adminUser string, d *connections.Dialer, dl queryengine.Dialect) *Engine {
	hc := obs.WrapHTTPClient(d.HTTPClient(requestTimeout))
	return &Engine{
		logger:    slog.New(slog.DiscardHandler),
		dialect:   dl,
		id:        id,
		url:       url,
		proxyHTTP: hc,
		client:    trinoclient.NewWithHTTPClient(url, valueOr(serviceUser, defaultServiceUser), hc),
		admin:     trinoclient.NewWithHTTPClient(url, valueOr(adminUser, defaultAdminUser), hc),
	}
}

func valueOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// Engine is a Trino coordinator.
type Engine struct {
	logger  *slog.Logger
	dialect queryengine.Dialect
	id      string
	// url and proxyHTTP let the BI gateway relay the Trino protocol through
	// the same connection (dialer, CA, admin login) as Baleia's own clients.
	url       string
	proxyHTTP *http.Client
	client    *trinoclient.Client // runs statements; identity set per session
	// admin kills queries by handle and runs the data policy type check
	// (ADR 0028); it never runs a user's statement.
	admin *trinoclient.Client
}

func (e *Engine) ID() string                          { return e.id }
func (e *Engine) ProxyClient() (string, *http.Client) { return e.url, e.proxyHTTP }
func (e *Engine) Kind() string                        { return Kind }
func (e *Engine) Class() queryengine.Class            { return queryengine.ClassFederated }
func (e *Engine) Dialect() queryengine.Dialect        { return e.dialect }
func (e *Engine) Close() error                        { return nil }

// Capabilities of Trino in v1.
func (e *Engine) Capabilities() queryengine.Capabilities {
	return queryengine.Capabilities{
		Dialect:            dialect.Trino,
		IdentityModes:      []string{"impersonation"},
		ReadOnly:           queryengine.ReadOnlyEnforced, // the catalog guard's read-only mode (#92)
		CancelScope:        queryengine.CancelAnyProcess,
		SupportsCancel:     true,
		Transactions:       false,
		MultipleResultSets: false,
		MultipleCatalogs:   true,
		NamespaceDepth:     1,
		SessionSchema:      true,
		SupportsExplain:    true,
		SupportsTimeTravel: true, // Iceberg tables
		SupportsCatalogDDL: true,
		Monitoring:         true,
		IcebergMaintenance: true,
		IdentifierCase:     "lower",
	}
}

// Version is the coordinator's node version.
func (e *Engine) Version(ctx context.Context) (string, error) {
	info, err := e.client.Info(ctx)
	if err != nil {
		return "", err
	}
	return info.NodeVersion.Version, nil
}

// Ping fails while the coordinator is down or still starting.
func (e *Engine) Ping(ctx context.Context) error {
	info, err := e.client.Info(ctx)
	if err != nil {
		return mapError(err)
	}
	if info.Starting {
		return queryengine.NewError(queryengine.CodeUnavailable, Kind, "SERVER_STARTING_UP", "trino is starting")
	}
	return nil
}

// Cancel kills a query by id with the admin identity, from any process. A
// query that already finished is not an error.
func (e *Engine) Cancel(ctx context.Context, h queryengine.QueryHandle) error {
	if h.QueryID == "" {
		return nil
	}
	err := e.admin.KillQuery(ctx, h.QueryID, "cancelled by baleia")
	var qe *trinoclient.QueryError
	if errors.As(err, &qe) && queryGone(qe) {
		return nil // already finished: not an error
	}
	if err != nil {
		return mapError(err)
	}
	return nil
}

func (e *Engine) OpenSession(_ context.Context, spec queryengine.SessionSpec) (queryengine.Session, error) {
	return newSession(e, spec), nil
}

func (e *Engine) Introspector() queryengine.Introspector { return introspector{e: e} }

// queryGone reports kill_query's answer for a query that is no longer
// running. Trino 483 reports it as NOT_SUPPORTED "Target query is not
// running: <id>"; NOT_FOUND covers an unknown id.
func queryGone(qe *trinoclient.QueryError) bool {
	return qe.ErrorName == "NOT_FOUND" ||
		(qe.ErrorName == "NOT_SUPPORTED" && strings.Contains(qe.Message, "is not running"))
}

// MaintenanceStatements renders an Iceberg maintenance run: optimize, then
// expire snapshots and remove orphan files older than retention (a Trino
// duration such as "7d"). An empty retention renders optimize only.
func (e *Engine) MaintenanceStatements(table []string, retention string) ([]string, error) {
	d := e.Dialect()
	name, err := d.QualifiedName(table...)
	if err != nil {
		return nil, fmt.Errorf("invalid table name: %w", err)
	}
	optimize := fmt.Sprintf("ALTER TABLE %s EXECUTE optimize", name)
	if retention == "" {
		return []string{optimize}, nil
	}
	if err := trinoclient.ValidateRetention(retention); err != nil {
		return nil, fmt.Errorf("invalid retention: %w", err)
	}
	r := d.QuoteString(retention)
	return []string{
		optimize,
		fmt.Sprintf("ALTER TABLE %s EXECUTE expire_snapshots(retention_threshold => %s)", name, r),
		fmt.Sprintf("ALTER TABLE %s EXECUTE remove_orphan_files(retention_threshold => %s)", name, r),
	}, nil
}

// IcebergStatement renders one maintenance procedure with its arguments
// (#500). The partition filter is checked again here: a workflow input is
// not a trust boundary, and the statement runs as the engine's identity.
func (e *Engine) IcebergStatement(table []string, op queryengine.IcebergOperation) (string, error) {
	d := e.Dialect()
	name, err := d.QualifiedName(table...)
	if err != nil {
		return "", fmt.Errorf("invalid table name: %w", err)
	}
	var args []string
	switch op.Name {
	case "optimize":
		if op.FileSizeThreshold > 0 {
			args = append(args, "file_size_threshold => "+d.QuoteString(fmt.Sprintf("%dB", op.FileSizeThreshold)))
		}
		if len(op.SortedBy) > 0 {
			cols := make([]string, 0, len(op.SortedBy))
			for _, c := range op.SortedBy {
				cols = append(cols, d.QuoteString(c))
			}
			args = append(args, "sorted_by => ARRAY["+strings.Join(cols, ", ")+"]")
		}
		stmt := fmt.Sprintf("ALTER TABLE %s EXECUTE optimize%s", name, procArgs(args))
		var where []string
		if op.PartitionFilter != "" {
			if err := trinoclient.ValidatePartitionFilter(op.PartitionFilter); err != nil {
				return "", fmt.Errorf("invalid partition filter: %w", err)
			}
			where = append(where, "("+op.PartitionFilter+")")
		}
		if op.SkipFilesNewerThan > 0 {
			where = append(where, fmt.Sprintf(`"$file_modified_time" < current_timestamp - INTERVAL '%d' SECOND`,
				int64(op.SkipFilesNewerThan/time.Second)))
		}
		if len(where) > 0 {
			stmt += " WHERE " + strings.Join(where, " AND ")
		}
		return stmt, nil
	case "optimize_manifests":
		return fmt.Sprintf("ALTER TABLE %s EXECUTE optimize_manifests", name), nil
	case "expire_snapshots", "remove_orphan_files":
		if op.Retention <= 0 {
			return "", fmt.Errorf("%s needs a retention", op.Name)
		}
		args = append(args, "retention_threshold => "+d.QuoteString(trinoDuration(op.Retention)))
		if op.Name == "expire_snapshots" {
			if op.RetainLast > 0 {
				args = append(args, fmt.Sprintf("retain_last => %d", op.RetainLast))
			}
			if op.CleanExpiredMetadata != nil {
				args = append(args, fmt.Sprintf("clean_expired_metadata => %t", *op.CleanExpiredMetadata))
			}
		}
		return fmt.Sprintf("ALTER TABLE %s EXECUTE %s%s", name, op.Name, procArgs(args)), nil
	}
	return "", fmt.Errorf("unknown maintenance operation %q", op.Name)
}

// IcebergMetricsStatements count the table's data files below the target
// size and its manifests, through the $files and $manifests tables.
func (e *Engine) IcebergMetricsStatements(table []string, targetFileSize int64) (smallFiles, manifests string, err error) {
	if len(table) == 0 {
		return "", "", errors.New("invalid table name: empty")
	}
	files, err := e.metadataTable(table, "$files")
	if err != nil {
		return "", "", err
	}
	mans, err := e.metadataTable(table, "$manifests")
	if err != nil {
		return "", "", err
	}
	// content 0 is a data file; delete files are counted from the snapshot.
	smallFiles = fmt.Sprintf("SELECT count(*) FROM %s WHERE content = 0 AND file_size_in_bytes < %d", files, targetFileSize)
	manifests = fmt.Sprintf("SELECT count(*) FROM %s", mans)
	return smallFiles, manifests, nil
}

// IcebergHealthStatements read the table's health from its $snapshots,
// $refs and $properties tables, which the Iceberg connector serves from the
// table's metadata file. The hour and day windows end at now, so the counts
// match the ones Baleia derives from a catalog's snapshot log. Values are
// cast to varchar: the caller reads every column as a string.
func (e *Engine) IcebergHealthStatements(table []string, now time.Time) (queryengine.IcebergHealthSQL, error) {
	if len(table) == 0 {
		return queryengine.IcebergHealthSQL{}, errors.New("invalid table name: empty")
	}
	snapshots, err := e.metadataTable(table, "$snapshots")
	if err != nil {
		return queryengine.IcebergHealthSQL{}, err
	}
	refs, err := e.metadataTable(table, "$refs")
	if err != nil {
		return queryengine.IcebergHealthSQL{}, err
	}
	props, err := e.metadataTable(table, "$properties")
	if err != nil {
		return queryengine.IcebergHealthSQL{}, err
	}
	hourAgo, dayAgo := now.Add(-time.Hour).Unix(), now.Add(-24*time.Hour).Unix()
	return queryengine.IcebergHealthSQL{
		Snapshots: fmt.Sprintf("SELECT CAST(count(*) AS varchar), "+
			"CAST(CAST(to_unixtime(min(committed_at)) * 1000 AS bigint) AS varchar), "+
			"CAST(count_if(committed_at >= from_unixtime(%d)) AS varchar), "+
			"CAST(count_if(committed_at >= from_unixtime(%d)) AS varchar) FROM %s", hourAgo, dayAgo, snapshots),
		Current: fmt.Sprintf("SELECT CAST(s.snapshot_id AS varchar), json_format(CAST(s.summary AS json)) "+
			"FROM %s s JOIN %s r ON r.snapshot_id = s.snapshot_id WHERE r.name = 'main' AND r.type = 'BRANCH'", snapshots, refs),
		Properties: fmt.Sprintf("SELECT key, value FROM %s", props),
	}, nil
}

// IcebergSnapshotStatements read the table's $snapshots and $refs, newest
// snapshot first. Page.Limit is a number the caller bounded; ids and times are
// numbers, never text from a request, so nothing here is quoted twice.
func (e *Engine) IcebergSnapshotStatements(table []string, page queryengine.IcebergSnapshotPage) (queryengine.IcebergSnapshotSQL, error) {
	if len(table) == 0 {
		return queryengine.IcebergSnapshotSQL{}, errors.New("invalid table name: empty")
	}
	if page.Limit < 1 {
		return queryengine.IcebergSnapshotSQL{}, errors.New("invalid snapshot page: the limit must be positive")
	}
	snapshots, err := e.metadataTable(table, "$snapshots")
	if err != nil {
		return queryengine.IcebergSnapshotSQL{}, err
	}
	refs, err := e.metadataTable(table, "$refs")
	if err != nil {
		return queryengine.IcebergSnapshotSQL{}, err
	}
	if page.MaxRefs < 1 {
		return queryengine.IcebergSnapshotSQL{}, errors.New("invalid snapshot page: the ref limit must be positive")
	}
	const committed = "CAST(round(to_unixtime(committed_at) * 1000) AS bigint)"
	var where string
	switch {
	case page.ID != nil:
		where = fmt.Sprintf(" WHERE snapshot_id = %d", *page.ID)
	case page.After != nil:
		where = fmt.Sprintf(" WHERE %[1]s < %[2]d OR (%[1]s = %[2]d AND snapshot_id < %[3]d)",
			committed, page.After.CommittedMs, page.After.SnapshotID)
	}
	// The rows are numbered in the order the page needs and cut by that
	// number: the cut and the order are the statement's own, whatever the
	// engine does with an ORDER BY inside a subquery, and the row limit stays
	// out of the SQL text (it is dialect SQL, internal/dialect).
	return queryengine.IcebergSnapshotSQL{
		Snapshots: fmt.Sprintf("SELECT CAST(snapshot_id AS varchar), CAST(ms AS varchar), operation, CAST(parent_id AS varchar), summary_json "+
			"FROM (SELECT snapshot_id, %s AS ms, operation, parent_id, json_format(CAST(summary AS json)) AS summary_json, "+
			"row_number() OVER (ORDER BY committed_at DESC, snapshot_id DESC) AS rn FROM %s%s) AS page "+
			"WHERE rn <= %d ORDER BY rn", committed, snapshots, where, page.Limit),
		Refs: fmt.Sprintf("SELECT name, type, CAST(snapshot_id AS varchar) FROM ("+
			"SELECT name, type, snapshot_id, row_number() OVER (ORDER BY CASE WHEN name = 'main' THEN 0 ELSE 1 END, name) AS rn FROM %s) AS refs "+
			"WHERE rn <= %d ORDER BY rn", refs, page.MaxRefs),
	}, nil
}

// TimeTravelSQL reads the table as of a snapshot, with Trino's FOR VERSION AS OF.
func (e *Engine) TimeTravelSQL(table []string, snapshotID int64) (string, error) {
	name, err := e.Dialect().QualifiedName(table...)
	if err != nil {
		return "", fmt.Errorf("invalid table name: %w", err)
	}
	return fmt.Sprintf("SELECT *\nFROM %s FOR VERSION AS OF %d", name, snapshotID), nil
}

// metadataTable names one of the table's Iceberg metadata tables: the last
// part of table with suffix ($files, $snapshots, …), quoted by the dialect.
func (e *Engine) metadataTable(table []string, suffix string) (string, error) {
	last := len(table) - 1
	parts := append(append([]string{}, table[:last]...), table[last]+suffix)
	name, err := e.Dialect().QualifiedName(parts...)
	if err != nil {
		return "", fmt.Errorf("invalid table name: %w", err)
	}
	return name, nil
}

func procArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return "(" + strings.Join(args, ", ") + ")"
}

// trinoDuration spells d in the largest whole unit Trino's retention
// accepts (days, hours or minutes), rounding a remainder up to a minute.
func trinoDuration(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return fmt.Sprintf("%dm", (d+time.Minute-1)/time.Minute)
}

// ExpressionTypes returns Trino's type of each expression evaluated over
// table, for the data policy type check (ADR 0028). It runs as the admin
// identity, which data policies never filter, and reads no rows: the
// statement is "SELECT e1, e2, ... FROM table WHERE false", and the types
// come from the result's columns. exprs must already have passed
// datapolicy.Compile; they are written into the statement as they are.
func (e *Engine) ExpressionTypes(ctx context.Context, catalogToken string, table, exprs []string) ([]string, error) {
	if len(exprs) == 0 {
		return nil, errors.New("no expression to type")
	}
	name, err := e.Dialect().QualifiedName(table...)
	if err != nil {
		return nil, fmt.Errorf("invalid table name: %w", err)
	}
	sql := fmt.Sprintf("SELECT %s FROM %s WHERE false", strings.Join(exprs, ", "), name)
	var opts trinoclient.ExecuteOptions
	if catalogToken != "" {
		opts.ExtraCredentials = map[string]string{catalogTokenCredential: catalogToken}
	}
	res, err := e.admin.ExecuteWithOptions(ctx, sql, opts)
	if err != nil {
		return nil, err
	}
	if len(res.Columns) != len(exprs) {
		return nil, fmt.Errorf("trino returned %d columns for %d expressions", len(res.Columns), len(exprs))
	}
	types := make([]string, 0, len(res.Columns))
	for _, c := range res.Columns {
		types = append(types, c.Type)
	}
	return types, nil
}

var _ queryengine.ExpressionTyper = (*Engine)(nil)
var _ queryengine.QueryResourcesReader = (*Engine)(nil)
var _ queryengine.QueryPlanReader = (*Engine)(nil)
var _ queryengine.IcebergSnapshotReader = (*Engine)(nil)

// QueryResources reads the query's statistics from the coordinator as the
// admin identity, which sees every user's queries (#407).
func (e *Engine) QueryResources(ctx context.Context, queryID string) (queryengine.QueryResources, error) {
	qi, err := e.admin.GetQuery(ctx, queryID)
	if errors.Is(err, trinoclient.ErrQueryGone) {
		return queryengine.QueryResources{}, queryengine.ErrQueryUnknown
	}
	if err != nil {
		return queryengine.QueryResources{}, err
	}
	r := qi.Resources()
	return queryengine.QueryResources{
		PeakMemoryBytes: r.PeakMemoryBytes,
		ProcessedRows:   r.ProcessedRows,
		ProcessedBytes:  r.ProcessedBytes,
		OutputRows:      r.OutputRows,
		OutputBytes:     r.OutputBytes,
		QueuedMs:        r.QueuedMs,
		PlanningMs:      r.PlanningMs,
	}, nil
}

// QueryStages reads the stages and operators the coordinator measured for one
// query, as the admin identity (#1212). The coordinator keeps a finished query
// for a limited time (query.min-expire-age, query.max-history): after that the
// answer is ErrQueryUnknown. Plans, predicates and operator info are not read.
func (e *Engine) QueryStages(ctx context.Context, queryID string) (queryengine.QueryStages, error) {
	tree, err := e.admin.GetQueryStages(ctx, queryID)
	if errors.Is(err, trinoclient.ErrQueryGone) {
		return queryengine.QueryStages{}, queryengine.ErrQueryUnknown
	}
	if err != nil {
		return queryengine.QueryStages{}, err
	}
	out := queryengine.QueryStages{Truncated: tree.Truncated, Stages: make([]queryengine.QueryStage, 0, len(tree.Stages))}
	for _, s := range tree.Stages {
		stage := queryengine.QueryStage{
			ID: s.ID, ParentID: s.ParentID, State: s.State, Tasks: s.Tasks,
			CPUMs: s.CPUMs, ScheduledMs: s.ScheduledMs, BlockedMs: s.BlockedMs,
			InputRows: s.InputRows, InputBytes: s.InputBytes,
			OutputRows: s.OutputRows, OutputBytes: s.OutputBytes,
			PeakMemoryBytes: s.PeakMemoryBytes, SpilledBytes: s.SpilledBytes,
			TaskCPUMsMin: s.TaskCPUMsMin, TaskCPUMsMax: s.TaskCPUMsMax,
			OperatorsTruncated: s.OperatorsTruncated,
			Operators:          make([]queryengine.QueryOperator, 0, len(s.Operators)),
		}
		for _, o := range s.Operators {
			stage.Operators = append(stage.Operators, queryengine.QueryOperator{
				Type: o.Type, PlanNodeID: o.PlanNodeID,
				CPUMs: o.CPUMs, WallMs: o.WallMs, BlockedMs: o.BlockedMs,
				InputRows: o.InputRows, InputBytes: o.InputBytes,
				OutputRows: o.OutputRows, OutputBytes: o.OutputBytes,
				PeakMemoryBytes: o.PeakMemoryBytes, SpilledBytes: o.SpilledBytes,
			})
		}
		out.Stages = append(out.Stages, stage)
	}
	return out, nil
}
