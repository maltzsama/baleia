package store_test

import (
	"testing"

	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestGlossaryUpdatedAtUpgrade takes search_synonyms back to its shape before
// entries could be edited (#1276), applies the migration and checks the column
// comes back and that a rerun changes nothing.
func TestGlossaryUpdatedAtUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.New(t)
	if err := db.Migrator().DropColumn(&model.SearchSynonym{}, "UpdatedAt"); err != nil {
		t.Fatalf("drop updated_at: %v", err)
	}

	for run := 1; run <= 2; run++ {
		if err := store.AddGlossaryUpdatedAt(db); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if !db.Migrator().HasColumn(&model.SearchSynonym{}, "UpdatedAt") {
			t.Errorf("run %d: search_synonyms.updated_at is missing", run)
		}
	}
}
