package sqe_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/sqe"
	"github.com/maltzsama/baleia/internal/sqesql"
)

var (
	sqeDialect = dialect.NewRegistry().MustGet(dialect.SQE)
	// The catalogs of the corpus are all in scope, so that only the analysis
	// refuses a statement of it.
	inScope = []string{"lake", "sales", "s3tables", "iceberg"}
)

func complete(sql string) (string, error) {
	return sqe.Complete(sqeDialect, "lake", []string{"s"}, inScope, sql)
}

// TestShortNamesAreCompleted writes {} for "lake"."s". and {c} for "lake".
func TestShortNamesAreCompleted(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		// Queries.
		`SELECT * FROM t`:                                                           `SELECT * FROM {}t`,
		`SELECT * FROM x.t JOIN sales.x.u ON 1`:                                     `SELECT * FROM {c}x.t JOIN sales.x.u ON 1`,
		`SELECT * FROM "T" AS a, "a.b"."c.d"`:                                       `SELECT * FROM {}"T" AS a, {c}"a.b"."c.d"`,
		`SELECT 'é€ FROM t' /* FROM t */ FROM Ün`:                                   `SELECT 'é€ FROM t' /* FROM t */ FROM {}Ün`,
		"SELECT * -- FROM x\r\n\tFROM\r\nt\r\n;":                                    "SELECT * -- FROM x\r\n\tFROM\r\n{}t\r\n;",
		`SELECT * FROM t WHERE a IN (SELECT a FROM u) AND EXISTS (SELECT 1 FROM v)`: `SELECT * FROM {}t WHERE a IN (SELECT a FROM {}u) AND EXISTS (SELECT 1 FROM {}v)`,
		`SELECT * FROM information_schema.tables`:                                   `SELECT * FROM {c}information_schema.tables`,
		`SELECT * FROM t$snapshots`:                                                 `SELECT * FROM {}t$snapshots`,
		`SELECT * FROM generate_series(1, 2)`:                                       `SELECT * FROM generate_series(1, 2)`,
		`SELECT 1`:                                                                  `SELECT 1`,
		// CTEs are left, however deep, as far as they are visible.
		`WITH t AS (SELECT * FROM t) SELECT * FROM t, u`:                                        `WITH t AS (SELECT * FROM {}t) SELECT * FROM t, {}u`,
		`WITH T AS (SELECT 1) SELECT * FROM (WITH u AS (SELECT * FROM t) SELECT * FROM u) x, u`: `WITH T AS (SELECT 1) SELECT * FROM (WITH u AS (SELECT * FROM t) SELECT * FROM u) x, {}u`,
		`WITH RECURSIVE r AS (SELECT 1 n UNION ALL SELECT n FROM r) SELECT * FROM r`:            `WITH RECURSIVE r AS (SELECT 1 n UNION ALL SELECT n FROM r) SELECT * FROM r`,
		`WITH "T" AS (SELECT 1) SELECT * FROM t, "T"`:                                           `WITH "T" AS (SELECT 1) SELECT * FROM {}t, "T"`,
		`WITH x AS (SELECT 1) INSERT INTO x SELECT * FROM x`:                                    `WITH x AS (SELECT 1) INSERT INTO {}x SELECT * FROM x`,
		`WITH x AS (SELECT 1) DELETE FROM x`:                                                    `WITH x AS (SELECT 1) DELETE FROM {}x`,
		`WITH x AS (SELECT 1) DELETE x`:                                                         `WITH x AS (SELECT 1) DELETE {}x`,
		// A wildcard must spell its table as FROM does.
		`SELECT t.*, u.b FROM t JOIN u ON 1`:                  `SELECT {}t.*, u.b FROM {}t JOIN {}u ON 1`,
		`SELECT x.T . *, count(x.t.*) FROM x.t`:               `SELECT {c}x.T . *, count({c}x.t.*) FROM {c}x.t`,
		`SELECT t.* FROM u AS t WHERE 1 IN (SELECT 1 FROM t)`: `SELECT t.* FROM {}u AS t WHERE 1 IN (SELECT 1 FROM {}t)`,
		`SELECT a * t.a, t.* FROM t x`:                        `SELECT a * t.a, t.* FROM {}t x`,
		`EXPLAIN SELECT t.* FROM t`:                           `EXPLAIN SELECT {}t.* FROM {}t`,
		// DML.
		`INSERT INTO t (a) SELECT a FROM x.u`:                        `INSERT INTO {}t (a) SELECT a FROM {c}x.u`,
		`INSERT OVERWRITE t VALUES (1)`:                              `INSERT OVERWRITE {}t VALUES (1)`,
		`UPDATE t SET a = 1 WHERE t.b = 2`:                           `UPDATE {}t SET a = 1 WHERE t.b = 2`,
		`DELETE FROM x.t WHERE x.t.a = 1`:                            `DELETE FROM {c}x.t WHERE x.t.a = 1`,
		`DELETE t WHERE a = 1`:                                       `DELETE {}t WHERE a = 1`,
		`MERGE INTO t USING u ON t.a = u.a WHEN MATCHED THEN DELETE`: `MERGE INTO {}t USING {}u ON t.a = u.a WHEN MATCHED THEN DELETE`,
		// DDL and the rest.
		`CREATE TABLE IF NOT EXISTS t (a INT)`:           `CREATE TABLE IF NOT EXISTS {}t (a INT)`,
		`CREATE TABLE t (a INT) TBLPROPERTIES ('k'='v')`: `CREATE TABLE {}t (a INT) TBLPROPERTIES ('k'='v')`,
		`CREATE TABLE t LIKE u`:                          `CREATE TABLE {}t LIKE {}u`,
		`CREATE OR REPLACE VIEW v AS SELECT * FROM t`:    `CREATE OR REPLACE VIEW {}v AS SELECT * FROM {}t`,
		`CREATE SCHEMA IF NOT EXISTS n`:                  `CREATE SCHEMA IF NOT EXISTS {c}n`,
		`DROP SCHEMA sales.n CASCADE`:                    `DROP SCHEMA sales.n CASCADE`,
		`DROP TABLE IF EXISTS t, x.u PURGE`:              `DROP TABLE IF EXISTS {}t, {c}x.u PURGE`,
		`ALTER TABLE t ADD COLUMN a INT`:                 `ALTER TABLE {}t ADD COLUMN a INT`,
		`ALTER TABLE x.t RENAME TO u`:                    `ALTER TABLE {c}x.t RENAME TO u`,
		`ALTER TABLE t RENAME TO y.u`:                    `ALTER TABLE {}t RENAME TO y.u`,
		`TRUNCATE TABLE t`:                               `TRUNCATE TABLE {}t`,
		`COMMENT ON TABLE t IS 'FROM u'`:                 `COMMENT ON TABLE {}t IS 'FROM u'`,
		`COMMENT ON COLUMN t.a IS NULL`:                  `COMMENT ON COLUMN {}t.a IS NULL`,
		`EXPLAIN ANALYZE SELECT * FROM t`:                `EXPLAIN ANALYZE SELECT * FROM {}t`,
		`EXPLAIN FORMAT TREE DELETE FROM t`:              `EXPLAIN FORMAT TREE DELETE FROM {}t`,
		`SELECT * FROM table_snapshots('x', 't')`:        `SELECT * FROM table_snapshots('x', 't', 'lake')`,
		`SELECT * FROM table_files('x','t','sales') f`:   `SELECT * FROM table_files('x','t','sales') f`,
		// SQE takes no quotes off these names.
		`ANALYZE TABLE t`: `ANALYZE TABLE lake.s.t`,
		`ANALYZE x."T"`:   `ANALYZE lake.x."T"`,
		`ANALYZE"t"`:      `ANALYZE lake.s."t"`,
		"ALTER TABLE t /* a */ -- b\nEXECUTE optimize": "ALTER TABLE lake.s.t /* a */ -- b\nEXECUTE optimize",
		`ALTER TABLE t CREATE BRANCH dev`:              `ALTER TABLE lake.s.t CREATE BRANCH dev`,
		`ALTER TABLE t CREATE OR REPLACE TAG v1`:       `ALTER TABLE lake.s.t CREATE OR REPLACE TAG v1`,
		`ALTER TABLE x.t DROP BRANCH IF EXISTS dev`:    `ALTER TABLE lake.x.t DROP BRANCH IF EXISTS dev`,
		`ALTER TABLE t DROP TAG v1`:                    `ALTER TABLE lake.s.t DROP TAG v1`,
		`ALTER TABLE t DROP COLUMN branch`:             `ALTER TABLE {}t DROP COLUMN branch`,
		`SELECT"t".* FROM t FOR VERSION AS OF 1`:       `SELECT lake.s."t".* FROM lake.s.t FOR VERSION AS OF 1`,
		`ALTER TABLE t EXECUTE optimize`:               `ALTER TABLE lake.s.t EXECUTE optimize`,
		`SELECT t.* FROM/**/t FOR VERSION AS OF 1`:     `SELECT lake.s.t.* FROM/**/ lake.s.t FOR VERSION AS OF 1`,
		// Names like the ones the analysis marks tables with.
		`SELECT __sqesql999.* FROM t`:                      `SELECT __sqesql999.* FROM {}t`,
		`SELECT __SQESQL0.*, "__sqesql_0".* FROM t`:        `SELECT __SQESQL0.*, "__sqesql_0".* FROM {}t`,
		`SELECT __sqesql0.* FROM __sqesql0`:                `SELECT {}__sqesql0.* FROM {}__sqesql0`,
		`SELECT * FROM t FOR VERSION AS OF 1 JOIN u ON 1`:  `SELECT * FROM lake.s.t FOR VERSION AS OF 1 JOIN {}u ON 1`,
		`SELECT * FROM t for timestamp as of '2026-01-01'`: `SELECT * FROM lake.s.t for timestamp as of '2026-01-01'`,
		`SELECT * FROM x.t FOR SYSTEM_TIME AS OF 1`:        `SELECT * FROM lake.x.t FOR SYSTEM_TIME AS OF 1`,
		// Sent as written.
		`SHOW TABLES IN finance`:                       `SHOW TABLES IN finance`,
		`DESCRIBE t`:                                   `DESCRIBE t`,
		`CALL system.drop_table(table => 't')`:         `CALL system.drop_table(table => 't')`,
		`CALL system.unknown()`:                        `CALL system.unknown()`,
		`GRANT SELECT ON t TO ROLE r`:                  `GRANT SELECT ON t TO ROLE r`,
		`REVOKE SELECT ON t FROM ROLE r`:               `REVOKE SELECT ON t FROM ROLE r`,
		`EXPLAIN CALL system.drop_table(table => 't')`: `EXPLAIN CALL system.drop_table(table => 't')`,
		`USE finance.x`:                                `USE finance.x`,
		`SET x = 1`:                                    `SET x = 1`,
	} {
		want = strings.NewReplacer("{}", `"lake"."s".`, "{c}", `"lake".`).Replace(want)
		if got, err := complete(in); err != nil || got != want {
			t.Errorf("%q\n got %q, %v\nwant %q", in, got, err, want)
		}
	}
}

