package queryparams_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryparams"
	sqlglot "github.com/maltzsama/sqlglot-go"
	"github.com/maltzsama/sqlglot-go/tokens"
)

func str(s string) *string { return &s }

var allDialects = []string{
	dialect.Trino, dialect.PostgreSQL, dialect.MySQL, dialect.MariaDB,
	dialect.TSQL, dialect.Oracle, dialect.SQLite, dialect.ClickHouse,
}

func dialectOf(t *testing.T, name string) dialect.Dialect {
	t.Helper()
	d, ok := dialect.NewRegistry().Get(name)
	if !ok {
		t.Fatalf("no dialect %q", name)
	}
	return d
}

func TestNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		sql  string
		want []string
	}{
		{"none", "SELECT 1", nil},
		{"one", "SELECT * FROM t WHERE d = :start_date", []string{"start_date"}},
		{"repeated and ordered", "SELECT :b, :a, :b", []string{"b", "a"}},
		{"list of names", "SELECT * FROM t WHERE x IN (:p1,:p2)", []string{"p1", "p2"}},
		{"keyword as a name", "SELECT :date, :end", []string{"date", "end"}},
		{"cast", "SELECT x::date, y::int FROM t", nil},
		{"cast and parameter", "SELECT x::date FROM t WHERE y = :y", []string{"y"}},
		{"string", "SELECT ':a', 'it''s :b' FROM t", nil},
		{"line comment", "SELECT 1 -- :a\n, :b", []string{"b"}},
		{"block comment", "SELECT /* :a */ :b", []string{"b"}},
		{"path", "SELECT doc:field FROM t", nil},
		{"slice", "SELECT a[1:2], a[x:y] FROM t", nil},
		{"positional is not named", "SELECT :1, ?", nil},
		{"script", "SELECT :a; SELECT :b, :a", []string{"a", "b"}},
		{"quoted identifier", `SELECT ":a" FROM t`, nil},
	}
	for _, dname := range allDialects {
		d := dialectOf(t, dname)
		for _, tt := range tests {
			t.Run(dname+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				got, err := queryparams.Names(d, tt.sql)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Join(got, ",") != strings.Join(tt.want, ",") {
					t.Errorf("Names(%q) = %v, want %v", tt.sql, got, tt.want)
				}
			})
		}
	}
}

func TestBindLeavesSQLWithoutParametersAlone(t *testing.T) {
	t.Parallel()
	sql := "SELECT x::date, ':a' FROM t -- :b\nWHERE y = 1"
	for _, dname := range allDialects {
		got, err := queryparams.Bind(dialectOf(t, dname), sql, nil)
		if err != nil || got != sql {
			t.Errorf("%s: Bind = %q, %v", dname, got, err)
		}
	}
}

