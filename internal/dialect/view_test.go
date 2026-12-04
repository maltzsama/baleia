package dialect

import (
	"errors"
	"strings"
	"testing"
)

func TestCreateView(t *testing.T) {
	t.Parallel()
	tests := []struct {
		dialect, object, query string
		replace                bool
		want                   string
	}{
		{Trino, `"lake"."sales"."v"`, "SELECT 1;", false, "CREATE VIEW \"lake\".\"sales\".\"v\" SECURITY INVOKER AS\nSELECT 1"},
		{Trino, `"lake"."sales"."v"`, "WITH a AS (SELECT 1 x) SELECT x FROM a", true, "CREATE OR REPLACE VIEW \"lake\".\"sales\".\"v\" SECURITY INVOKER AS\nWITH a AS (SELECT 1 x) SELECT x FROM a"},
		{PostgreSQL, `"public"."v"`, "SELECT 1 UNION ALL SELECT 2", false, "CREATE VIEW \"public\".\"v\" AS\nSELECT 1 UNION ALL SELECT 2"},
		{PostgreSQL, `"public"."v"`, "(SELECT 1)", true, "CREATE OR REPLACE VIEW \"public\".\"v\" AS\n(SELECT 1)"},
		{MySQL, "`db`.`v`", "SELECT 1", true, "CREATE OR REPLACE VIEW `db`.`v` AS\nSELECT 1"},
		{MariaDB, "`db`.`v`", "SELECT 1", false, "CREATE VIEW `db`.`v` AS\nSELECT 1"},
		{TSQL, "[dbo].[v]", "SELECT 1", true, "CREATE OR ALTER VIEW [dbo].[v] AS\nSELECT 1"},
		{Oracle, `"S"."V"`, "SELECT 1 FROM dual", true, "CREATE OR REPLACE VIEW \"S\".\"V\" AS\nSELECT 1 FROM dual"},
		{SQLite, `"v"`, "SELECT 1", false, "CREATE VIEW \"v\" AS\nSELECT 1"},
		{ClickHouse, "`db`.`v`", "SELECT 1", false, "CREATE VIEW `db`.`v` AS\nSELECT 1"},
	}
	for _, tt := range tests {
		t.Run(tt.dialect+"/"+strings.ReplaceAll(tt.want[:14], " ", "_"), func(t *testing.T) {
			t.Parallel()
			got, err := testRegistry.MustGet(tt.dialect).CreateView(tt.object, tt.query, tt.replace)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCreateView_refuses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, dialect, query string
		replace              bool
		want                 error
	}{
		{"a script", Trino, "SELECT 1; DROP TABLE t", false, ErrInvalid},
		{"two queries", PostgreSQL, "SELECT 1; SELECT 2", false, ErrInvalid},
		{"nothing", Trino, "  ;  ", false, ErrInvalid},
		{"a delete", Trino, "DELETE FROM t", false, ErrInvalid},
		{"an insert", MySQL, "INSERT INTO t VALUES (1)", false, ErrInvalid},
		{"a drop", Trino, "DROP VIEW v", false, ErrInvalid},
		{"a script where there are no views", FlightSQL, "SELECT 1; SELECT 2", false, ErrInvalid},
		{"a script where nothing replaces", SQLite, "SELECT 1; SELECT 2", true, ErrInvalid},
		{"no views at all", FlightSQL, "SELECT 1", false, ErrUnsupported},
		{"no replace", SQLite, "SELECT 1", true, ErrUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := testRegistry.MustGet(tt.dialect).CreateView(`"v"`, tt.query, tt.replace)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
	if _, err := testRegistry.MustGet(Trino).CreateView(" ", "SELECT 1", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty name: %v", err)
	}
}

// A name is quoted by the dialect before it reaches CreateView, so a hostile
// name can never end the identifier: the statement keeps one object.
func TestCreateView_quotedNameStaysOneIdentifier(t *testing.T) {
	t.Parallel()
	d := testRegistry.MustGet(Trino)
	object, err := d.Qualify("lake", []string{"sales"}, `v" AS SELECT 1; DROP TABLE t; --`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.CreateView(object, "SELECT 1", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, `CREATE VIEW "lake"."sales"."v"" AS SELECT 1; DROP TABLE t; --" SECURITY INVOKER AS`) {
		t.Fatalf("got %q", got)
	}
}
