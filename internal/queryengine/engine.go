package queryengine

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/dialect"
)

// Class says whether an engine hosts catalogs from other connections
// (federated: Trino, later Doris/StarRocks) or runs SQL on its own data
// (direct: PostgreSQL, MySQL, …).
type Class string

const (
	ClassFederated Class = "federated"
	ClassDirect    Class = "direct"
)

// Identity says on whose behalf a session runs. It never contains secrets.
type Identity struct {
	UserID  string // Baleia user id ("u_<uuid>" for Trino impersonation, #92)
	AgentID string // set for agent principals (#59)
	// Principal is the Baleia user's id (a UUID) whose identity-provider
	// token the session carries to catalog managers set to per-user identity
	// (#648); "" for work without a user.
	Principal string
}

// SessionSpec is everything an engine needs to open a session.
type SessionSpec struct {
	Catalog  string   // binding.engine_catalog_name ("" = engine default)
	Schema   []string // namespace parts; the dialect renders them (#14)
	Identity Identity
	// ReadOnly comes from Target.ReadOnly (#13) or agent policy (#59). On an
	// engine that cannot enforce it, OpenSession fails with
	// read_only_unsupported unless the connection asserts read-only
	// credentials (docs/adr/0011).
	ReadOnly bool
	Timeout  time.Duration // per statement; 0 = engine default
	Tags     Tags
	// CatalogToken is the bearer token catalog managers set to per-user
	// identity receive (#648). The Manager fills it when the session opens,
	// from CatalogCredentials; it is never serialized. An engine of
	// IdentityPerUser gets the principal's own token only (ADR 0032).
	CatalogToken string `json:"-"`
	// CatalogTokenSource renews CatalogToken before each statement, so a long
	// script keeps a token its catalog accepts; nil keeps CatalogToken. Set by
	// the Manager, never serialized.
	CatalogTokenSource func(context.Context) (string, error) `json:"-"`
	// AllowedCatalogs is the workspace catalog scope this session may reach,
	// fixed at open. A user-identity spec must carry either it or
	// AllowedCatalogsSource (OpenSession fails with catalog_scope_missing
	// otherwise). Never serialized.
	//
	// A federated engine (Trino) enforces it via the guard (baleia.catalogs).
	// A direct engine (PostgreSQL, MySQL, SQL Server, …) connects to one
	// database and has no cross-catalog reach, so the scope is carried but
	// meaningless there: the connection's credentials are the boundary
	// (DESIGN-catalog-scope.md §6), and a direct-engine connection must be
	// restricted to its single database.
	AllowedCatalogs []string `json:"-"`
	// AllowedCatalogsSource renews AllowedCatalogs before each statement, so a
	// revocation stops the next statement instead of the next run; nil keeps
	// AllowedCatalogs. Set by execscope, never serialized.
	AllowedCatalogsSource func(context.Context) ([]string, error) `json:"-"`
}

// CatalogCredentials supplies a session's CatalogToken (#648): the
// principal's identity-provider token, or the token of the per-user
// connection behind the session's catalog when the principal has none.
type CatalogCredentials interface {
	CatalogToken(ctx context.Context, engineID string, spec SessionSpec) (string, error)
	// UserToken is the principal's own identity-provider token, or an *Error
	// that says why an engine reached per user does not accept one (ADR 0032).
	// It never falls back to a connection's account.
	UserToken(ctx context.Context, spec SessionSpec) (string, error)
}

// IdentityPerUser is the identity mode of an engine that every user reaches
// with their own token (ADR 0032).
const IdentityPerUser = "per_user"

// TrinoProxy is implemented by the Trino engine for the BI gateway (ADR 0017):
// the coordinator URL and the HTTP client authenticated as Baleia's admin
// login (dialer, CA and password). The gateway adds the request's identity,
// catalog scope and read-only credentials itself. The managed wrapper exposes
// the method for every kind, returning empty for non-Trino engines, so the
// gateway checks the engine kind before using the proxy.
type TrinoProxy interface {
	ProxyClient() (url string, client *http.Client)
}

// Tags correlate a session with Baleia; each engine maps them to its own
// mechanism (Trino client tags, PostgreSQL application_name, …).
type Tags struct {
	ExecutionID string
	RequestID   string
	Source      string        // "editor" | "explorer" | "sync" | "agent" | …
	Class       WorkloadClass // "" = unknown; engines that support it map it to their own mechanism
}

