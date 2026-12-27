package agentpolicy

import "testing"

// A read keyword does not make an SQE statement a read, and no viewer calls.
func TestStatementRules_SQE(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		role, sql string
		want      bool
	}{
		{"viewer", "SELECT * FROM s.t", true},
		{"viewer", "EXPLAIN SELECT 1", true},
		{"viewer", "EXPLAIN DELETE FROM t", false},
		{"viewer", "WITH x AS (SELECT 1) INSERT INTO t SELECT * FROM x", false},
		{"viewer", "SELECT * INTO n FROM t", false},
		{"viewer", "CALL system.table_health(table => 'ns.t')", false},
		{"viewer", "TRUNCATE TABLE t", false},
		{"editor", "CALL system.expire_snapshots(table => 'ns.t')", true},
		{"editor", "DROP CATALOG x", false},
		{"viewer", "USE s", false},
		{"viewer", "SET CATALOG c", false},
		{"viewer", "EXPLAIN USE s", false},
		{"editor", "SET CATALOG c", true},
		{"editor", "BEGIN", false},
		{"editor", "START TRANSACTION", false},
		{"editor", "SET WRITE_BRANCH 'a'", false},
		{"editor", "RESET SNAPSHOT_PROPERTIES", false},
	} {
		f := newFixture()
		f.store.engine.Kind = "sqe"
		f.store.role = tc.role
		if dec := f.check(t, f.call(ToolRunQuery, str(tc.sql))); dec.Allowed != tc.want {
			t.Errorf("%s %q: decision = %+v, want allowed=%v", tc.role, tc.sql, dec, tc.want)
		}
	}
}
