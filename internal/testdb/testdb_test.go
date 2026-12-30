package testdb

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/maltzsama/baleia/internal/store"
	"gorm.io/gorm"
)

// TestMySQLCloneMatchesTemplate guards the carve-out in ADR 0038: a per-test
// clone must reproduce the migrated template exactly — the same tables,
// columns, indexes, foreign keys, CHECK constraints, partitions and seed rows.
// Drift fails the test.
func TestMySQLCloneMatchesTemplate(t *testing.T) {
	t.Parallel()
	admin := os.Getenv("BALEIA_TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("BALEIA_TEST_DATABASE_URL not set")
	}
	backend, err := store.BackendFromDSN(admin)
	if err != nil {
		t.Fatal(err)
	}
	if backend != store.MySQL {
		t.Skip("the template clone is MySQL/MariaDB only")
	}
	template, err := ensureMySQLTemplate()
	if err != nil {
		t.Fatal(err)
	}
	if template == "" {
		t.Skip("no MySQL template")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, DSN(t), store.MySQL, store.Options{
		MaxOpenConns: 1, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })

	var clone string
	if err := db.WithContext(ctx).Raw("SELECT DATABASE()").Scan(&clone).Error; err != nil {
		t.Fatal(err)
	}
	got, want := schemaFingerprint(t, db, clone), schemaFingerprint(t, db, template)
	if got != want {
		t.Fatalf("clone schema differs from the template:\n clone: %+v\n template: %+v", got, want)
	}
}

// schemaFingerprint counts the schema objects and rows of one database. It
// leaves out the template's readiness marker table, which the clone does not
// copy.
type fingerprint struct {
	tables     int64
	columns    int64
	indexes    int64
	foreignKey int64
	checks     int64
	partitions int64
	rows       int64
}

func schemaFingerprint(t *testing.T, db *gorm.DB, schema string) fingerprint {
	t.Helper()
	count := func(query string, args ...any) int64 {
		var n int64
		if err := db.Raw(query, args...).Scan(&n).Error; err != nil {
			t.Fatalf("count on %s: %v", schema, err)
		}
		return n
	}
	fp := fingerprint{
		tables:     count("SELECT count(*) FROM information_schema.tables WHERE table_schema = ? AND table_name <> ?", schema, mysqlTemplateReadyTable),
		columns:    count("SELECT count(*) FROM information_schema.columns WHERE table_schema = ? AND table_name <> ?", schema, mysqlTemplateReadyTable),
		indexes:    count("SELECT count(DISTINCT table_name, index_name) FROM information_schema.statistics WHERE table_schema = ? AND table_name <> ?", schema, mysqlTemplateReadyTable),
		foreignKey: count("SELECT count(*) FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ?", schema),
		checks:     count("SELECT count(*) FROM information_schema.TABLE_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ? AND CONSTRAINT_TYPE = 'CHECK'", schema),
		partitions: count("SELECT count(*) FROM information_schema.PARTITIONS WHERE TABLE_SCHEMA = ? AND PARTITION_NAME IS NOT NULL", schema),
	}
	var tables []string
	if err := db.Raw("SELECT table_name FROM information_schema.tables WHERE table_schema = ? AND table_name <> ?", schema, mysqlTemplateReadyTable).Scan(&tables).Error; err != nil {
		t.Fatalf("list tables of %s: %v", schema, err)
	}
	for _, table := range tables {
		fp.rows += count("SELECT count(*) FROM `" + schema + "`.`" + table + "`")
	}
	return fp
}