// QueryHandle identifies a running statement well enough to cancel it from
// another process. It is serializable and never contains credentials.
type QueryHandle struct {
	EngineID string            `json:"engine_id"`
	QueryID  string            `json:"query_id"`
	Extra    map[string]string `json:"extra,omitempty"` // e.g. {"backend_pid":"1234"}
}

// RecordSink receives the results of one statement. Every statement produces
// at least one result set: Begin once per result set (also with zero rows, and
// with an empty schema for statements that return no columns), Write for each
// batch (the sink must Release it), End to close the result set. A statement
// with several result sets repeats Begin/Write/End in order.
type RecordSink interface {
	Begin(schema *arrow.Schema) error
	Write(rec arrow.RecordBatch) error
	End(stats Stats) error
}

// Stats closes one result set.
type Stats struct {
	RowCount    int64
	UpdateCount *int64 // rows affected by DML, when the engine reports it
	ElapsedMs   int64
}

// Callbacks report on a running statement.
type Callbacks struct {
	// OnStart is called as soon as the handle is known, so it can be
	// persisted for cross-process cancel (#84).
	OnStart func(h QueryHandle)
	// OnProgress reports progress; callers use it for heartbeats.
	OnProgress func(p Progress)
}

// Progress of a running statement.
type Progress struct {
	State     string
	Rows      int64
	Bytes     int64
	ElapsedMs int64
}

// Engine is the only way the backend runs SQL. Binding catalogs, cluster
// monitoring and table maintenance are engine-specific extensions, never part
// of this interface.
type Engine interface {
	ID() string
	Kind() string
	Class() Class
	Capabilities() Capabilities
	Dialect() Dialect
	// OpenSession reserves what the engine needs to keep state across
	// statements: a dedicated connection, or client-side state.
	OpenSession(ctx context.Context, spec SessionSpec) (Session, error)
	// Cancel cancels a running statement by handle, possibly from another
	// process. A statement that is no longer running is not an error.
	Cancel(ctx context.Context, h QueryHandle) error
	Ping(ctx context.Context) error
	// Introspector returns nil when the engine cannot list its own metadata.
	Introspector() Introspector
	Close() error
}

// Session runs statements one at a time. USE/SET/transaction state persists
// across Execute calls on the same session.
type Session interface {
	// Execute runs ONE statement and streams its results into sink.
	Execute(ctx context.Context, sql string, cb Callbacks, sink RecordSink) error
	// Close releases the session; it rolls back an open transaction.
	Close() error
}

// SessionLocator is implemented by a session that knows its current catalog
// and schema, which USE changes. The catalog is the engine's name for it. ok is
// false when the session does not know.
type SessionLocator interface {
	Location() (catalog, schema string, ok bool)
}

// Introspector lists metadata as the engine sees it. The queries belong to
// the dialect (#14).
type Introspector interface {
	ListCatalogs(ctx context.Context) ([]string, error)
	ListSchemas(ctx context.Context, catalog string) ([][]string, error)
	ListTables(ctx context.Context, catalog string, schema []string) ([]connections.TableRef, error)
	DescribeTable(ctx context.Context, t connections.TableRef) (*connections.TableMeta, error)
}

// ReadOnlySupport says whether an engine can enforce a read-only session.
type ReadOnlySupport string

const (
	ReadOnlyEnforced ReadOnlySupport = "enforced"
	ReadOnlyNone     ReadOnlySupport = "none"
)

// CancelScope says where a statement can be cancelled from.
type CancelScope string

const (
	// CancelAnyProcess: Cancel works with a persisted handle from any process.
	CancelAnyProcess CancelScope = "any_process"
	// CancelInProcess: only cancelling the Execute context works; Cancel
	// returns ErrCancelUnsupported.
	CancelInProcess CancelScope = "in_process"
)

