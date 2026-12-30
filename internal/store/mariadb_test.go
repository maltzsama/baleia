package store

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"gorm.io/gorm"
)

func TestDSNSets(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		dsn  string
		want bool
	}{
		{name: "no parameters", dsn: "u:p@tcp(h:3306)/db"},
		{name: "other parameters", dsn: "u:p@tcp(h:3306)/db?parseTime=true&timeout=1s"},
		{name: "set", dsn: "u:p@tcp(h:3306)/db?parseTime=true&innodb_snapshot_isolation=ON", want: true},
		{name: "upper case", dsn: "u:p@tcp(h:3306)/?INNODB_SNAPSHOT_ISOLATION=0", want: true},
		{name: "session scope", dsn: "u:p@tcp(h:3306)/db?@@session.innodb_snapshot_isolation=1", want: true},
		{name: "question mark in the password", dsn: "u:a?innodb_snapshot_isolation=1@tcp(h:3306)/db"},
		{name: "name without a value", dsn: "u:p@tcp(h:3306)/db?innodb_snapshot_isolation"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := dsnSets(tt.dsn, snapshotIsolationVariable); got != tt.want {
				t.Errorf("dsnSets(%q) = %t, want %t", tt.dsn, got, tt.want)
			}
		})
	}
}

// openSnapshotIsolationStore opens the configured MySQL or MariaDB server with
// the extra DSN parameter, if any, and skips on a server without the variable.
// The server is asked before the parameter is added: one without the variable
// refuses every connection of a DSN that names it.
func openSnapshotIsolationStore(t *testing.T, param string) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("BALEIA_TEST_DATABASE_URL")
	if backend, err := BackendFromDSN(dsn); err != nil || backend != MySQL {
		t.Skip("BALEIA_TEST_DATABASE_URL is not a MySQL/MariaDB DSN")
	}
	ctx := context.Background()
	open := func(dsn string) *gorm.DB {
		t.Helper()
		db, err := Open(ctx, dsn, MySQL, Options{Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = Close(db) })
		return db
	}
	db := open(dsn)
	found, err := hasSystemVariable(ctx, db, snapshotIsolationVariable)
	if err != nil {
		t.Fatalf("detect the variable: %v", err)
	}
	if !found {
		t.Skipf("the server has no %s", snapshotIsolationVariable)
	}
	if param == "" {
		return db
	}
	return open(appendDSNParam(dsn, param))
}

// sessionSnapshotIsolation reads the variable on the connection db runs on.
func sessionSnapshotIsolation(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var value string
	if err := db.Table("information_schema.SESSION_VARIABLES").
		Select("VARIABLE_VALUE").
		Where(map[string]any{"VARIABLE_NAME": "INNODB_SNAPSHOT_ISOLATION"}).
		Scan(&value).Error; err != nil {
		t.Fatalf("read the session variable: %v", err)
	}
	return value
}

func TestOpenTurnsSnapshotIsolationOffOnEveryConnection(t *testing.T) {
	t.Parallel()
	db := openSnapshotIsolationStore(t, "")
	// Open transactions each hold a connection of their own.
	for i := range 3 {
		tx := db.Begin()
		if tx.Error != nil {
			t.Fatalf("begin: %v", tx.Error)
		}
		t.Cleanup(func() { tx.Rollback() })
		if got := sessionSnapshotIsolation(t, tx); got != "OFF" {
			t.Errorf("connection %d: %s = %q, want OFF", i, snapshotIsolationVariable, got)
		}
	}
}

func TestOpenKeepsTheSnapshotIsolationOfTheDSN(t *testing.T) {
	t.Parallel()
	db := openSnapshotIsolationStore(t, snapshotIsolationVariable+"=ON")
	if got := sessionSnapshotIsolation(t, db); got != "ON" {
		t.Errorf("%s = %q, want the DSN's ON", snapshotIsolationVariable, got)
	}
}
