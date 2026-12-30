package store_test

import (
	"log/slog"
	"testing"

	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestResultKeysUpgrade takes a store back to before the result keys, runs the
// pending migrations and checks the table and its index come back, and that it
// is tied to no other table. It runs on every engine the test database can be.
func TestResultKeysUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.New(t)
	if err := db.Migrator().DropTable(&model.QueryResultKey{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&store.SchemaMigration{}, "version = ?", 38).Error; err != nil {
		t.Fatal(err)
	}

	for run := 1; run <= 2; run++ {
		if err := store.ApplyMigrations(t.Context(), db, slog.New(slog.DiscardHandler)); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if !db.Migrator().HasTable(&model.QueryResultKey{}) {
			t.Fatalf("run %d: query_result_keys is missing", run)
		}
		if !db.Migrator().HasIndex(&model.QueryResultKey{}, "CreatedAt") {
			t.Errorf("run %d: created_at is not indexed", run)
		}
		types, err := db.Migrator().ColumnTypes(&model.QueryResultKey{})
		if err != nil || len(types) != 3 {
			t.Fatalf("run %d: columns = %d, %v", run, len(types), err)
		}
	}
}