// Capabilities declare what an engine can do; generic code never assumes any
// of them. They never authorize anything: what a user may do is
// internal/policy (TestGateNotCapabilityDriven).
type Capabilities struct {
	Dialect            string   // internal/dialect registry key
	IdentityModes      []string // "impersonation", "connection", "per_user"
	ReadOnly           ReadOnlySupport
	CancelScope        CancelScope
	SupportsCancel     bool
	Transactions       bool // BEGIN/COMMIT/ROLLBACK within a session
	MultipleResultSets bool
	MultipleCatalogs   bool // three-part names across catalogs in one statement
	// NamespaceDepth is the schema depth in SQL: 1 for most engines, 0 when
	// there are no schemas (SQLite).
	NamespaceDepth      int
	SessionSchema       bool // a default schema can be set per session
	SupportsExplain     bool
	SupportsTimeTravel  bool   // FOR VERSION/TIMESTAMP AS OF
	SupportsCatalogDDL  bool   // informational; never used by policy
	Monitoring          bool   // a cluster monitor extension exists (Trino)
	IcebergMaintenance  bool   // ALTER TABLE … EXECUTE optimize/expire_snapshots
	ArrowNative         bool   // results arrive as Arrow (Flight SQL)
	MaxIdentifierLength int    // 0 = unknown
	IdentifierCase      string // unquoted identifiers: "preserve", "lower" or "upper"
}

// Versioner is implemented by engines that report their server version.
type Versioner interface {
	Version(ctx context.Context) (string, error)
}

// ReadinessChecker is implemented by engines that serve nobody until their
// server passes a check.
type ReadinessChecker interface {
	// CheckReadiness asks with a user's token and the catalogs the user
	// reaches. A nil error means ready; blocked says the server failed the
	// check, and any other error that the answer is not known.
	CheckReadiness(ctx context.Context, token string, catalogs []string) (blocked bool, err error)
}

// ErrNothingToCheck: a readiness check had no catalog to check with.
var ErrNothingToCheck = errors.New("no catalog to check it with")

// Dialect is how an engine spells SQL (internal/dialect).
type Dialect = dialect.Dialect

// IcebergMaintainer is implemented by engines with
// Capabilities.IcebergMaintenance. It renders the statements of one
// maintenance run (optimize only for an empty retention); invalid input is
// an error before anything runs.
type IcebergMaintainer interface {
	MaintenanceStatements(table []string, retention string) ([]string, error)
	// IcebergStatement renders one operation with its parameters (#500).
	IcebergStatement(table []string, op IcebergOperation) (string, error)
	// IcebergMetricsStatements render the counts of the table's data files
	// smaller than targetFileSize and of its manifests.
	IcebergMetricsStatements(table []string, targetFileSize int64) (smallFiles, manifests string, err error)
	// IcebergHealthStatements render the reads of the table's health from
	// its metadata tables, for catalogs Baleia cannot read itself (#997).
	IcebergHealthStatements(table []string, now time.Time) (IcebergHealthSQL, error)
}

// IcebergSnapshotReader is implemented by engines with
// Capabilities.SupportsTimeTravel that serve an Iceberg table's snapshot log
// as a metadata table. It renders the reads and the earlier-version query;
// the caller runs them as the user, so the engine's own access control
// decides what the user may see (#1215).
type IcebergSnapshotReader interface {
	// IcebergSnapshotStatements render the reads of one page of the table's
	// snapshots, newest first, and of its branches and tags. Every value is
	// cast to varchar: the caller reads each column as a string, and a
	// 64-bit snapshot id never goes through a float.
	IcebergSnapshotStatements(table []string, page IcebergSnapshotPage) (IcebergSnapshotSQL, error)
	// TimeTravelSQL renders a read of the table, named as in
	// IcebergSnapshotStatements, as it was at the snapshot. It fails for a name
	// the engine cannot take there.
	TimeTravelSQL(table []string, snapshotID int64) (string, error)
}

// IcebergSnapshotPage selects the snapshots to read. After is the last one of
// the previous page (a keyset, so a commit made meanwhile moves nothing); ID
// reads that one snapshot only, to tell whether it still exists.
type IcebergSnapshotPage struct {
	Limit int
	After *IcebergSnapshotKey
	ID    *int64
	// MaxRefs bounds the branches and tags read: the cut keeps main first,
	// then the others by name. Zero reads none.
	MaxRefs int
}

// IcebergSnapshotKey places a snapshot in the newest-first order.
type IcebergSnapshotKey struct {
	// CommittedMs is the commit time in epoch milliseconds.
	CommittedMs int64
	SnapshotID  int64
}

// IcebergSnapshotSQL reads a table's snapshot log through the engine.
type IcebergSnapshotSQL struct {
	// Snapshots returns, per snapshot: id, commit time in epoch
	// milliseconds, operation, parent id ("" for the first one) and the
	// summary as a JSON object.
	Snapshots string
	// Refs returns, per branch or tag: name, type (BRANCH or TAG) and the
	// snapshot id it points at.
	Refs string
}

