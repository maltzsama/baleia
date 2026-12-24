package store_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestEngineCatalogConnectionUpgrade takes the engines table back to a shape
// without catalog_connection_id (#1429) and runs the pending migration. A
// stored engine survives with NULL, and the new column has a foreign key that
// keeps its connection from being deleted. It runs on every engine the test
// database can be.
func TestEngineCatalogConnectionUpgrade(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gdb := testdb.New(t)
	const fk, column = "fk_engines_catalog_connection", "catalog_connection_id"
	if err := gdb.Migrator().DropConstraint(&model.Engine{}, fk); err != nil {
		t.Fatalf("drop the foreign key: %v", err)
	}
	if err := gdb.Migrator().DropColumn(&model.Engine{}, column); err != nil {
		t.Fatalf("drop the column: %v", err)
	}
	now := time.Now().UTC()
	connection := func(n int, kind string) {
		t.Helper()
		if err := gdb.Create(&model.CatalogConnection{
			ID: model.UUID(fixtureUUID(n)), Name: model.Text(kind + "-fixture"), Type: kind,
			URL: "http://fixture", Config: model.JSON(`{}`), CreatedAt: now, UpdatedAt: now,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	connection(1, "sqe")
	connection(2, "polaris")
	if err := gdb.Omit("CatalogConnectionID").Create(&model.Engine{
		ID: model.UUID(fixtureUUID(3)), Name: "old-engine", Kind: "sqe", Class: "federated",
		ConnectionID: model.UUID(fixtureUUID(1)), CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("an engine before the migration: %v", err)
	}

	reg, err := store.AllMigrations()
	if err != nil {
		t.Fatal(err)
	}
	runner := store.NewRunner(gdb, reg, slog.New(slog.DiscardHandler))
	for run := 1; run <= 2; run++ {
		if err := gdb.Delete(&store.SchemaMigration{Version: 35}).Error; err != nil {
			t.Fatalf("run %d: forget migration 35: %v", run, err)
		}
		applied, err := runner.Up(ctx)
		if err != nil || len(applied) != 1 || applied[0].Version != 35 {
			t.Fatalf("run %d: Up = %+v, %v; want migration 35", run, applied, err)
		}
	}

	var kept model.Engine
	if err := gdb.First(&kept, "id = ?", fixtureUUID(3)).Error; err != nil || kept.CatalogConnectionID != nil {
		t.Fatalf("the stored engine = %v, %v; want it with NULL", kept.CatalogConnectionID, err)
	}
	use := func(n int) error {
		return gdb.Model(&kept).Update(column, fixtureUUID(n)).Error
	}
	if e, ok := db.AsPGError(use(9)); !ok || e.Code != "23503" && e.Code != "23001" {
		t.Errorf("an unknown catalog connection: %v, want a foreign key violation", e)
	}
	if err := use(2); err != nil {
		t.Fatalf("use the catalog connection: %v", err)
	}
	err = gdb.Delete(&model.CatalogConnection{}, "id = ?", fixtureUUID(2)).Error
	if e, ok := db.AsPGError(err); !ok || e.Code != "23503" && e.Code != "23001" {
		t.Errorf("delete the used catalog connection: %v, want a foreign key violation", err)
	}
}
