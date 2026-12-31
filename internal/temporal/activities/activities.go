package activities

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"sync/atomic"
	"time"

	"github.com/maltzsama/baleia/internal/audit"
	auditexport "github.com/maltzsama/baleia/internal/audit/export"
	"github.com/maltzsama/baleia/internal/audit/offload"
	"github.com/maltzsama/baleia/internal/audit/retention"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	identityldap "github.com/maltzsama/baleia/internal/identity/ldap"
	"github.com/maltzsama/baleia/internal/metrics"
	"github.com/maltzsama/baleia/internal/monitoring/events"
	"github.com/maltzsama/baleia/internal/opavalidator"
	"github.com/maltzsama/baleia/internal/policy"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/webhooks"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
)

var defaultActivities *Activities

// engineSource returns the engine statements run on; *queryengine.Manager
// implements it. Until executions carry their target's engine (#13 PR 3),
// everything runs on the default Trino engine.
type engineSource interface {
	Get(ctx context.Context, engineID db.UUID) (queryengine.Engine, error)
	DefaultTrino(ctx context.Context) (queryengine.Engine, error)
}

type Activities struct {
	// clusterPrunedAt is when a poll pass last pruned the cluster samples, in
	// Unix nanoseconds; 0 before the first.
	clusterPrunedAt atomic.Int64

	logger *slog.Logger
	// dialects split and gate scripts by the target engine's dialect.
	dialects *dialect.Registry
	metrics  workerMetrics
	// store is the GORM store every activity persists through (ADR 0020).
	// The field keeps the sqlc-shaped interface so unit tests can inject a
	// fake; production always holds *repo.Repo.
	store  db.Querier
	notify events.Transport
	// webhook publishes domain events for webhook delivery (ADR 0022); nil
	// when webhooks are disabled.
	webhook func(ctx context.Context, ev webhooks.Event)
	engines engineSource
	monitor lensMonitor
	results resultWriter
	cfg     *config.Config
	// keyring opens stored connection credentials (table health talks to the
	// catalog manager). May be nil on a fresh install with no credentials.
	keyring *crypto.Keyring
	// connections reads metadata from catalog managers (table health).
	connections *connections.Registry
	// metadata stores catalog metadata snapshots (#15).
	metadata metadataSyncer
	// observeEngine observes a federated engine's catalogs (#17).
	observeEngine engineObserver
	// resultPolicies digests what data policies do to the runner of each
	// statement, so its stored rows are read only while that holds.
	resultPolicies resultaccess.Policies
	// audit records data operations (#45; call sites #43).
	audit audit.Recorder
	// reconcileEngine reconciles a federated engine's bindings (#37).
	reconcileEngine engineReconciler
	// sweepEphemeral drops expired connection-test catalogs (#12).
	sweepEphemeral ephemeralSweeper
	// auditExport ships audit events to OpenSearch (#50); nil when disabled.
	auditExport *auditexport.Exporter
	// auditOffload writes audit events to the S3 cold sink (ADR 0024); nil when
	// the cold bucket is not configured.
	auditOffload *offload.Offloader
	// queryHistoryOffload writes query executions and their statements to the
	// S3 cold sink (ADR 0024); nil when the query-history cold bucket is not
	// configured.
	queryHistoryOffload *offload.Offloader
	// auditRetain and queryHistoryRetain drop past-hot-window partitions, gated
	// on the cold-sink cursor and manifest.
	auditRetain        *retention.Retain
	queryHistoryRetain []*retention.Retain
	// resultPurger deletes stored query results older than resultRetention.
	resultPurger    resultPurger
	resultRetention time.Duration
	// retentionAllowance is, per stream, how old its oldest partition may get
	// before retention is behind (ADR 0026).
	retentionAllowance map[string]time.Duration
	// temporalClient signals the adaptive admission gate (#551, #579). Nil in
	// tests that build activities without a worker client.
	temporalClient client.Client
	// dataPolicies re-issues the published data policy revision (ADR 0028);
	// nil while data policies are off.
	dataPolicies *datapolicy.Publisher
	// regoStore holds each catalog's hosted Rego draft (ADR 0034); nil when
	// data policies are off.
	regoStore dataPolicyRegoStore
	// opaValidator calls the OPA validator service (ADR 0034); nil when its
	// address is not configured.
	opaValidator *opavalidator.Client
	// directoryDialer reaches LDAP servers; nil refuses every directory dial.
	directoryDialer identityldap.Dialer
}

