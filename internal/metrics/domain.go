package metrics

import (
	"cmp"
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Domain producers. Each is registered by its constructor on the Registry
// and is nil-safe: code built without metrics (tests, tools) holds nil.

// Auth counts authentication attempts.
type Auth struct{ attempts *prometheus.CounterVec }

// Auth registers baleia_auth_attempts_total{kind,outcome}.
func (r *Registry) Auth() *Auth {
	a := &Auth{attempts: prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: Namespace, Name: "auth_attempts_total", Help: "Authentication attempts by kind and outcome.",
	}, []string{"kind", "outcome"})}
	r.reg.MustRegister(a.attempts)
	return a
}

// Auth kinds and outcomes (bounded).
const (
	AuthPassword = "password"
	AuthOIDC     = "oidc"
	AuthLDAP     = "ldap"
	AuthRefresh  = "refresh"
	// Password-reset operations (#51), bounded so the kind label stays low
	// cardinality.
	AuthPasswordResetRequest = "password_reset_request"
	AuthPasswordResetConfirm = "password_reset_confirm"

	OutcomeSuccess            = "success"
	OutcomeInvalidCredentials = "invalid_credentials"
	OutcomeRateLimited        = "rate_limited"
	OutcomeError              = "error"
)

// Attempt records one authentication attempt.
func (a *Auth) Attempt(kind, outcome string) {
	if a == nil {
		return
	}
	a.attempts.WithLabelValues(kind, outcome).Inc()
}

// Authz counts access the checker refused.
type Authz struct{ denials *prometheus.CounterVec }

// Authz registers baleia_authz_denials_total{resource,reason}.
func (r *Registry) Authz() *Authz {
	a := &Authz{denials: prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: Namespace, Name: "authz_denials_total", Help: "Authorization denials by resource and reason.",
	}, []string{"resource", "reason"})}
	r.reg.MustRegister(a.denials)
	return a
}

// Denied records a refusal; reason is not_found or forbidden.
func (a *Authz) Denied(resource, reason string) {
	if a == nil {
		return
	}
	a.denials.WithLabelValues(resource, reason).Inc()
}

// Storage counts object-storage operations.
type Storage struct {
	ops   *prometheus.CounterVec
	bytes *prometheus.CounterVec
}

// Storage registers baleia_storage_operations_total{operation,outcome} and
// baleia_storage_bytes_total{operation}.
func (r *Registry) Storage() *Storage {
	s := &Storage{
		ops: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Name: "storage_operations_total", Help: "Object storage operations by operation and outcome.",
		}, []string{"operation", "outcome"}),
		bytes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Name: "storage_bytes_total", Help: "Bytes moved to or from object storage.",
		}, []string{"operation"}),
	}
	r.reg.MustRegister(s.ops, s.bytes)
	return s
}

// Op records one put, get or delete.
func (s *Storage) Op(operation string, err error, bytes int64) {
	if s == nil {
		return
	}
	outcome := OutcomeSuccess
	if err != nil {
		outcome = OutcomeError
	}
	s.ops.WithLabelValues(operation, outcome).Inc()
	if bytes > 0 {
		s.bytes.WithLabelValues(operation).Add(float64(bytes))
	}
}

// Engine records statements run on query engines.
type Engine struct {
	statements *prometheus.CounterVec
	duration   *prometheus.HistogramVec
	errors     *prometheus.CounterVec
	rows       *prometheus.CounterVec
	bytes      *prometheus.CounterVec
}

// Engine registers the baleia_engine_* metrics, labelled by engine kind.
func (r *Registry) Engine() *Engine {
	e := &Engine{
		statements: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Name: "engine_statements_total", Help: "Statements by engine kind and outcome.",
		}, []string{"engine", "outcome"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: Namespace, Name: "engine_statement_duration_seconds", Help: "Statement duration by engine kind.",
			Buckets: []float64{.05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 300, 900, 3600},
		}, []string{"engine"}),
		errors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Name: "engine_errors_total", Help: "Statement errors by engine kind and error code.",
		}, []string{"engine", "code"}),
		rows: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Name: "engine_rows_returned_total", Help: "Rows returned by engine kind.",
		}, []string{"engine"}),
		bytes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Name: "engine_result_bytes_total", Help: "Result bytes stored by engine kind.",
		}, []string{"engine"}),
	}
	r.reg.MustRegister(e.statements, e.duration, e.errors, e.rows, e.bytes)
	return e
}

