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

// oldCatalogSources declares the catalogs check as it was before #1438.
type oldCatalogSources struct {
	ID model.UUID `gorm:"column:id;primaryKey;check:catalogs_source_has_trino_columns,origin = 'native' OR (trino_catalog_name IS NOT NULL AND cluster_id IS NOT NULL AND warehouse IS NOT NULL AND connector IS NOT NULL)"`
}

func (oldCatalogSources) TableName() string { return "catalogs" }

// TestCatalogWithoutTrinoUpgrade takes the catalogs check back to the shape that
// required Trino's columns, runs the pending migration twice, and checks which
// catalogs are accepted afterwards. It runs on every engine the test database
// can be.
func TestCatalogWithoutTrinoUpgrade(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	const check = "catalogs_source_has_trino_columns"
	if err := db.Migrator().DropConstraint(&model.Catalog{}, check); err != nil {
		t.Fatalf("drop the check: %v", err)
	}
	if err := db.Migrator().CreateConstraint(&oldCatalogSources{}, check); err != nil {
		t.Fatalf("create the old check: %v", err)
	}

	now := time.Now().UTC()
	connID := model.UUID(fixtureUUID(1))
	if err := db.Create(&model.CatalogConnection{
		ID: connID, Name: "lake", Type: "polaris", URL: "http://fixture", Config: model.JSON(`{}`), CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	var cluster model.TrinoCluster
	if err := db.First(&cluster).Error; err != nil {
		t.Fatal(err)
	}
	insert := func(n int, origin string, trinoName *model.Text, clusterID *model.UUID, warehouse *string) error {
		connector := model.Text("iceberg")
		return db.Create(&model.Catalog{
			ID: model.UUID(fixtureUUID(n)), ConnectionID: connID, Name: model.Text(fixtureUUID(n)), Origin: model.Text(origin),
			TrinoCatalogName: trinoName, ClusterID: clusterID, Warehouse: warehouse, Connector: &connector,
			ExtraProps: model.JSON(`{}`), Config: model.JSON(`{}`), CreatedAt: now, UpdatedAt: now,
		}).Error
	}
	refused := func(err error) bool {
		return err != nil && (errors.Is(err, gorm.ErrCheckConstraintViolated) || strings.Contains(err.Error(), check))
	}
	name, warehouse := model.Text("lake"), "wh"
	if err := insert(2, "source", &name, &cluster.ID, &warehouse); err != nil {
		t.Fatalf("a Trino catalog before the migration: %v", err)
	}
	if err := insert(3, "source", nil, nil, &warehouse); !refused(err) {
		t.Fatalf("a catalog without Trino before the migration: %v, want a check violation", err)
	}

	reg, err := store.AllMigrations()
	if err != nil {
		t.Fatal(err)
	}
	runner := store.NewRunner(db, reg, slog.New(slog.DiscardHandler))
	for run := 1; run <= 2; run++ {
		if err := db.Delete(&store.SchemaMigration{Version: 36}).Error; err != nil {
			t.Fatalf("run %d: forget migration 36: %v", run, err)
		}
		applied, err := runner.Up(ctx)
		if err != nil || len(applied) != 1 || applied[0].Version != 36 {
			t.Fatalf("run %d: Up = %+v, %v; want migration 36", run, applied, err)
		}
	}

	var kept model.Catalog
	if err := db.First(&kept, "id = ?", fixtureUUID(2)).Error; err != nil ||
		kept.TrinoCatalogName == nil || *kept.TrinoCatalogName != name || kept.ClusterID == nil || *kept.ClusterID != cluster.ID {
		t.Errorf("the Trino catalog changed: %+v, %v", kept, err)
	}
	if err := insert(3, "source", nil, nil, &warehouse); err != nil {
		t.Errorf("a catalog without Trino: %v", err)
	}
	if err := insert(4, "native", nil, nil, nil); err != nil {
		t.Errorf("a native catalog: %v", err)
	}
	other := model.Text("other")
	for label, err := range map[string]error{
		"a Trino name without a cluster": insert(5, "source", &other, nil, &warehouse),
		"a cluster without a Trino name": insert(6, "source", nil, &cluster.ID, &warehouse),
		"no warehouse":                   insert(7, "source", nil, nil, nil),
	} {
		if !refused(err) {
			t.Errorf("%s: %v, want a check violation", label, err)
		}
	}
}