// SetDirectoryDialer wires the dialer directory reconciliation reaches LDAP
// servers through (docs/adr/0011).
func (a *Activities) SetDirectoryDialer(d identityldap.Dialer) { a.directoryDialer = d }

// SetTemporal wires the client the cluster poller signals admission with.
func (a *Activities) SetTemporal(c client.Client) { a.temporalClient = c }

// SetAuditExporter wires the audit export pass (#50).
func (a *Activities) SetAuditExporter(e *auditexport.Exporter) { a.auditExport = e }

// SetAudit wires the audit recorder (#45).
func (a *Activities) SetAudit(r audit.Recorder) { a.audit = r }

// SetResultPolicies wires what records the data policy effect of each
// statement; the zero value records nothing.
func (a *Activities) SetResultPolicies(p resultaccess.Policies) { a.resultPolicies = p }

// SetWebhook wires the best-effort webhook publisher (ADR 0022).
func (a *Activities) SetWebhook(fn func(ctx context.Context, ev webhooks.Event)) { a.webhook = fn }

// resultWriter stores a statement's result, encrypted (resultstore.Store). It
// is an interface so tests can inject a fake.
type resultWriter interface {
	Put(ctx context.Context, executionID string, position, resultIndex int, r io.Reader) (string, int64, error)
}

func New(logger *slog.Logger, notify events.Transport, store db.Querier, cfg *config.Config, keyring *crypto.Keyring, conns *connections.Registry, engines engineSource, mon lensMonitor, results resultWriter, dialects *dialect.Registry) *Activities {
	a := &Activities{
		logger:      cmp.Or(logger, slog.New(slog.DiscardHandler)),
		dialects:    dialects,
		store:       store,
		notify:      notify,
		engines:     engines,
		monitor:     mon,
		results:     results,
		cfg:         cfg,
		keyring:     keyring,
		connections: conns,
		audit:       audit.Nop{},
	}
	defaultActivities = a
	return a
}

// (EnsureCatalog activity and listRemoteCatalogs helper were removed in
// CR-017 §I3. With the baleia-trino-catalog-store plugin in place, Trino
// loads catalogs from trino_catalog_registry at boot — there is no longer a
// "Trino lost the catalog after a restart" scenario that the activity used
// to cover. Creating a catalog row is now the write-through flow in the
// CreateCatalog handler (handlers_catalogs_write.go), which also handles
// runtime propagation via CREATE CATALOG.)