// Statement outcomes.
const (
	StatementSuccess   = "success"
	StatementError     = "error"
	StatementCancelled = "cancelled"
	StatementTruncated = "truncated"
)

// Statement records one statement; code is the engine error's code (the
// bounded queryengine codes) for errors.
func (e *Engine) Statement(engine, outcome, code string, d time.Duration, rows, bytes int64) {
	if e == nil {
		return
	}
	if engine == "" {
		engine = "unknown"
	}
	e.statements.WithLabelValues(engine, outcome).Inc()
	e.duration.WithLabelValues(engine).Observe(d.Seconds())
	if outcome == StatementError {
		if code == "" {
			code = "unknown"
		}
		e.errors.WithLabelValues(engine, code).Inc()
	}
	if rows > 0 {
		e.rows.WithLabelValues(engine).Add(float64(rows))
	}
	if bytes > 0 {
		e.bytes.WithLabelValues(engine).Add(float64(bytes))
	}
}

// Catalog records catalog DDL and exports bindings by lifecycle state.
type Catalog struct{ ddl *prometheus.CounterVec }

// Catalog registers baleia_catalog_ddl_total{action,outcome}.
func (r *Registry) Catalog() *Catalog {
	c := &Catalog{ddl: prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: Namespace, Name: "catalog_ddl_total", Help: "Catalog DDL sent to engines by action and outcome.",
	}, []string{"action", "outcome"})}
	r.reg.MustRegister(c.ddl)
	return c
}

// DDL records a create, replace or drop.
func (c *Catalog) DDL(action string, err error) {
	if c == nil {
		return
	}
	outcome := OutcomeSuccess
	if err != nil {
		outcome = OutcomeError
	}
	c.ddl.WithLabelValues(action, outcome).Inc()
}

// WatchBindingStates exports baleia_catalogs_by_state{state} from count,
// which returns managed bindings per lifecycle state (#38).
func (r *Registry) WatchBindingStates(logger *slog.Logger, count func(ctx context.Context) (map[string]int64, error)) {
	r.reg.MustRegister(&statesCollector{logger: cmp.Or(logger, slog.New(slog.DiscardHandler)), count: count})
}

var catalogsByState = prometheus.NewDesc(Namespace+"_catalogs_by_state", "Managed catalog bindings by lifecycle state.", []string{"state"}, nil)

type statesCollector struct {
	logger *slog.Logger
	count  func(ctx context.Context) (map[string]int64, error)
}

func (c *statesCollector) Describe(ch chan<- *prometheus.Desc) { ch <- catalogsByState }

func (c *statesCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	counts, err := c.count(ctx)
	if err != nil {
		c.logger.WarnContext(ctx, "catalogs_by_state", "err", err)
		return
	}
	for _, state := range []string{"provisioning", "active", "updating", "error", "deprovisioning", "disabled"} {
		ch <- prometheus.MustNewConstMetric(catalogsByState, prometheus.GaugeValue, float64(counts[state]), state)
	}
}

// Schedules records the last successful pass of each recurring job (#85).
type Schedules struct{ last *prometheus.GaugeVec }

// Schedules registers baleia_schedule_last_success_timestamp_seconds{schedule};
// schedule is one of the IDs given to schedules.Ensure (bounded).
func (r *Registry) Schedules() *Schedules {
	s := &Schedules{last: prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: Namespace, Name: "schedule_last_success_timestamp_seconds", Help: "Unix time of the last successful pass of a schedule.",
	}, []string{"schedule"})}
	r.reg.MustRegister(s.last)
	return s
}

