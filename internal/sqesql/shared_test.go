package sqesql_test

import (
	"testing"

	"github.com/maltzsama/baleia/internal/sqesql"
)

func TestSharedStateIsRead(t *testing.T) {
	t.Parallel()
	for want, statements := range map[sqesql.Shared][]string{
		sqesql.Transaction: {
			`BEGIN`, `begin;`, `BEGIN TRANSACTION`, `BEGIN WORK`, `BEGIN DEFERRED`, `BEGIN READ ONLY`, `BEGIN SELECT 1; END`,
			`START TRANSACTION`, `Start /* x */ Transaction READ ONLY`, `COMMIT`, `COMMIT WORK`, `COMMIT AND NO CHAIN`,
			`END`, `END TRANSACTION`, `ROLLBACK`, `ROLLBACK TO SAVEPOINT a`, `ABORT`, `SAVEPOINT a`,
			`RELEASE a`, `RELEASE SAVEPOINT a`,
			// Nothing hides one.
			"-- x\nBEGIN", "-- x\rSELECT\nBEGIN", `/* x */ ((ROLLBACK))`, "\u00a0\fBEGIN", `;BEGIN`,
			`SELECT 1; BEGIN`, `BEGIN; SELECT 1`, `SHOW TABLES; COMMIT`, `SELECT 1; EXPLAIN BEGIN`,
			`EXPLAIN BEGIN`, `EXPLAIN ANALYZE VERBOSE COMMIT`, `EXPLAIN FULL ROLLBACK`, `EXPLAIN FORMAT JSON BEGIN`,
			`EXPLAIN (FORMAT JSON, ANALYZE) END`, `EXPLAIN (COMMIT)`, `EXPLAIN DESCRIBE ABORT`,
			`SELECT 1; EXPLAIN FORMAT JSON BEGIN`,
		},
		sqesql.WriteBranch: {
			`SET WRITE_BRANCH = 'a'`, `set write_branch a`, `SET WRITE_BRANCH "a"`, `SET/**/WRITE_BRANCH=DEFAULT`,
			"SET\vWRITE_BRANCH NULL", `SET WRITE_BRANCH`, `RESET WRITE_BRANCH`, `EXPLAIN SET WRITE_BRANCH 'a'`,
			`SELECT 1; reset Write_Branch;`, `SELECT 1; EXPLAIN SET WRITE_BRANCH 'a'`,
		},
		sqesql.SnapshotProperties: {
			`SET SNAPSHOT_PROPERTIES ('a' = 'b')`, `SET SNAPSHOT_PROPERTIES = ()`, `RESET SNAPSHOT_PROPERTIES`,
			`(set snapshot_properties())`,
		},
		// SQE does not read these as any of the above.
		0: {
			`SET SESSION WRITE_BRANCH = 'a'`, `SET LOCAL WRITE_BRANCH = 'a'`, `SET "WRITE_BRANCH" = 'a'`,
			`SET TRANSACTION READ ONLY`, `SET TIME ZONE 'UTC'`, `SET x = 1`, `RESET SESSION x`, `START`,
			`SELECT 'a; BEGIN'`, `SELECT 1 -- ; BEGIN`, `SELECT begin, "commit" FROM end`, `DESCRIBE commit_log`,
			`EXPLAIN SELECT 1`, `EXPLAIN (ANALYZE) SELECT 1`, `CREATE TABLE release (a int)`, `"BEGIN"`, ``,
		},
	} {
		for _, sql := range statements {
			a := sqesql.Analyze(sql)
			if a.Shared != want {
				t.Errorf("%q: shared %d, want %d", sql, a.Shared, want)
			}
			if want != 0 && (!a.Write || a.Switch != nil) {
				t.Errorf("%q: %+v, want a write that moves nothing", sql, a)
			}
		}
	}
}