func TestWhatIsNotCompletedIsRefused(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		catalog string
		schema  []string
		sql     string
		code    queryengine.ErrorCode
		message string
	}{
		// Out of scope, written in full, in the case SQE reads.
		{"lake", nil, `COMMENT ON TABLE finance.s.t IS 'x'`, queryengine.CodeNotFound, "Catalog 'finance' does not exist"},
		{"lake", nil, `ANALYZE TABLE finance.s.t`, queryengine.CodeNotFound, "'finance'"},
		{"lake", nil, `SELECT * FROM lake.s.t, finance.s.t`, queryengine.CodeNotFound, "'finance'"},
		{"lake", nil, `SELECT * FROM "Lake".s.t`, queryengine.CodeNotFound, "'Lake'"},
		{"lake", nil, `DROP TABLE Lake.s.t`, queryengine.CodeNotFound, "'Lake'"},
		{"lake", nil, `CREATE SCHEMA finance.n`, queryengine.CodeNotFound, "'finance'"},
		{"lake", nil, `DROP CATALOG finance`, queryengine.CodeNotFound, "'finance'"},
		{"lake", nil, `SELECT * FROM table_snapshots('s', 't', 'finance')`, queryengine.CodeNotFound, "'finance'"},
		{"lake", nil, `ALTER TABLE lake.s.t RENAME TO finance.s.u`, queryengine.CodeNotFound, "'finance'"},
		{"lake", nil, `SELECT * FROM system.runtime.queries`, queryengine.CodeNotFound, "'system'"},
		// The session's own catalog left the scope.
		{"finance", []string{"s"}, `SELECT * FROM t`, queryengine.CodeNotFound, "'finance'"},
		{"finance", nil, `SELECT * FROM table_snapshots('s', 't')`, queryengine.CodeNotFound, "'finance'"},
		// Nothing to complete with.
		{"", []string{"s"}, `SELECT * FROM t`, queryengine.CodeSyntax, "names no catalog"},
		{"", nil, `SELECT * FROM s.t`, queryengine.CodeSyntax, "names no catalog"},
		{"", nil, `CREATE SCHEMA n`, queryengine.CodeSyntax, "names no catalog"},
		{"lake", nil, `SELECT * FROM t`, queryengine.CodeSyntax, "names no schema"},
		// The catalog is not certain.
		{"lake", nil, `SELECT * FROM lake.a.b.t`, queryengine.CodeSyntax, "nested namespace"},
		{"lake", nil, `CREATE SCHEMA lake.a.b`, queryengine.CodeSyntax, "nested namespace"},
		// SQE would read the quotes.
		{"My-Lake", []string{"s"}, `ANALYZE t`, queryengine.CodeSyntax, "needs quotes"},
		{"lake", []string{"a", "b"}, `SELECT * FROM t FOR VERSION AS OF 1`, queryengine.CodeSyntax, `"a.b" needs quotes`},
		// The names cannot all be told.
		{"lake", []string{"s"}, `FROM t`, queryengine.CodeSyntax, "cannot tell"},
		{"lake", []string{"s"}, `SELECT * FROM read_csv('s3://x')`, queryengine.CodeSyntax, "cannot tell"},
		{"lake", []string{"s"}, `SELECT * FROM lake.s.t; DROP TABLE finance.s.t`, queryengine.CodeSyntax, "cannot tell"},
		{"lake", []string{"s"}, `BEGIN`, queryengine.CodeSyntax, "cannot tell"},
		{"lake", []string{"s"}, `SELECT 'open`, queryengine.CodeSyntax, "cannot tell"},
		// Here the prefix would not land on the name, which the second reading sees.
		{"lake", []string{"s"}, `SELECT FROM A.$0.""`, queryengine.CodeSyntax, "cannot tell"},
	} {
		scope := append(slices.Clone(inScope), "My-Lake")
		got, err := sqe.Complete(sqeDialect, tt.catalog, tt.schema, scope, tt.sql)
		var e *queryengine.Error
		if !errors.As(err, &e) || e.Code != tt.code || !strings.Contains(e.Message, tt.message) || got != "" {
			t.Errorf("%q in %q.%q = %q, %v; want %s %q", tt.sql, tt.catalog, tt.schema, got, err, tt.code, tt.message)
		}
	}
	// A nested namespace is one quoted schema.
	got, err := sqe.Complete(sqeDialect, "lake", []string{"a", "b"}, inScope, `SELECT * FROM t`)
	if err != nil || got != `SELECT * FROM "lake"."a.b".t` {
		t.Errorf("nested namespace: %q, %v", got, err)
	}
}