// WatchScheduleIntervals exports baleia_schedule_interval_seconds{schedule}
// from intervals, which returns the cadence of each schedule an operator can
// change (#1335). It is read at every scrape, so every worker reports the
// stored value whether or not it ran the last pass and whether or not that
// pass succeeded. A failed read keeps the last value that was read; nothing is
// exported only before the first successful one.
func (r *Registry) WatchScheduleIntervals(logger *slog.Logger, intervals func(ctx context.Context) (map[string]time.Duration, error)) {
	r.reg.MustRegister(&intervalsCollector{logger: cmp.Or(logger, slog.New(slog.DiscardHandler)), intervals: intervals})
}

var scheduleInterval = prometheus.NewDesc(Namespace+"_schedule_interval_seconds", "Seconds between passes of a schedule whose interval is configurable (#1335).", []string{"schedule"}, nil)

type intervalsCollector struct {
	logger    *slog.Logger
	intervals func(ctx context.Context) (map[string]time.Duration, error)

	mu   sync.Mutex
	last map[string]time.Duration
}

func (c *intervalsCollector) Describe(ch chan<- *prometheus.Desc) { ch <- scheduleInterval }

func (c *intervalsCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	every, err := c.intervals(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		// Keep exporting the last value read: a gauge that disappears makes
		// the stale-schedule alert fall back to the default interval.
		c.logger.WarnContext(ctx, "schedule_interval_seconds", "err", err)
		every = c.last
	} else {
		c.last = every
	}
	for schedule, d := range every {
		ch <- prometheus.MustNewConstMetric(scheduleInterval, prometheus.GaugeValue, d.Seconds(), schedule)
	}
}

// Succeeded records a successful pass now.
func (s *Schedules) Succeeded(schedule string) {
	if s == nil {
		return
	}
	s.last.WithLabelValues(schedule).SetToCurrentTime()
}

// Retention records, per stream, how old the oldest partition still in the
// database is and how old retention allows it to get (ADR 0026), so an alert can
// tell a backlog from a schedule that merely has not run yet.
type Retention struct{ oldest, allowed *prometheus.GaugeVec }

// Retention registers baleia_retention_oldest_partition_start_timestamp_seconds
// and baleia_retention_allowed_age_seconds, both by stream (audit or
// query_history, bounded).
func (r *Registry) Retention() *Retention {
	m := &Retention{
		oldest: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: Namespace, Name: "retention_oldest_partition_start_timestamp_seconds",
			Help: "Unix time at which the last day of the oldest partition of a stream still in the database starts.",
		}, []string{"stream"}),
		allowed: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: Namespace, Name: "retention_allowed_age_seconds",
			Help: "How old the oldest partition may get before retention is behind: retention, grace, the cadence and one day.",
		}, []string{"stream"}),
	}
	r.reg.MustRegister(m.oldest, m.allowed)
	return m
}

// Observe records the start of a stream's oldest partition and how old it may
// get. It is a timestamp, not an age, so the age keeps growing between passes
// and an alert on it does not depend on the schedule having run.
func (m *Retention) Observe(stream string, oldest time.Time, allowed time.Duration) {
	if m == nil {
		return
	}
	m.oldest.WithLabelValues(stream).Set(float64(oldest.Unix()))
	m.allowed.WithLabelValues(stream).Set(allowed.Seconds())
}

// Metadata records the metadata sync (#17). No metric carries a catalog
// label: the allow-list forbids concrete names.
type Metadata struct{ duration *prometheus.HistogramVec }

// Metadata registers baleia_metadata_sync_duration_seconds{outcome}.
func (r *Registry) Metadata() *Metadata {
	m := &Metadata{duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: Namespace, Name: "metadata_sync_duration_seconds", Help: "Duration of one catalog metadata pass by outcome.",
		Buckets: []float64{0.5, 1, 5, 15, 60, 300, 900, 3600},
	}, []string{"outcome"})}
	r.reg.MustRegister(m.duration)
	return m
}

// Synced records one catalog pass.
func (m *Metadata) Synced(d time.Duration, err error) {
	if m == nil {
		return
	}
	outcome := OutcomeSuccess
	if err != nil {
		outcome = OutcomeError
	}
	m.duration.WithLabelValues(outcome).Observe(d.Seconds())
}

