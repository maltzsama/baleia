package store_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
	"gorm.io/gorm"
)

// oldConnectionTypes declares the connection type check without sqe, cut down
// to the types this test stores.
type oldConnectionTypes struct {
	ID model.UUID `gorm:"column:id;primaryKey;check:catalog_connections_type_check,type IN ('postgresql', 'trino')"`
}

func (oldConnectionTypes) TableName() string { return "catalog_connections" }

// TestSQEConnectionTypeUpgrade takes the connection type check back to a shape
// without sqe (#1428), runs the pending migration, and checks that sqe is then
// accepted and that a stored connection survives. The second run starts from a
// check that already has sqe. It runs on every engine the test database can be.
func TestSQEConnectionTypeUpgrade(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	const check = "catalog_connections_type_check"
	if err := db.Migrator().DropConstraint(&model.CatalogConnection{}, check); err != nil {
		t.Fatalf("drop the check: %v", err)
	}
	if err := db.Migrator().CreateConstraint(&oldConnectionTypes{}, check); err != nil {
		t.Fatalf("create the old check: %v", err)
	}

	now := time.Now().UTC()
	insert := func(n int, kind string) error {
		return db.Create(&model.CatalogConnection{
			ID: model.UUID(fixtureUUID(n)), Name: model.Text(kind + "-fixture"), Type: kind,
			URL: "http://fixture", Config: model.JSON(`{}`), CreatedAt: now, UpdatedAt: now,
		}).Error
	}
	if err := insert(1, "postgresql"); err != nil {
		t.Fatalf("a postgresql connection before the migration: %v", err)
	}
	err := insert(2, "sqe")
	if err == nil || !errors.Is(err, gorm.ErrCheckConstraintViolated) && !strings.Contains(err.Error(), check) {
		t.Fatalf("an sqe connection before the migration: %v, want a check violation", err)
	}

	reg, err := store.AllMigrations()
	if err != nil {
		t.Fatal(err)
	}
	runner := store.NewRunner(db, reg, slog.New(slog.DiscardHandler))
	for run := 1; run <= 2; run++ {
		if err := db.Delete(&store.SchemaMigration{Version: 34}).Error; err != nil {
			t.Fatalf("run %d: forget migration 34: %v", run, err)
		}
		applied, err := runner.Up(ctx)
		if err != nil || len(applied) != 1 || applied[0].Version != 34 {
			t.Fatalf("run %d: Up = %+v, %v; want migration 34", run, applied, err)
		}
	}

	if err := insert(2, "sqe"); err != nil {
		t.Errorf("an sqe connection after the migration: %v", err)
	}
	var kept model.CatalogConnection
	if err := db.First(&kept, "id = ?", fixtureUUID(1)).Error; err != nil || kept.Type != "postgresql" {
		t.Errorf("the postgresql connection did not survive: %q, %v", kept.Type, err)
	}
}