func Register(w worker.Worker, a *Activities) {
	w.RegisterActivity(SplitSQL)
	w.RegisterActivity(SchedulePassSucceeded)
	w.RegisterActivity(CreateStatementRecords)
	w.RegisterActivity(ExecuteScript)
	w.RegisterActivity(AbandonStatements)
	w.RegisterActivity(CompleteExecution)
	w.RegisterActivity(FailExecution)
	w.RegisterActivity(LensPollTrinoQueries)
	w.RegisterActivity(LensPollTrinoCluster)
	w.RegisterActivity(ListEnabledIcebergCatalogs)
	w.RegisterActivity(LensAnalyzeTableHealth)
	w.RegisterActivity(LensRunMaintenance)
	w.RegisterActivity(PlanMaintenanceRound)
	w.RegisterActivity(RunMaintenanceOperation)
	w.RegisterActivity(FailMaintenanceRun)
	w.RegisterActivity(CloseMaintenanceRun)
	w.RegisterActivity(RetrieverRefresh)
	w.RegisterActivity(RetrieverDispatch)
	w.RegisterActivity(AdvanceRetrieverSchedule)
	w.RegisterActivity(SyncCatalogMetadata)
	w.RegisterActivity(EnsureAuditPartitions)
	w.RegisterActivity(ExportAuditEvents)
	w.RegisterActivity(OffloadAudit)
	w.RegisterActivity(OffloadQueryHistory)
	w.RegisterActivity(RetainAudit)
	w.RegisterActivity(RetainQueryHistory)
	w.RegisterActivity(ReconcileCatalogs)
	w.RegisterActivity(ReconcileDirectories)
	w.RegisterActivity(SweepEphemeralCatalogs)
	w.RegisterActivity(RefreshEngineCatalogs)
	w.RegisterActivity(ListSyncableCatalogs)
	w.RegisterActivity(CleanupExpiredTokens)
	w.RegisterActivity(PurgeResults)
	w.RegisterActivity(ReissueDataPolicies)
	w.RegisterActivity(ValidateDataPolicyRego)
	w.RegisterActivity(RefreshTablePopularity)
	w.RegisterActivity(RecordQueueState)
	w.RegisterActivity(RecordQueueAdmission)
	w.RegisterActivity(RecordQueueTimeout)
	w.RegisterActivity(MarkQueued)
	w.RegisterActivity(MarkAdmitted)
	w.RegisterActivity(AgentSlotAvailable)
}

type SplitSQLParams struct {
	SQL string
	// Dialect splits and gates the script: the target engine's.
	Dialect string
}

// paramsDialect is the dialect an activity input names.
func (a *Activities) paramsDialect(name string) (dialect.Dialect, error) {
	d, ok := a.dialects.Get(name)
	if !ok {
		return nil, temporal.NewNonRetryableApplicationError("unknown dialect "+name, "editor_rejected", nil)
	}
	return d, nil
}

type SplitSQLResult struct {
	Statements []string
}

func SplitSQL(ctx context.Context, params SplitSQLParams) (*SplitSQLResult, error) {
	return defaultActivities.splitSQL(ctx, params)
}

func (a *Activities) splitSQL(ctx context.Context, params SplitSQLParams) (*SplitSQLResult, error) {
	// I5 (CR-017): catalog management goes through the Baleia UI, never the
	// SQL editor. With dynamic catalog.management — which is global — any
	// user with query access could CREATE CATALOG pointed at arbitrary hosts
	// (exfiltration) or DROP another user's catalog. Reject it here, per
	// statement, before the workflow starts any statement. The editor gate also
	// rejects EXECUTE IMMEDIATE smuggling catalog DDL and SET SESSION
	// AUTHORIZATION. The script is split with the target engine's dialect.
	d, err := a.paramsDialect(params.Dialect)
	if err != nil {
		return nil, err
	}
	stmts, err := policy.EditorStatements(d, params.SQL)
	if err != nil {
		// The same script fails the same way: retrying only delays the answer.
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "editor_rejected", err)
	}
	if len(stmts) == 0 {
		stmts = []string{params.SQL}
	}
	// A view made here is SECURITY INVOKER unless it says otherwise (#1152).
	// The statement records keep this text, so history shows what ran.
	for i, s := range stmts {
		stmts[i] = policy.InvokerViews(d, s)
	}
	return &SplitSQLResult{Statements: stmts}, nil
}

type CreateStatementRecordsParams struct {
	ExecutionID       string
	Statements        []string
	RerunExecutionID  string
	RerunFromPosition int32
}

// CreateStatementRecordsResult is the SQL the execution actually runs: the
// split statements, or the copied statements of a rerun source (#111).
type CreateStatementRecordsResult struct {
	Statements []string
}