// refusedCorpus are the statements of the corpus that cannot be completed.
var refusedCorpus = []string{
	// The dialect cannot read these either, so the editor refuses them.
	`INSERT INTO places VALUES (1, X'0101000000000000000000F03F0000000000000040', NULL)`,
	`SELECT * FROM ns.t FOR INCREMENTAL BETWEEN SNAPSHOT 100 AND SNAPSHOT 105`,
	`FROM orders |> WHERE order_date >= DATE '2026-01-01' |> AGGREGATE SUM(amount) AS total_spent GROUP BY customer_id`,
	`CHECK ACCESS SELECT ON analytics.events FOR USER "alice"`,
	`DENY SELECT ON sales_wh.acdemo.orders TO USER dave`,
}

func corpusStatements(tb testing.TB) []string {
	tb.Helper()
	var out []string
	for _, file := range []string{"accepted", "fallback", "opaque", "rejected"} {
		b, err := os.ReadFile("../../dialect/testdata/sqe/" + file + ".sql")
		if err != nil {
			tb.Fatal(err)
		}
		for line := range strings.Lines(string(b)) {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "--") {
				out = append(out, line)
			}
		}
	}
	return out
}

func TestCorpusIsCompleted(t *testing.T) {
	t.Parallel()
	var refused []string
	for _, sql := range corpusStatements(t) {
		if _, err := complete(sql); err != nil {
			refused = append(refused, sql)
			t.Log(err)
		}
	}
	if !slices.Equal(refused, refusedCorpus) {
		t.Errorf("refused:\n%s", strings.Join(refused, "\n"))
	}
}

