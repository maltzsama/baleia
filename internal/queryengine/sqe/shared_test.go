package sqe_test

import (
	"context"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/queryengine"
)

// What SQE keeps for the token, and every tab would share, is not sent (#1448).
func TestSharedStateIsRefused(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	spec := st.user("oidc", userToken("alice"))
	spec.AllowedCatalogs = []string{"lake"}
	s := open(t, e, spec)

	calls := server.total()
	for sql, message := range map[string]string{
		`BEGIN`: "no transactions",
		`START TRANSACTION ISOLATION LEVEL READ COMMITTED, READ WRITE`: "no transactions",
		`COMMIT`:                        "no transactions",
		`ROLLBACK`:                      "no transactions",
		`EXPLAIN ANALYZE COMMIT`:        "no transactions",
		`GRANT x TO y; BEGIN`:           "no transactions",
		`SET WRITE_BRANCH = 'audit'`:    "write branch",
		`RESET WRITE_BRANCH`:            "write branch",
		`SET SNAPSHOT_PROPERTIES ()`:    "snapshot properties",
		`RESET SNAPSHOT_PROPERTIES;`:    "snapshot properties",
		`(SET WRITE_BRANCH audit)`:      "write branch",
		`SELECT 1; /* x */ ROLLBACK ;`:  "no transactions",
		`-- x` + "\n" + `SAVEPOINT one`: "no transactions",
	} {
		started := false
		cb := queryengine.Callbacks{OnStart: func(queryengine.QueryHandle) { started = true }}
		err := s.Execute(context.Background(), sql, cb, sink{})
		if queryengine.CodeOf(err) != queryengine.CodeNotSupported || !strings.Contains(err.Error(), message) {
			t.Errorf("%q = %v, want not_supported saying %q", sql, err, message)
		}
		if started {
			t.Errorf("%q: a refused statement started", sql)
		}
	}
	if server.total() != calls {
		t.Error("a refused statement reached the server")
	}

	// The other SET and RESET forms change nothing another tab sees; SQE
	// answers them.
	for _, sql := range []string{
		`SET SESSION WRITE_BRANCH = 'audit'`, `SET TIME ZONE 'UTC'`, `SET TRANSACTION READ ONLY`,
		`SET x = 1`, `RESET SESSION x`,
	} {
		before := server.total()
		if err := run(s, sql, sink{}); err != nil {
			t.Errorf("%q: %v", sql, err)
		} else if server.total() == before || len(server.seen(word(sql))) == 0 {
			t.Errorf("%q did not reach the server as written", sql)
		}
	}
}
