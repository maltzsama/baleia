package sqe

import (
	"errors"
	"fmt"
	"strings"

	"github.com/maltzsama/baleia/internal/queryengine"
)

var _ queryengine.IcebergSnapshotReader = (*Engine)(nil)

// IcebergSnapshotStatements read t$snapshots and t$refs, newest first. The rows
// are numbered and cut by that number, so the order is the statement's own.
//
// Of the refs only main is read: SQE 0.59.1 lists a few well-known names and
// calls each a branch, tags too.
func (e *Engine) IcebergSnapshotStatements(table []string, page queryengine.IcebergSnapshotPage) (queryengine.IcebergSnapshotSQL, error) {
	if page.Limit < 1 || page.MaxRefs < 1 {
		return queryengine.IcebergSnapshotSQL{}, errors.New("invalid snapshot page: the limits must be positive")
	}
	snapshots, err := e.metadataTable(table, "$snapshots")
	if err != nil {
		return queryengine.IcebergSnapshotSQL{}, err
	}
	refs, err := e.metadataTable(table, "$refs")
	if err != nil {
		return queryengine.IcebergSnapshotSQL{}, err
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
	return queryengine.IcebergSnapshotSQL{
		// SQE's summary is the text of a JSON object already.
		Snapshots: fmt.Sprintf("SELECT CAST(snapshot_id AS varchar), CAST(ms AS varchar), operation, CAST(parent_id AS varchar), summary "+
			"FROM (SELECT snapshot_id, %s AS ms, operation, parent_id, summary, "+
			"row_number() OVER (ORDER BY committed_at DESC, snapshot_id DESC) AS rn FROM %s%s) AS page "+
			"WHERE rn <= %d ORDER BY rn", committed, snapshots, where, page.Limit),
		Refs: fmt.Sprintf("SELECT name, type, CAST(snapshot_id AS varchar) FROM %s WHERE name = 'main'", refs),
	}, nil
}

// metadataTable names a metadata table ($snapshots, $refs) of table, which is
// the catalog, the levels of the namespace and the table.
func (e *Engine) metadataTable(table []string, suffix string) (string, error) {
	if len(table) < 3 {
		return "", errors.New("invalid table name: want a catalog, a schema and a table")
	}
	last := len(table) - 1
	name, err := e.dialect.Qualify(table[0], table[1:last], table[last]+suffix)
	if err != nil {
		return "", fmt.Errorf("invalid table name: %w", err)
	}
	return name, nil
}

// TimeTravelSQL writes the name without quotes, which SQE 0.59.1 would take as
// part of it there, and refuses one that needs them.
func (e *Engine) TimeTravelSQL(table []string, snapshotID int64) (string, error) {
	if len(table) != 3 {
		return "", errors.New("invalid table name: want a catalog, a schema of one level and a table")
	}
	for _, part := range table {
		if !unquotable.MatchString(part) {
			return "", fmt.Errorf("invalid table name: SQE reads a past version only of names without quotes, and %q needs them", part)
		}
	}
	return fmt.Sprintf("SELECT *\nFROM %s FOR VERSION AS OF %d", strings.Join(table, "."), snapshotID), nil
}
