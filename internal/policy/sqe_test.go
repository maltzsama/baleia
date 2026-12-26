package policy

import (
	"os"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/dialect"
)

// The statements SQE has that the parser keeps opaque go through (ADR 0032);
// catalog management and every unknown one stay out.
func TestForbiddenInEditor_SQE(t *testing.T) {
	t.Parallel()
	d := dialect.NewRegistry().MustGet(dialect.SQE)
	corpus, err := os.ReadFile("../dialect/testdata/sqe/opaque.sql")
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{
		"CALL system.expire_snapshots(table => 'ns.t')", "TRUNCATE TABLE t",
		"ALTER TABLE t EXECUTE optimize", "ANALYZE TABLE t", "COMMENT ON TABLE t IS 'x'",
		"REVOKE SELECT ON sales FROM ROLE r", "DROP TABLE t",
		"USE s", `USE "L"."S q"`, "USE CATALOG c", `use catalog "My Cat";`, "SET CATALOG c",
		`SET CATALOG "My Cat"`, "set /* x */ catalog c;", "/* x */ USE s",
		// Refused by the session, which says how to write it.
		"USE a.b.c", "SET CATALOG 'c'",
	}
	for line := range strings.Lines(string(corpus)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "--") {
			allowed = append(allowed, line)
		}
	}
	for _, sql := range allowed {
		if ForbiddenInEditor(d, sql) {
			t.Errorf("%q forbidden", sql)
		}
	}
	for _, sql := range []string{
		"CREATE CATALOG x", "DROP CATALOG x", "CREATE OR REPLACE SECRET s (TYPE s3)", "DROP SECRET s",
		"ALTER CATALOG c SET TAGS ('a')", "ATTACH 'x' AS y", "DETACH y",
		"SET SESSION AUTHORIZATION admin", "CALL foo()", "CALL system.invented()", "VACUUM t",
		"COPY t TO 'x'", "SELECT 1; DROP CATALOG x", "SELECT 'open",
	} {
		if !ForbiddenInEditor(d, sql) {
			t.Errorf("%q allowed", sql)
		}
	}
	// The gate of another dialect is its own.
	trino := dialect.NewRegistry().MustGet(dialect.Trino)
	for _, sql := range []string{"CALL system.expire_snapshots(table => 'ns.t')", "ANALYZE FOO BAR BAZ("} {
		if !ForbiddenInEditor(trino, sql) {
			t.Errorf("trino: %q allowed", sql)
		}
	}
}
