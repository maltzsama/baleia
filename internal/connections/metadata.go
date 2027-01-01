package connections

import "context"

// CatalogRef is a top-level container: an Iceberg warehouse or a database.
type CatalogRef struct {
	Name string
	Kind string
}

// Namespace is multi-level for Iceberg and [schema] for databases.
type Namespace []string

// TableRef addresses one table or view.
type TableRef struct {
	Catalog   string
	Namespace Namespace
	Name      string
	Type      string // TABLE | VIEW | MATERIALIZED_VIEW
	// Unsupported is set when the provider lists the table but cannot read it.
	Unsupported Unsupported
}

// Why a listed table cannot be read. The codes are stable: they are stored with
// the table and become the keys of the message the UI shows.
const (
	// UnsupportedKind: the provider reports a kind of table its protocol cannot
	// serve; Detail is that kind (Unity: TABLE_DB_STORAGE).
	UnsupportedKind = "table_kind"
	// UnsupportedRefused: the provider's protocol refused the table when it was
	// loaded, without saying why.
	UnsupportedRefused = "refused"
	// UnsupportedRegistration: the table is registered in a way the engine's
	// connector does not recognize; Detail is the registration found (Glue: a
	// Delta table marked only with table_type=DELTA, which Trino's Delta
	// connector does not read).
	UnsupportedRegistration = "registration"
)

// Unsupported says why a table that a provider lists cannot be read. The zero
// value means the table is readable.
type Unsupported struct {
	Code   string
	Detail string
}

// Is reports whether the table is unsupported.
func (u Unsupported) Is() bool { return u.Code != "" }

// Column is one column of a table, in the source's native type system.
type Column struct {
	Name       string
	NativeType string
	Nullable   bool
	Comment    string
	Position   int
	// ID is the column's id in a table format that keys columns by id, so a
	// rename keeps them; 0 when the source has none (Iceberg assigns it).
	ID int64
}

// Snapshot is one Iceberg snapshot. Other formats have none.
type Snapshot struct {
	ID          int64
	ParentID    *int64
	TimestampMs int64
	Operation   string
	Summary     map[string]string
}

// ForeignKey is one column of a table referencing one column of another.
// Names are as the source reports them; the referenced table may live in
// another namespace.
type ForeignKey struct {
	Column       string
	RefNamespace Namespace
	RefTable     string
	RefColumn    string
}

// TableMeta is a table's metadata.
type TableMeta struct {
	Ref         TableRef
	Columns     []Column
	ForeignKeys []ForeignKey
	Comment     string
	// Format is informational: "iceberg", "heap", "innodb", …
	Format string
	// Properties carries format-specific details (location, table engine, …).
	Properties map[string]string
	// TableProperties are the table's own properties as its catalog stores
	// them (Iceberg's history.expire.*, write.*, …); nil when not read.
	TableProperties map[string]string
	// FormatVersion is the Iceberg format version; 0 when unknown.
	FormatVersion int
	// CurrentSchemaID and CurrentSnapshotID are the Iceberg table's current
	// schema and snapshot ids, used as the optimistic-concurrency requirements
	// of a write (ADR 0033); 0/nil when unknown or not Iceberg.
	CurrentSchemaID   int
	CurrentSnapshotID *int64
	// Snapshots are oldest first; empty for non-Iceberg tables.
	Snapshots []Snapshot
}

// MetadataReader reads metadata directly from a source. Readers run read-only
// statements with a timeout and must be closed.
type MetadataReader interface {
	ListCatalogs(ctx context.Context) ([]CatalogRef, error)
	ListNamespaces(ctx context.Context, catalog string, parent Namespace) ([]Namespace, error)
	// ListTables returns one page and the token of the next one ("" when done).
	ListTables(ctx context.Context, catalog string, ns Namespace, pageToken string) ([]TableRef, string, error)
	LoadTable(ctx context.Context, t TableRef) (*TableMeta, error)
	Close() error
}

// View is a Trino view stored by a catalog manager: its SQL, the catalog and
// schema unqualified names in it resolve against, and the owner it runs as.
// Owner is empty for a SECURITY INVOKER view, which runs as its caller.
type View struct {
	Namespace      Namespace
	Name           string
	SQL            string
	DefaultCatalog string
	DefaultSchema  Namespace
	Owner          string
}

// ViewReader is implemented by metadata readers that can list and load the
// views stored in the catalog manager. Data policies need Trino's, with their
// owner, to find SECURITY DEFINER views over a policied table (ADR 0028).
type ViewReader interface {
	// ListViews returns the names of a namespace's views. An error that wraps
	// ErrViewsUnlisted says this principal or server cannot list them.
	ListViews(ctx context.Context, catalog string, ns Namespace) ([]string, error)
	// LoadView fails for a view without Trino SQL, with ErrViewOtherDialect when
	// it has SQL for other engines.
	LoadView(ctx context.Context, catalog string, ns Namespace, name string) (View, error)
	// LoadViewMeta returns the columns and comment of a view of any SQL
	// dialect; its metadata_location property changes with the view. A view
	// the server cannot serve wraps ErrTableUnsupported, or ErrViewFailed when
	// it may be able to later.
	LoadViewMeta(ctx context.Context, view TableRef) (*TableMeta, error)
}
