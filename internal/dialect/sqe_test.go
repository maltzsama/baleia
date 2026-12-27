package dialect

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	sqlglot "github.com/maltzsama/sqlglot-go"
	"github.com/maltzsama/sqlglot-go/expressions"
)

// corpus reads testdata/sqe/name: one statement per line.
func corpus(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile("testdata/sqe/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range strings.Lines(string(b)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "--") {
			out = append(out, line)
		}
	}
	return out
}

// The split must return the user's own bytes: they are what SQE receives.
func TestSQE_corpusParses(t *testing.T) {
	t.Parallel()
	d := testRegistry.MustGet(SQE)
	for file, opaque := range map[string]bool{"accepted.sql": false, "opaque.sql": true} {
		lines := corpus(t, file)
		if got := split(t, SQE, strings.Join(lines, ";\n")+";"); !slices.Equal(got, lines) {
			t.Errorf("%s: split changed the script: %q", file, got)
		}
		for _, sql := range lines {
			expr, err := ParseStatement(d, sql)
			if err != nil {
				t.Errorf("%s: %s: %v", file, sql, err)
			} else if got := expr.Kind() == expressions.KindCommand; got != opaque {
				t.Errorf("%s: opaque = %v: %s", file, got, sql)
			}
		}
	}
}

func TestSQE_corpusRejected(t *testing.T) {
	t.Parallel()
	d := testRegistry.MustGet(SQE)
	for _, sql := range corpus(t, "rejected.sql") {
		if _, err := ParseStatement(d, sql); !errors.Is(err, ErrInvalid) {
			t.Errorf("now parses, move it out of rejected.sql: %s (%v)", sql, err)
		}
		if _, err := d.SplitStatements("SELECT 1; " + sql); !errors.Is(err, ErrInvalid) {
			t.Errorf("now splits: %s (%v)", sql, err)
		}
	}
}

func TestSQE_genericFallback(t *testing.T) {
	t.Parallel()
	d := testRegistry.MustGet(SQE)
	name, err := SqlglotDialect(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range corpus(t, "fallback.sql") {
		if _, err := sqlglot.ParseOne(sql, name); err == nil {
			t.Errorf("the DuckDB parser now reads it: %s", sql)
		}
		if _, err := ParseStatement(d, sql); err != nil {
			t.Errorf("%s: %v", sql, err)
		}
		if got := split(t, SQE, sql+";\nSELECT 2"); !slices.Equal(got, []string{sql, "SELECT 2"}) {
			t.Errorf("split %q: %q", sql, got)
		}
	}
}

// DuckDB strings, which the generic dialect splits in the wrong place.
func TestSQE_splitsDuckDBStrings(t *testing.T) {
	t.Parallel()
	want := []string{`SELECT $$a;b$$`, `SELECT E'a\';b'`}
	if got := split(t, SQE, strings.Join(want, "; ")); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

// Everything the dialect writes must be readable by the dialect's own parser.
func TestSQE_generatedSQL(t *testing.T) {
	t.Parallel()
	d := testRegistry.MustGet(SQE)
	ts := time.Date(2024, 3, 5, 10, 20, 30, 0, time.UTC)
	for _, c := range []struct {
		v    any
		typ  LogicalType
		want string
	}{
		{1e300, TypeFloat64, "CAST('1e+300' AS DOUBLE)"},
		{[]byte{0xca, 0xfe}, TypeBinary, "decode('CAFE', 'hex')"},
		{ts, TypeTimestamp, "TIMESTAMP '2024-03-05 10:20:30'"},
		{ts, TypeTimestampTZ, "CAST('2024-03-05 10:20:30+00:00' AS TIMESTAMP(6) WITH TIME ZONE)"},
		{`{"a":1}`, TypeJSON, `'{"a":1}'`},
	} {
		got, err := d.Literal(c.v, c.typ)
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v (want %q)", c.typ, got, err, c.want)
		}
		if _, err := ParseStatement(d, "SELECT "+got); err != nil {
			t.Errorf("%s: %v", got, err)
		}
	}
	if got, err := d.Cast("x", TypeBinary); err != nil || got != "CAST(x AS BYTEA)" {
		t.Errorf("binary cast: %q, %v", got, err)
	}
	if _, err := d.Cast("x", TypeJSON); !errors.Is(err, ErrUnsupported) {
		t.Errorf("json cast: %v", err)
	}
	if got, err := d.Qualify("c", []string{"a", "b"}, "t"); err != nil || got != `"c"."a.b"."t"` {
		t.Errorf("nested namespace: %q, %v", got, err)
	}
	if got := d.PreviewSQL(`"c".information_schema.schemata`, 1); got != `SELECT * FROM "c".information_schema.schemata LIMIT 1` {
		t.Errorf("preview: %s", got)
	}
	if got, ok := d.ExplainSQL("SELECT 1;"); !ok || got != "EXPLAIN SELECT 1" {
		t.Errorf("explain: %q", got)
	}
	if got, err := d.CreateView(`"v"`, "SELECT 1", true); err != nil || got != "CREATE OR REPLACE VIEW \"v\" AS\nSELECT 1" {
		t.Errorf("view: %q, %v", got, err)
	}
}

func TestSQE_functionCatalog(t *testing.T) {
	t.Parallel()
	for _, name := range testRegistry.Names() {
		d := testRegistry.MustGet(name)
		sqe := name == SQE
		if got := len(d.TableFunctions()) > 0; got != sqe {
			t.Errorf("%s: has table functions = %v", name, got)
		}
		if got := d.FunctionRowsTyped(); got != (sqe || name == Trino) {
			t.Errorf("%s: typed rows = %v", name, got)
		}
	}
	d := testRegistry.MustGet(SQE)
	if d.FunctionQuery() != "SHOW FUNCTIONS" {
		t.Errorf("query = %q", d.FunctionQuery())
	}
	for _, f := range d.TableFunctions() {
		if strings.HasPrefix(f.Name, "read_") || !strings.HasPrefix(f.Signature, f.Name+"(") {
			t.Errorf("table function %+v", f)
		}
	}
}