// IcebergHealthSQL reads one Iceberg table's health through the engine.
// Every statement reads the table's metadata only, never its manifests.
type IcebergHealthSQL struct {
	// Snapshots returns one row: the number of snapshots, the oldest commit
	// in epoch milliseconds ("" when there is none), and the commits in the
	// hour and in the day up to now.
	Snapshots string
	// Current returns the main branch's snapshot id and its summary as a
	// JSON object; no row for a table without snapshots.
	Current string
	// Properties returns the table's properties as key and value rows.
	Properties string
}

// IcebergOperation is one Iceberg maintenance procedure and its arguments.
// Zero fields are left to the engine's defaults.
type IcebergOperation struct {
	// Name is optimize, optimize_manifests, expire_snapshots or
	// remove_orphan_files.
	Name string
	// optimize
	FileSizeThreshold  int64
	PartitionFilter    string
	SkipFilesNewerThan time.Duration
	SortedBy           []string
	// expire_snapshots and remove_orphan_files
	Retention time.Duration
	// expire_snapshots
	RetainLast           int64
	CleanExpiredMetadata *bool
}

// ExpressionTyper is an adapter that returns the type of each expression over
// table (catalog, schema and table) for the data policy type check (ADR 0028).
// It reads no rows. catalogToken is the bearer token the table's catalog
// manager receives, "" for none. Callers use the ExpressionTypes of the
// Manager's engine, which supplies the token.
type ExpressionTyper interface {
	ExpressionTypes(ctx context.Context, catalogToken string, table, exprs []string) ([]string, error)
}

// QueryResourcesReader reads what one query used, by its engine-side id
// (#407). Engines with monitoring implement it; an id the engine no longer
// knows is ErrQueryUnknown.
type QueryResourcesReader interface {
	QueryResources(ctx context.Context, queryID string) (QueryResources, error)
}

// QueryResources is a query's resource usage; a nil field is unknown.
type QueryResources struct {
	PeakMemoryBytes *int64
	ProcessedRows   *int64
	ProcessedBytes  *int64
	OutputRows      *int64
	OutputBytes     *int64
	QueuedMs        *int64
	PlanningMs      *int64
}

// QueryPlanReader reads the stages an engine measured for one executed query,
// by its engine-side id (#1212). It reads statistics only: it never runs the
// statement, and it never returns a plan, a predicate or a literal. An id the
// engine no longer knows is ErrQueryUnknown.
type QueryPlanReader interface {
	QueryStages(ctx context.Context, queryID string) (QueryStages, error)
}

// QueryStages is the stage tree of one executed query, the output stage first.
// Every number is a measurement of that run; a nil one is unknown.
type QueryStages struct {
	Stages []QueryStage
	// Truncated: the query has more stages than were read.
	Truncated bool
}

// QueryStage is one stage and the stage it feeds (empty for the output stage).
type QueryStage struct {
	ID       string
	ParentID string
	State    string
	Tasks    int

	CPUMs, ScheduledMs, BlockedMs *int64
	InputRows, InputBytes         *int64
	OutputRows, OutputBytes       *int64
	PeakMemoryBytes, SpilledBytes *int64
	TaskCPUMsMin, TaskCPUMsMax    *int64
	Operators                     []QueryOperator
	// OperatorsTruncated: the stage has more operators than were kept; the most
	// expensive ones are.
	OperatorsTruncated bool
}

// QueryOperator is one operator of a stage.
type QueryOperator struct {
	Type       string
	PlanNodeID string

	CPUMs, WallMs, BlockedMs      *int64
	InputRows, InputBytes         *int64
	OutputRows, OutputBytes       *int64
	PeakMemoryBytes, SpilledBytes *int64
}

// ErrQueryUnknown: the engine does not know the query (any more).
var ErrQueryUnknown = errors.New("queryengine: query not known to the engine")

// As finds an extension or concrete type behind the Manager's wrappers.
func As[T any](e Engine) (T, bool) {
	for e != nil {
		if v, ok := e.(T); ok {
			return v, true
		}
		u, ok := e.(interface{ Unwrap() Engine })
		if !ok {
			break
		}
		e = u.Unwrap()
	}
	var zero T
	return zero, false
}
