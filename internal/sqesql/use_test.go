package sqesql_test

import (
	"testing"

	"github.com/maltzsama/baleia/internal/sqesql"
)

func TestSwitchIsReadAsSQEDoes(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]struct {
		form            string
		catalog, schema string
	}{
		`USE s`:                             {"USE", "", "s"},
		`use Lake.Sales`:                    {"USE", "Lake", "Sales"},
		`USE "Lake" . "Sales Q1"`:           {"USE", "Lake", "Sales Q1"},
		`USE "a""b"`:                        {"USE", "", `a"b`},
		`USE"s";`:                           {"USE", "", "s"},
		"  /* é */ -- x\n USE\n\t é_1$ ;; ": {"USE", "", "é_1$"},
		`USE catalog`:                       {"USE", "", "catalog"},
		`USE catalog;`:                      {"USE", "", "catalog"},
		`USE catalog.s`:                     {"USE", "catalog", "s"},
		`USE "CATALOG" . s`:                 {"USE", "CATALOG", "s"},
		`USE schema`:                        {"USE", "", "schema"},
		`USE CATALOG Sales`:                 {"SET CATALOG", "Sales", ""},
		`use catalog "My Cat";`:             {"SET CATALOG", "My Cat", ""},
		`SET CATALOG sales`:                 {"SET CATALOG", "sales", ""},
		"USE \"a\rb\"":                      {"USE", "", "a\rb"},
		"set /* x */ Catalog\r\n\"é\" ;":    {"SET CATALOG", "é", ""},
	} {
		a := sqesql.Analyze(sql)
		if a.Form != want.form || a.Write || !a.Complete || a.Switch == nil || *a.Switch != (sqesql.Switch{Catalog: want.catalog, Schema: want.schema}) {
			t.Errorf("%q: %+v %+v, want %+v", sql, a, a.Switch, want)
		}
	}
}

func TestSwitchThatCannotBeRead(t *testing.T) {
	t.Parallel()
	for sql, form := range map[string]string{
		`USE`: "USE", `USE a.b.c`: "USE", `USE a.`: "USE", `USE .b`: "USE", `USE a b`: "USE",
		`USE SCHEMA s`: "USE", `USE DATABASE s`: "USE", `USE 's'`: "USE", "USE `s`": "USE",
		`USE [s]`: "USE", `USE ""`: "USE", `USE "a.b"`: "USE", `USE l."a.b"`: "USE",
		`USE 1a`: "USE", `USE a-b`: "USE", `USE ROLE r x`: "USE",
		`USE CATALOG a.b`: "SET CATALOG", `USE CATALOG a b`: "SET CATALOG",
		`SET CATALOG`: "SET CATALOG", `SET CATALOG a.b`: "SET CATALOG", `SET CATALOG 'a'`: "SET CATALOG",
		`SET CATALOG = a`: "SET CATALOG", `SET CATALOG a = 1`: "SET CATALOG",
		// SQE gets neither inside another statement.
		`EXPLAIN USE s`: "EXPLAIN", `EXPLAIN ANALYZE USE l.s`: "EXPLAIN", `EXPLAIN SET CATALOG l`: "EXPLAIN",
		`EXPLAIN VERBOSE USE CATALOG l`: "EXPLAIN", `EXPLAIN FULL USE a.b.c`: "EXPLAIN",
		`USE s; SELECT 1`: "",
	} {
		if a := sqesql.Analyze(sql); a.Form != form || a.Complete || a.Switch != nil {
			t.Errorf("%q: %+v, want an unreadable %q", sql, a, form)
		}
	}
	// Other SET forms stay SQE's.
	for _, sql := range []string{`SET SESSION catalog = 'a'`, `SET x = 1`, `RESET CATALOG`} {
		if a := sqesql.Analyze(sql); a.Form != "SET" || a.Switch != nil {
			t.Errorf("%q: %+v, want a plain SET", sql, a)
		}
	}
}
