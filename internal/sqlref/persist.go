package sqlref

import (
	"cmp"
	"context"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
)

// Store is the persistence of a statement's references, columns and joins;
// *repo.Repo implements it.
type Store interface {
	DeleteStatementReferences(ctx context.Context, statementID db.UUID) error
	DeleteStatementJoins(ctx context.Context, statementID db.UUID) error
	DeleteStatementColumns(ctx context.Context, statementID db.UUID) error
	InsertStatementReference(ctx context.Context, arg db.InsertStatementReferenceParams) error
	InsertStatementJoin(ctx context.Context, arg db.InsertStatementJoinParams) error
	InsertStatementColumn(ctx context.Context, arg db.InsertStatementColumnParams) error
}

// Target is where a statement ran.
type Target struct {
	WorkspaceID db.UUID
	// CatalogID and Schema are those of names that say none.
	CatalogID db.UUID
	Schema    string
	// Catalog, when set, replaces CatalogID with the one of that name in
	// Catalogs: the session moved there.
	Catalog string
	// Catalogs are the known catalogs, by the engine's name for them. A table
	// of any other is not stored. Nil when they are not known: every
	// table is then of CatalogID.
	Catalogs map[string]db.UUID
}

// catalog is that of a table whose name says written; false when it is unknown.
func (t Target) catalog(written string) (db.UUID, bool) {
	name := cmp.Or(written, t.Catalog)
	if name == "" || t.Catalogs == nil {
		return t.CatalogID, true
	}
	id, ok := t.Catalogs[name]
	return id, ok
}

// Persist replaces the stored references, columns and joins of one statement
// with the extractor's result (#538, #625). It is idempotent: the old rows are
// deleted first. The caller owns the transaction.
func Persist(ctx context.Context, q Store, statementID, workspaceID, catalogID db.UUID, namespace, sql string) error {
	target := Target{WorkspaceID: workspaceID, CatalogID: catalogID, Schema: namespace}
	return PersistWithDialect(ctx, q, statementID, target, dialect.NewRegistry().MustGet(dialect.FlightSQL), sql)
}

// PersistWithDialect is Persist with the connection's dialect: table names are
// resolved against the target's catalog and default schema and through CTEs,
// subqueries and derived tables by the fork's qualify pass.
func PersistWithDialect(ctx context.Context, q Store, statementID db.UUID, target Target, d dialect.Dialect, sql string) error {
	ref := ExtractResolved(d, target.Schema, sql)
	if err := q.DeleteStatementReferences(ctx, statementID); err != nil {
		return err
	}
	if err := q.DeleteStatementJoins(ctx, statementID); err != nil {
		return err
	}
	if err := q.DeleteStatementColumns(ctx, statementID); err != nil {
		return err
	}
	for _, table := range ref.Tables {
		if len(table.Path) == 0 {
			continue
		}
		catalogID, known := target.catalog(tableCatalog(table))
		if !known {
			continue
		}
		ns := target.Schema
		if len(table.Path) >= 2 {
			ns = table.Path[len(table.Path)-2]
		}
		if err := q.InsertStatementReference(ctx, db.InsertStatementReferenceParams{
			StatementID: statementID,
			WorkspaceID: target.WorkspaceID,
			CatalogID:   catalogID,
			Namespace:   ns,
			TableName:   table.Path[len(table.Path)-1],
			Alias:       table.Alias,
			Kind:        table.Kind,
		}); err != nil {
			return err
		}
	}
	for _, column := range ref.Columns {
		catalogID, known := target.catalog(column.Catalog)
		if !known || column.Table == "" || column.Name == "" {
			continue
		}
		if err := q.InsertStatementColumn(ctx, db.InsertStatementColumnParams{
			StatementID: statementID,
			WorkspaceID: target.WorkspaceID,
			CatalogID:   catalogID,
			Namespace:   column.Namespace,
			TableName:   column.Table,
			ColumnName:  column.Name,
		}); err != nil {
			return err
		}
	}
	for _, join := range ref.Joins {
		if err := q.InsertStatementJoin(ctx, db.InsertStatementJoinParams{
			StatementID: statementID,
			WorkspaceID: target.WorkspaceID,
			LeftAlias:   join.LeftAlias,
			LeftColumn:  join.LeftColumn,
			RightAlias:  join.RightAlias,
			RightColumn: join.RightColumn,
		}); err != nil {
			return err
		}
	}
	return nil
}
