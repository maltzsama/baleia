package store

import (
	"context"
	"strings"

	"gorm.io/gorm"
)

// snapshotIsolationVariable is MariaDB's innodb_snapshot_isolation, on by
// default from 11.8. With it on, a locking read or write of a row committed
// after the transaction's snapshot fails with error 1020. The store's
// transactions are written for the behavior with it off: they wait for the row
// lock and read the latest committed version.
const snapshotIsolationVariable = "innodb_snapshot_isolation"

// openWithoutSnapshotIsolation opens a MySQL or MariaDB pool with the variable
// off. The setting goes in the DSN so that the driver applies it to every
// connection of the pool. A server without the variable refuses the connection,
// and the pool is then opened with the DSN as given. A value the operator put in
// the DSN is kept.
func openWithoutSnapshotIsolation(ctx context.Context, dsn string, opts Options) (*gorm.DB, error) {
	if dsnSets(dsn, snapshotIsolationVariable) {
		return openPool(ctx, dsn, MySQL, opts)
	}
	db, err := openPool(ctx, appendDSNParam(dsn, snapshotIsolationVariable+"=OFF"), MySQL, opts)
	if refusesSnapshotIsolation(err) {
		return openPool(ctx, dsn, MySQL, opts)
	}
	return db, err
}

// refusesSnapshotIsolation reads the error's text, which names the unknown variable (1193), because the store imports no database driver.
func refusesSnapshotIsolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), snapshotIsolationVariable)
}

// dsnSets reports whether the MySQL DSN already assigns the system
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