// onlyInserted reports whether out is in with nothing but pieces added.
func onlyInserted(in, out string, pieces []string) bool {
	seen := map[[2]int]bool{}
	var from func(i, j int) bool
	from = func(i, j int) bool {
		if i == len(in) && j == len(out) {
			return true
		}
		if seen[[2]int{i, j}] {
			return false
		}
		seen[[2]int{i, j}] = true
		if i < len(in) && j < len(out) && in[i] == out[j] && from(i+1, j+1) {
			return true
		}
		return slices.ContainsFunc(pieces, func(p string) bool { return strings.HasPrefix(out[j:], p) && from(i, j+len(p)) })
	}
	return from(0, 0)
}

func FuzzComplete(f *testing.F) {
	for _, sql := range corpusStatements(f) {
		f.Add(sql)
	}
	f.Add("WITH t AS (SELECT t.* FROM t) SELECT * FROM t, table_refs('s','t')")
	f.Add(`ANALYZE"é"`)
	f.Add(`SELECT __sqesql1.* FROM t`)
	pieces := []string{`"lake"."s".`, `"lake".`, "lake.s.", "lake.", " ", ", 'lake'"}
	f.Fuzz(func(t *testing.T, sql string) {
		if len(sql) > 500 {
			return
		}
		out, err := complete(sql)
		if err != nil {
			return
		}
		if !onlyInserted(sql, out, pieces) {
			t.Fatalf("%q became %q", sql, out)
		}
		if out == sql {
			return
		}
		if again, err := complete(out); err != nil || again != out {
			t.Fatalf("%q became %q, then %q, %v", sql, out, again, err)
		}
		for _, n := range sqesql.Analyze(out).Names {
			if len(n.Parts) < int(n.Object) && !n.Rename && !n.Argument {
				t.Fatalf("%q: %q still holds a short name", sql, out)
			}
		}
	})
}

