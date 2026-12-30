package store

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// snapshotIsolationVariable is MariaDB's innodb_snapshot_isolation, on by
// default from 11.8. With it on, a locking read or write of a row committed
// after the transaction's snapshot fails with error 1020. The store's
// transactions are written for the behavior with it off: they wait for the row
// lock and read the latest committed version.
const snapshotIsolationVariable = "innodb_snapshot_isolation"

// withoutSnapshotIsolation turns the variable off for the store's sessions on a
// server that has it. db is the pool opened with dsn: it is returned unchanged
// when nothing has to change, and otherwise closed and replaced. The setting
// goes in the DSN so that the driver applies it to every connection of the
// pool; a DSN naming a variable the server does not have cannot connect, hence
// the detection first. A value the operator put in the DSN is kept.
func withoutSnapshotIsolation(ctx context.Context, db *gorm.DB, dsn string, reopen func(dsn string) (*gorm.DB, error)) (*gorm.DB, error) {
	if dsnSets(dsn, snapshotIsolationVariable) {
		return db, nil
	}
	found, err := hasSystemVariable(ctx, db, snapshotIsolationVariable)
	if err != nil {
		_ = Close(db)
		return nil, err
	}
	if !found {
		return db, nil
	}
	if err := Close(db); err != nil {
		return nil, fmt.Errorf("close the store probe connection: %w", err)
	}
	return reopen(appendDSNParam(dsn, snapshotIsolationVariable+"=OFF"))
}

// hasSystemVariable reports whether the server lists name in
// information_schema.SYSTEM_VARIABLES. Only MariaDB has that table, so it is
// looked up before it is read.
func hasSystemVariable(ctx context.Context, db *gorm.DB, name string) (bool, error) {
	var tables int64
	if err := db.WithContext(ctx).Table("information_schema.TABLES").
		Where(map[string]any{"TABLE_SCHEMA": "information_schema", "TABLE_NAME": "SYSTEM_VARIABLES"}).
		Count(&tables).Error; err != nil {
		return false, fmt.Errorf("look up the server's variable list: %w", err)
	}
	if tables == 0 {
		return false, nil
	}
	var variables int64
	if err := db.WithContext(ctx).Table("information_schema.SYSTEM_VARIABLES").
		Where(map[string]any{"VARIABLE_NAME": strings.ToUpper(name)}).
		Count(&variables).Error; err != nil {
		return false, fmt.Errorf("look up the %s variable: %w", name, err)
	}
	return variables > 0, nil
}

// dsnSets reports whether the go-sql-driver DSN already assigns the system
// variable, in any of the spellings the driver passes on to SET.
func dsnSets(dsn, variable string) bool {
	// Like the driver, look for the parameters after the last slash: a
	// password may contain "?".
	_, params, _ := strings.Cut(dsn[strings.LastIndex(dsn, "/")+1:], "?")
	for param := range strings.SplitSeq(params, "&") {
		key, _, assigned := strings.Cut(param, "=")
		key = strings.TrimPrefix(strings.ToLower(key), "@@")
		key = strings.TrimPrefix(key, "session.")
		if assigned && key == variable {
			return true
		}
	}
	return false
}
