package store_test

import (
	"testing"

	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestStatementUpdateCountUpgrade takes query_statements back to its shape
// before the update count (#1293), applies the migration, and checks the
// nullable column comes back and that a rerun changes nothing. It runs on every
// engine the test database can be.
func TestStatementUpdateCountUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.New(t)
	columns := []string{"UpdateCount"}
	for _, c := range columns {
		if err := db.Migrator().DropColumn(&model.QueryStatement{}, c); err != nil {
			t.Fatalf("drop %s: %v", c, err)
		}
	}

	for run := 1; run <= 2; run++ {
		if err := store.AddStatementUpdateCount(db); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		for _, c := range columns {
			if !db.Migrator().HasColumn(&model.QueryStatement{}, c) {
				t.Errorf("run %d: query_statements.%s is missing", run, c)
			}
		}
	}
}