func TestStatementsBaleiaWritesStillRun(t *testing.T) {
	t.Parallel()
	full := `"lake"."a.b"."order"`
	explained, _ := sqeDialect.ExplainSQL(`SELECT * FROM ` + full)
	for _, sql := range []string{
		sqeDialect.FunctionQuery(),
		sqeDialect.PreviewSQL(`"lake".information_schema.schemata`, 1),
		sqeDialect.Limit(`SELECT sum("x") FROM `+full+` AS "m"`, 0),
		explained,
	} {
		// The catalog check opens a session without a catalog or a schema.
		if got, err := sqe.Complete(sqeDialect, "", nil, inScope, sql); err != nil || got != sql {
			t.Errorf("%q = %q, %v", sql, got, err)
		}
	}
}

func TestSessionSendsCompletedNames(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	workspace := []string{"lake", "sales"}
	tab := func(catalog, user string) queryengine.Session {
		spec := st.user("oidc", userToken(user))
		spec.Catalog, spec.Schema = catalog, []string{"s"}
		spec.AllowedCatalogs = nil
		spec.AllowedCatalogsSource = func(context.Context) ([]string, error) { return workspace, nil }
		return open(t, e, spec)
	}
	lake, sales := tab("lake", "alice"), tab("sales", "alice")
	// Two tabs of one token: the same short name, never the other catalog.
	for s, sent := range map[queryengine.Session]string{lake: `SELECT * FROM "lake"."s".orders`, sales: `SELECT * FROM "sales"."s".orders`} {
		for range 3 {
			if err := run(s, `SELECT * FROM orders`, sink{}); err != nil {
				t.Fatal(err)
			}
		}
		if got := len(server.seen(sent)); got != 9 {
			t.Errorf("%q: %d calls, want 9", sent, got)
		}
	}
	if got := len(server.seen(`SELECT * FROM orders`)); got != 0 {
		t.Errorf("the short name was sent %d times", got)
	}

	workspace = []string{"lake"}
	calls := server.total()
	for _, sql := range []string{`SELECT * FROM orders`, `SELECT * FROM sales.s.orders`, `FROM orders`} {
		if err := run(sales, sql, sink{}); err == nil {
			t.Errorf("%q: sent after the catalog left the workspace", sql)
		}
	}
	if server.total() != calls {
		t.Error("a refused statement reached the server")
	}
}