func CreateStatementRecords(ctx context.Context, params CreateStatementRecordsParams) (*CreateStatementRecordsResult, error) {
	return defaultActivities.createStatementRecords(ctx, params)
}

func (a *Activities) createStatementRecords(ctx context.Context, params CreateStatementRecordsParams) (*CreateStatementRecordsResult, error) {
	var execID db.UUID
	if err := execID.Scan(params.ExecutionID); err != nil {
		return nil, err
	}

	statements := params.Statements
	if params.RerunExecutionID != "" {
		var srcID db.UUID
		if err := srcID.Scan(params.RerunExecutionID); err != nil {
			return nil, err
		}
		src, err := a.workbench().ListQueryStatements(ctx, srcID)
		if err != nil {
			return nil, err
		}
		from := params.RerunFromPosition
		if from < 1 {
			from = 1
		}
		statements = nil
		for _, stmt := range src {
			if stmt.Position >= from {
				statements = append(statements, stmt.Sql)
			}
		}
	}

	for i, sql := range statements {
		_, err := a.workbench().CreateQueryStatement(ctx, db.CreateQueryStatementParams{
			ExecutionID: execID,
			Position:    int32(i + 1),
			Sql:         sql,
			Status:      "pending",
		})
		if err != nil {
			return nil, fmt.Errorf("create statement record %d: %w", i+1, err)
		}
	}
	return &CreateStatementRecordsResult{Statements: statements}, nil
}

// resultSet is one entry of query_statements.result_sets.
type resultSet struct {
	ResultIndex int    `json:"result_index"`
	ResultKey   string `json:"result_key"`
	Rows        int64  `json:"rows"`
	Bytes       int64  `json:"bytes"`
	Truncated   bool   `json:"truncated"`
}

// resultSets renders the stored results of a statement: today at most one,
// at result_index 0 (the layout already allows more).
func resultSets(o StatementOutcome) []byte {
	sets := []resultSet{}
	if o.ResultKey != "" {
		sets = append(sets, resultSet{ResultKey: o.ResultKey, Rows: o.RowCount, Bytes: o.ResultBytes, Truncated: o.Truncated})
	}
	out, _ := json.Marshal(sets)
	return out
}