// WatchMetadataStaleness exports baleia_metadata_staleness_seconds_max: the
// seconds since the stalest enabled catalog last finished a metadata pass,
// read from stalest at each scrape.
func (r *Registry) WatchMetadataStaleness(logger *slog.Logger, stalest func(ctx context.Context) (float64, error)) {
	r.reg.MustRegister(&stalenessCollector{logger: cmp.Or(logger, slog.New(slog.DiscardHandler)), max: stalest})
}

var metadataStaleness = prometheus.NewDesc(Namespace+"_metadata_staleness_seconds_max", "Seconds since the stalest enabled catalog last finished a metadata pass.", nil, nil)

type stalenessCollector struct {
	logger *slog.Logger
	max    func(ctx context.Context) (float64, error)
}

func (c *stalenessCollector) Describe(ch chan<- *prometheus.Desc) { ch <- metadataStaleness }

func (c *stalenessCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	v, err := c.max(ctx)
	if err != nil {
		c.logger.WarnContext(ctx, "metadata_staleness_seconds_max", "err", err)
		return
	}
	ch <- prometheus.MustNewConstMetric(metadataStaleness, prometheus.GaugeValue, v)
}

// Audit counts audit events that could not be written (#45): the trail is
// best-effort, so gaps must be visible.
type Audit struct{ failures prometheus.Counter }

// Audit registers baleia_audit_write_failures_total.
func (r *Registry) Audit() *Audit {
	a := &Audit{failures: prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: Namespace, Name: "audit_write_failures_total", Help: "Audit events that could not be written.",
	})}
	r.reg.MustRegister(a.failures)
	return a
}

// WriteFailed counts one lost audit event.
func (a *Audit) WriteFailed() {
	if a == nil {
		return
	}
	a.failures.Inc()
}

// AuditExport observes the audit export to OpenSearch (#50).
type AuditExport struct {
	events *prometheus.CounterVec
	lag    prometheus.Gauge
}

// AuditExport registers baleia_audit_export_events_total{outcome} and
// baleia_audit_export_lag_seconds.
func (r *Registry) AuditExport() *AuditExport {
	a := &AuditExport{
		events: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Name: "audit_export_events_total", Help: "Audit events exported, per outcome.",
		}, []string{"outcome"}),
		lag: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: Namespace, Name: "audit_export_lag_seconds", Help: "Age of the newest audit event not yet exported.",
		}),
	}
	r.reg.MustRegister(a.events, a.lag)
	return a
}

// Observe counts one export batch's outcome.
func (a *AuditExport) Observe(outcome string, n int) {
	a.events.WithLabelValues(outcome).Add(float64(n))
}

// SetLag records the current export lag in seconds.
func (a *AuditExport) SetLag(seconds float64) { a.lag.Set(seconds) }

// Directory observes user lifecycle and directory reconciliation (#257).
type Directory struct {
	runs      *prometheus.CounterVec
	suspended *prometheus.CounterVec
}

// Directory registers baleia_directory_reconcile_runs_total{outcome} and
// baleia_users_suspended_total{reason}; both labels are bounded.
func (r *Registry) Directory() *Directory {
	d := &Directory{
		runs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Name: "directory_reconcile_runs_total", Help: "Directory reconciliation passes by outcome.",
		}, []string{"outcome"}),
		suspended: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Name: "users_suspended_total", Help: "Users suspended by reason.",
		}, []string{"reason"}),
	}
	r.reg.MustRegister(d.runs, d.suspended)
	return d
}

// Run records one reconciliation outcome: success, error or aborted_safety.
func (d *Directory) Run(outcome string) {
	if d == nil {
		return
	}
	d.runs.WithLabelValues(outcome).Inc()
}

// Suspended records one suspension: admin, policy or directory.
func (d *Directory) Suspended(reason string) {
	if d == nil {
		return
	}
	if reason == "" {
		reason = "unknown"
	}
	d.suspended.WithLabelValues(reason).Inc()
}
