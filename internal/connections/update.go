package connections

import "context"

// TableUpdate is one commit of a table's properties through its catalog
// (ADR 0033): the tags a column gains and loses. Requirements are the state the
// caller read, so a concurrent change of the table refuses the commit instead
// of being overwritten.
type TableUpdate struct {
	Ref              TableRef
	SetProperties    map[string]string
	RemoveProperties []string
	// CurrentSchemaID and TableUUID are the table's current schema id and uuid
	// as read; they become the commit's assert requirements. A tag write never
	// changes the schema, so asserting the schema id protects the column ids
	// without conflicting with a concurrent append, and the uuid catches a
	// table dropped and recreated.
	CurrentSchemaID int
	TableUUID       string
}

// TableUpdater commits property updates on a table through its catalog.
type TableUpdater interface {
	UpdateTable(ctx context.Context, update TableUpdate) error
}

// TableUpdaterProvider is implemented by providers whose catalogs Baleia can
// write through (the Iceberg REST catalog managers, ADR 0033). A provider that
// does not implement it cannot change a table's properties.
type TableUpdaterProvider interface {
	OpenTableUpdater(ctx context.Context, cfg Config) (TableUpdater, error)
}
