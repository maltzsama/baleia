package store_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/testdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type snapshotRow struct {
	ID    int `gorm:"primaryKey;autoIncrement:false"`
	Value int
}

func (snapshotRow) TableName() string { return "snapshot_rows" }

// changedRowAccesses are the ways a transaction touches the latest version of a
// row: a locking read and a write.
var changedRowAccesses = []struct {
	name   string
	access func(tx *gorm.DB) error
}{
	{name: "lock", access: func(tx *gorm.DB) error {
		var row snapshotRow
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&row, 1).Error; err != nil {
			return err
		}
		if row.Value != 2 {
			return errors.New("the locking read did not return the committed value")
		}
		return nil
	}},
	{name: "update", access: func(tx *gorm.DB) error {
		return tx.Model(&snapshotRow{ID: 1}).Update("value", 3).Error
	}},
}

// accessChangedRow takes a transaction's snapshot with a plain read, commits a
// change to the row on another connection and returns what access then answers
// inside the transaction.
func accessChangedRow(t *testing.T, db *gorm.DB, access func(tx *gorm.DB) error) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db = db.WithContext(ctx)
	if err := db.Save(&snapshotRow{ID: 1, Value: 1}).Error; err != nil {
		t.Fatalf("seed the row: %v", err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatalf("begin: %v", tx.Error)
	}
	defer tx.Rollback()
	var seen snapshotRow
	if err := tx.First(&seen, 1).Error; err != nil {
		t.Fatalf("take the snapshot: %v", err)
	}
	if err := db.Model(&snapshotRow{ID: 1}).Update("value", 2).Error; err != nil {
		t.Fatalf("change the row on another connection: %v", err)
	}
	if err := access(tx); err != nil {
		return err
	}
	return tx.Commit().Error
}

func TestOpenAcceptsARowChangedAfterTheSnapshot(t *testing.T) {
	t.Parallel()
	db := testdb.New(t)
	if err := db.AutoMigrate(&snapshotRow{}); err != nil {
		t.Fatalf("create the table: %v", err)
	}
	// One row serves every case, so they run one after the other.
	for _, tt := range changedRowAccesses {
		if err := accessChangedRow(t, db, tt.access); err != nil {
			t.Errorf("%s the changed row: %v", tt.name, err)
		}
	}
}

func TestOpenKeepsTheSnapshotIsolationOfTheDSN(t *testing.T) {
	t.Parallel()
	dsn := testdb.DSN(t)
	if backend, err := store.BackendFromDSN(dsn); err != nil || backend != store.MySQL {
		t.Skip("BALEIA_TEST_DATABASE_URL is not a MySQL/MariaDB DSN")
	}
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	db, err := store.Open(context.Background(), dsn+separator+"innodb_snapshot_isolation=ON", store.MySQL,
		store.Options{Logger: slog.New(slog.DiscardHandler)})
	if err != nil && strings.Contains(err.Error(), "innodb_snapshot_isolation") {
		t.Skip("the server has no innodb_snapshot_isolation")
	}
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	if err := db.AutoMigrate(&snapshotRow{}); err != nil {
		t.Fatalf("create the table: %v", err)
	}
	for _, tt := range changedRowAccesses {
		err := accessChangedRow(t, db, tt.access)
		if err == nil || !strings.Contains(err.Error(), "Error 1020") {
			t.Errorf("%s the changed row = %v, want error 1020", tt.name, err)
		}
	}
}