func TestBindTypedLiterals(t *testing.T) {
	t.Parallel()
	d := dialectOf(t, dialect.PostgreSQL)
	tests := []struct {
		name  string
		param queryparams.Param
		want  string
	}{
		{"text", queryparams.Param{Name: "v", Type: queryparams.Text, Value: str("it's")}, "SELECT 'it''s'"},
		{"number", queryparams.Param{Name: "v", Type: queryparams.Number, Value: str("12.5")}, "SELECT 12.5"},
		{"negative number is wrapped", queryparams.Param{Name: "v", Type: queryparams.Number, Value: str("-3")}, "SELECT (-3)"},
		{"boolean", queryparams.Param{Name: "v", Type: queryparams.Boolean, Value: str("TRUE")}, "SELECT TRUE"},
		{"date", queryparams.Param{Name: "v", Type: queryparams.Date, Value: str("2026-01-31")}, "SELECT DATE '2026-01-31'"},
		{"timestamp", queryparams.Param{Name: "v", Type: queryparams.Timestamp, Value: str("2026-01-31T10:20:30Z")}, "SELECT TIMESTAMP '2026-01-31 10:20:30'"},
		{"null", queryparams.Param{Name: "v", Type: queryparams.Date, Value: nil}, "SELECT NULL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := queryparams.Bind(d, "SELECT :v", []queryparams.Param{tt.param})
			if err != nil || got != tt.want {
				t.Errorf("Bind = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestBindReplacesEveryUseAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	d := dialectOf(t, dialect.Trino)
	got, err := queryparams.Bind(d, "SELECT x::date, ':a' FROM t WHERE a = :a AND b IN (:a,:b) -- :a",
		[]queryparams.Param{
			{Name: "a", Type: queryparams.Number, Value: str("1")},
			{Name: "b", Type: queryparams.Text, Value: str("z")},
			{Name: "unused", Type: queryparams.Text, Value: str("ignored")},
		})
	want := "SELECT x::date, ':a' FROM t WHERE a = 1 AND b IN (1,'z') -- :a"
	if err != nil || got != want {
		t.Errorf("Bind = %q, %v; want %q", got, err, want)
	}
}

func TestBindReportsEveryProblem(t *testing.T) {
	t.Parallel()
	d := dialectOf(t, dialect.Trino)
	_, err := queryparams.Bind(d, "SELECT :missing, :n, :day, :flag, :ts", []queryparams.Param{
		{Name: "n", Type: queryparams.Number, Value: str("1e")},
		{Name: "day", Type: queryparams.Date, Value: str("2026-02-30")},
		{Name: "flag", Type: queryparams.Boolean, Value: str("yes")},
		{Name: "ts", Type: queryparams.Timestamp, Value: str("yesterday")},
	})
	var perr *queryparams.Error
	if !errors.As(err, &perr) {
		t.Fatalf("err = %v, want *Error", err)
	}
	got := map[string]string{}
	for _, p := range perr.Problems {
		got[p.Name] = p.Code
	}
	want := map[string]string{
		"missing": queryparams.CodeRequired, "n": queryparams.CodeInvalidFormat, "day": queryparams.CodeInvalidFormat,
		"flag": queryparams.CodeInvalidFormat, "ts": queryparams.CodeInvalidFormat,
	}
	for name, code := range want {
		if got[name] != code {
			t.Errorf("%s = %q, want %q (all: %v)", name, got[name], code, got)
		}
	}
}

func TestBindLimits(t *testing.T) {
	t.Parallel()
	d := dialectOf(t, dialect.Trino)
	_, err := queryparams.Bind(d, "SELECT :t", []queryparams.Param{
		{Name: "t", Type: queryparams.Text, Value: str(strings.Repeat("a", queryparams.MaxTextLength+1))},
	})
	var perr *queryparams.Error
	if !errors.As(err, &perr) || perr.Problems[0].Code != queryparams.CodeTooLong {
		t.Errorf("long text = %v", err)
	}
	var many []string
	for i := 0; i <= queryparams.MaxParameters; i++ {
		many = append(many, ":p"+strings.Repeat("x", i))
	}
	if _, err := queryparams.Names(d, "SELECT "+strings.Join(many, ", ")); !errors.Is(err, queryparams.ErrTooMany) {
		t.Errorf("too many = %v", err)
	}
}

// injection holds values written to change the structure of a statement.
var injection = []string{
	`'; DROP TABLE users; --`,
	`' OR '1'='1`,
	`\' OR 1=1 --`,
	`\`,
	`'' ; SELECT pg_sleep(10) --`,
	"a'\n; DELETE FROM t; --",
	`"; DROP TABLE x; --`,
	`$$; DROP TABLE x; $$`,
	`${jndi:ldap://x}`,
	`/* x */ UNION SELECT password FROM users --`,
	`N'x'`,
	`:other`,
	"‘; DROP TABLE x; --’",
}

// A text value stays one string literal on every dialect: the statement still
// has the same tokens around it and one statement.
func TestBindTextCannotChangeTheStatement(t *testing.T) {
	t.Parallel()
	for _, dname := range allDialects {
		d := dialectOf(t, dname)
		for _, payload := range injection {
			t.Run(dname+"/"+payload, func(t *testing.T) {
				t.Parallel()
				sql := "SELECT a FROM t WHERE b = :v AND c = 1"
				bound, err := queryparams.Bind(d, sql, []queryparams.Param{{Name: "v", Type: queryparams.Text, Value: str(payload)}})
				if err != nil {
					t.Fatalf("Bind: %v", err)
				}
				name, err := dialect.SqlglotDialect(d)
				if err != nil {
					t.Fatal(err)
				}
				lexemes, err := sqlglot.Tokenize(bound, name)
				if err != nil {
					t.Fatalf("tokenize %q: %v", bound, err)
				}
				want, err := sqlglot.Tokenize(strings.Replace(sql, ":v", "'x'", 1), name)
				if err != nil {
					t.Fatal(err)
				}
				if len(lexemes) != len(want) {
					t.Fatalf("bound = %q: %d tokens, want %d", bound, len(lexemes), len(want))
				}
				for i := range want {
					got := lexemes[i].TokenType
					if got == tokens.NATIONAL_STRING { // T-SQL writes strings as N'...'
						got = tokens.STRING
					}
					if got != want[i].TokenType {
						t.Fatalf("bound = %q: token %d is %v, want %v", bound, i, got, want[i].TokenType)
					}
				}
				spans, err := d.Statements(bound)
				if err != nil || len(spans) != 1 {
					t.Fatalf("bound = %q: %d statements, %v", bound, len(spans), err)
				}
			})
		}
	}
}

// Numbers, booleans, dates and timestamps are checked, so a payload is refused
// instead of written.
func TestBindTypedValuesRefusePayloads(t *testing.T) {
	t.Parallel()
	for _, dname := range allDialects {
		d := dialectOf(t, dname)
		for _, typ := range []queryparams.Type{queryparams.Number, queryparams.Boolean, queryparams.Date, queryparams.Timestamp} {
			for _, payload := range injection {
				_, err := queryparams.Bind(d, "SELECT :v", []queryparams.Param{{Name: "v", Type: typ, Value: str(payload)}})
				var perr *queryparams.Error
				if !errors.As(err, &perr) {
					t.Errorf("%s %s %q was accepted", dname, typ, payload)
				}
			}
		}
	}
}

// A negative number next to an operator never forms a comment or a second sign.
func TestBindNegativeNumberNextToOperators(t *testing.T) {
	t.Parallel()
	for _, dname := range allDialects {
		d := dialectOf(t, dname)
		got, err := queryparams.Bind(d, "SELECT 1-:n, 1 - :n", []queryparams.Param{{Name: "n", Type: queryparams.Number, Value: str("-5")}})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, "--") {
			t.Errorf("%s: %q holds a comment start", dname, got)
		}
		name, _ := dialect.SqlglotDialect(d)
		lexemes, err := sqlglot.Tokenize(got, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, tok := range lexemes {
			if tok.TokenType == tokens.COMMENT {
				t.Errorf("%s: %q tokenizes a comment", dname, got)
			}
		}
	}
}

func TestBindDatesAndBooleansPerDialect(t *testing.T) {
	t.Parallel()
	for _, dname := range allDialects {
		d := dialectOf(t, dname)
		got, err := queryparams.Bind(d, "SELECT :d, :b, :t", []queryparams.Param{
			{Name: "d", Type: queryparams.Date, Value: str("2026-01-31")},
			{Name: "b", Type: queryparams.Boolean, Value: str("true")},
			{Name: "t", Type: queryparams.Timestamp, Value: str("2026-01-31 10:20:30")},
		})
		if left, _ := queryparams.Names(d, got); err != nil || len(left) != 0 {
			t.Errorf("%s: Bind = %q, %v (left %v)", dname, got, err, left)
		}
		if spans, err := d.Statements(got); err != nil || len(spans) != 1 {
			t.Errorf("%s: %q does not parse as one statement: %v", dname, got, err)
		}
	}
}

func TestBindRefusesUnknownTypeEvenForNull(t *testing.T) {
	t.Parallel()
	_, err := queryparams.Bind(dialect.NewRegistry().MustGet(dialect.Trino), "SELECT :a", []queryparams.Param{{Name: "a", Type: "uuid"}})
	if err == nil {
		t.Fatal("an unknown type with NULL was accepted")
	}
}