// recordOutcome ends the running statement at o.Position. The update is
// conditional on status='running', so it never overwrites a statement that
// was already abandoned.
func (a *Activities) recordOutcome(ctx context.Context, execID db.UUID, o StatementOutcome) error {
	statements, err := a.workbench().ListQueryStatements(ctx, execID)
	if err != nil {
		return err
	}
	for _, s := range statements {
		if s.Position != o.Position {
			continue
		}
		_, err := a.workbench().UpdateQueryStatement(ctx, db.UpdateQueryStatementParams{
			ID:            s.ID,
			Status:        o.Status,
			EngineQueryID: optional(o.EngineQueryID),
			ResultSets:    resultSets(o),
			RowsReturned:  &o.RowCount,
			DurationMs:    &o.DurationMs,
			ErrorMessage:  optional(o.Error),
			ErrorCode:     optional(o.ErrorCode),
			UpdateCount:   o.UpdateCount,
			ErrorLine:     positive(o.ErrorLine, o.ErrorColumn),
			ErrorColumn:   positive(o.ErrorColumn, o.ErrorLine),
			FinishedAt:    db.Timestamptz{Time: time.Now(), Valid: true},
			ResultKey:     optional(o.ResultKey),
			ResultBytes:   &o.ResultBytes,
			Truncated:     o.Truncated,
		})
		if errors.Is(err, db.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// The execution's result_key points at the last statement that
		// produced a result set; statements run in order, so later ones win.
		if o.ResultKey != "" {
			if err := a.workbench().SetExecutionResult(ctx, db.SetExecutionResultParams{
				ID:        execID,
				ResultKey: &o.ResultKey,
			}); err != nil {
				return fmt.Errorf("set execution result: %w", err)
			}
		}
		return nil
	}
	return nil
}

// positive is v as a stored position when both halves of an error position are
// set and fit, else nil: a line without its column cannot be marked, so neither
// is stored.
func positive(v, other int) *int32 {
	if v < 1 || other < 1 || v > math.MaxInt32 || other > math.MaxInt32 {
		return nil
	}
	n := int32(v)
	return &n
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type CompleteExecutionParams struct {
	ExecutionID  string
	Status       string
	RowsReturned int64
	DurationMs   int64
}

func CompleteExecution(ctx context.Context, params CompleteExecutionParams) error {
	return defaultActivities.completeExecution(ctx, params)
}

func (a *Activities) completeExecution(ctx context.Context, params CompleteExecutionParams) error {
	var execID db.UUID
	if err := execID.Scan(params.ExecutionID); err != nil {
		return err
	}

	_, err := a.workbench().UpdateQueryExecution(ctx, db.UpdateQueryExecutionParams{
		ID:           execID,
		Status:       params.Status,
		RowsReturned: &params.RowsReturned,
		DurationMs:   &params.DurationMs,
	})
	if errors.Is(err, db.ErrNoRows) {
		// The execution was cancelled (or already terminal); do not overwrite it.
		return nil
	}
	return err
}

type FailExecutionParams struct {
	ExecutionID  string
	ErrorMessage string
	// ErrorCode, when set, is stored on the execution: a run that failed
	// before any statement ran has no statement to carry it (#399).
	ErrorCode string
}

func FailExecution(ctx context.Context, params FailExecutionParams) error {
	return defaultActivities.failExecution(ctx, params)
}

func (a *Activities) failExecution(ctx context.Context, params FailExecutionParams) error {
	var execID db.UUID
	if err := execID.Scan(params.ExecutionID); err != nil {
		return err
	}

	var err error
	if params.ErrorCode != "" {
		_, err = a.workbench().FailQueryExecution(ctx, db.FailQueryExecutionParams{
			ID:        execID,
			ErrorCode: &params.ErrorCode,
		})
	} else {
		_, err = a.workbench().UpdateQueryExecution(ctx, db.UpdateQueryExecutionParams{
			ID:     execID,
			Status: "failed",
		})
	}
	if errors.Is(err, db.ErrNoRows) {
		// The execution was cancelled (or already terminal); do not overwrite it.
		return nil
	}
	return err
}

// workerMetrics are the worker's producers (#87); nil-safe, zero without
// SetMetrics.
type workerMetrics struct {
	engine     *metrics.Engine
	schedules  *metrics.Schedules
	metadata   *metrics.Metadata
	directory  *metrics.Directory
	workload   *metrics.Workload
	monitoring *metrics.Monitoring
	retention  *metrics.Retention
}

// SetMetrics registers the worker's producers on reg. Result storage is
// instrumented where it is built (internal/app).
func (a *Activities) SetMetrics(reg *metrics.Registry) {
	a.metrics = workerMetrics{
		engine:     reg.Engine(),
		schedules:  reg.Schedules(),
		metadata:   reg.Metadata(),
		directory:  reg.Directory(),
		workload:   reg.Workload(),
		monitoring: reg.Monitoring(),
		retention:  reg.Retention(),
	}
}

// passDone records a successful pass of a schedule.
func (a *Activities) passDone(schedule string, err error) {
	if a != nil && err == nil {
		a.metrics.schedules.Succeeded(schedule)
	}
}

// SchedulePassSucceededParams names the schedule whose pass completed.
type SchedulePassSucceededParams struct{ Schedule string }

// SchedulePassSucceeded records a completed pass of a scheduled workflow that
// does more than one activity (table health, retriever dispatch): the
// workflow calls it last, so the gauge never runs ahead of the pass.
func SchedulePassSucceeded(ctx context.Context, params SchedulePassSucceededParams) error {
	defaultActivities.passDone(params.Schedule, nil)
	return nil
}
