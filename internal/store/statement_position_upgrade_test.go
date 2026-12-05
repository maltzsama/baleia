package store_test

import (
	"testing"

	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestStatementErrorPositionUpgrade takes query_statements back to its shape
// before the error position (#1204), applies the migration, and checks the two
// nullable columns come back and that a rerun changes nothing. It runs on every
// engine the test database can be.
func TestStatementErrorPositionUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.New(t)
	columns := []string{"ErrorLine", "ErrorColumn"}
	for _, c := range columns {
		if err := db.Migrator().DropColumn(&model.QueryStatement{}, c); err != nil {
			t.Fatalf("drop %s: %v", c, err)
		}
	}

	for run := 1; run <= 2; run++ {
		if err := store.AddStatementErrorPosition(db); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		for _, c := range columns {
			if !db.Migrator().HasColumn(&model.QueryStatement{}, c) {
				t.Errorf("run %d: query_statements.%s is missing", run, c)
			}
		}
	}
}
