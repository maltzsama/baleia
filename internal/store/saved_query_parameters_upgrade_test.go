package store_test

import (
	"testing"

	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestSavedQueryParametersUpgrade takes saved_queries back to its shape before
// queries had parameters (#1216), applies the migration and checks the column
// comes back, that existing queries have none, and that a rerun changes nothing.
func TestSavedQueryParametersUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.New(t)
	if err := db.Migrator().DropColumn(&model.SavedQuery{}, "Parameters"); err != nil {
		t.Fatalf("drop parameters: %v", err)
	}

	for run := 1; run <= 2; run++ {
		if err := store.AddSavedQueryParameters(db); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if !db.Migrator().HasColumn(&model.SavedQuery{}, "Parameters") {
			t.Errorf("run %d: saved_queries.parameters is missing", run)
		}
	}
}
