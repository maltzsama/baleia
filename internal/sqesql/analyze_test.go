package sqesql_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/sqesql"
)

// describe writes an analysis as "FORM read|write[?]: [w]object parts ...". It
// slices every part back from sql, so a wrong range shows.
func describe(tb testing.TB, sql string) string {
	tb.Helper()
	a := sqesql.Analyze(sql)
	out := a.Form + " read"
	if a.Write {
		out = a.Form + " write"
	}
	if !a.Complete {
		out += "?"
	}
	for _, n := range a.Names {
		var parts []string
		for _, p := range n.Parts {
			if p.Start < 0 || p.End > len(sql) || p.Start > p.End {
				tb.Fatalf("%q: range %d:%d outside the text", sql, p.Start, p.End)
			}
			parts = append(parts, sql[p.Start:p.End])
			if raw := strings.Trim(sql[p.Start:p.End], `"`); raw != p.Value && raw != p.Value+"$"+n.Metadata {
				tb.Errorf("%q: %q does not spell %q", sql, sql[p.Start:p.End], p.Value)
			}
		}
		mark := map[sqesql.Object]string{sqesql.Catalog: "catalog ", sqesql.Schema: "schema ", sqesql.Table: ""}[n.Object]
		if n.Write {
			mark = "+" + mark
		}
		out += " | " + mark + strings.Join(parts, " . ")
	}
	return out
}

func TestAnalyze(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]string{
		// Queries: a string or a comment never yields a table.
		`SELECT 'é FROM x.y' /* FROM z */, t.a FROM t AS t -- FROM w`: `QUERY read | t`,
		`SELECT 'é€' FROM Cat."Sch".t JOIN s.u ON 1`:                  `QUERY read | Cat . "Sch" . t | s . u`,
		`SELECT * FROM a.b.c.d`:                                       `QUERY read | a . b . c . d`,
		`CREATE TABLE t (a INT) TBLPROPERTIES ('x'='from')`:           `CREATE TABLE write | +t`,
		`CREATE TABLE t (a INT) LOCATION 's3://b' SORTED BY (a)`:      `CREATE TABLE write | +t`,
		`CREATE TABLE t (a INT) TBLPROPERTIES ('x'='y') AS SELECT 1`:  `CREATE TABLE write? | +t`,
		`CREATE TABLE t (a INT) LOCATION 's'; DROP TABLE u`:           ` write?`,
		`CREATE TABLE t LOCATION 's'`:                                 `CREATE TABLE write? | +t`,
		`CREATE TABLE t (a INT) LOCATION 's' AS TABLE u`:              `CREATE TABLE write? | +t`,
		`SELECT * FROM .a`: `QUERY read?`,
		`WITH x AS (SELECT * FROM y) SELECT * FROM x, s.x`:              `QUERY read | y | s . x`,
		`WITH x AS (SELECT * FROM x) SELECT * FROM x`:                   `QUERY read | x`,
		`WITH a AS (SELECT 1), b AS (SELECT * FROM a) SELECT * FROM b`:  `QUERY read`,
		`SELECT EXTRACT(year FROM d) FROM t WHERE a IS DISTINCT FROM b`: `QUERY read | t`,
		`(SELECT * FROM a) UNION SELECT * FROM (SELECT * FROM b) q`:     `QUERY read | a | b`,
		`SELECT * FROM generate_series(1, 2)`:                           `QUERY read`,
		`SELECT * FROM read_csv('s3://x')`:                              `QUERY read?`,
		`SELECT * FROM 'data.csv'`:                                      `QUERY read?`,
		// Time travel and metadata tables.
		`SELECT * FROM s.t FOR VERSION AS OF 'dev'`:         `QUERY read | s . t`,
		`SELECT * FROM c.s."t$snapshots"`:                   `QUERY read | c . s . "t$snapshots"`,
		`SELECT * FROM s.t$history`:                         `QUERY read | s . t$history`,
		`SELECT * FROM table_snapshots('s', 't')`:           `QUERY read | s . t`,
		`SELECT * FROM table_files('s', 't', 'c') f`:        `QUERY read | c . s . t`,
		`SELECT * FROM table_refs(concat('s'), 't')`:        `QUERY read?`,
		`WITH "T" AS (SELECT 1) SELECT * FROM "t"`:          `QUERY read | "t"`,
		"WITH \"a b\" AS (SELECT 1) SELECT * FROM \"a\rb\"": "QUERY read | \"a\rb\"",
		`WITH T AS (SELECT 1) SELECT * FROM t, "t"`:         `QUERY read`,
		`SELECT "cost$eur" FROM s."cost$eur"`:               `QUERY read | s . "cost$eur"`,
		// DML.
		`INSERT INTO c.s.t (a) SELECT * FROM u`:                 `INSERT write | +c . s . t | u`,
		`UPDATE t SET a = (SELECT max(a) FROM s.u)`:             `UPDATE write | +t | s . u`,
		`DELETE FROM "T" WHERE a IN (SELECT a FROM u)`:          `DELETE write | +"T" | u`,
		`MERGE INTO a USING s.b ON 1 WHEN MATCHED THEN DELETE`:  `MERGE write | +a | s . b`,
		`SELECT * INTO n FROM t`:                                `QUERY write | +n | t`,
		`WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d`: `QUERY write | +t`,
		// DDL.
		`CREATE TABLE IF NOT EXISTS c.s.t (a INT)`:          `CREATE TABLE write | +c . s . t`,
		`CREATE OR REPLACE TABLE s.t AS SELECT * FROM s.u`:  `CREATE TABLE write | +s . t | s . u`,
		`CREATE VIEW v AS SELECT * FROM v2`:                 `CREATE VIEW write | +v | v2`,
		`CREATE SCHEMA c.s`:                                 `CREATE SCHEMA write | +schema c . s`,
		`DROP TABLE IF EXISTS a, "b".c`:                     `DROP TABLE write | +a | +"b" . c`,
		`DROP VIEW v`:                                       `DROP VIEW write | +v`,
		`DROP SCHEMA c.s CASCADE`:                           `DROP SCHEMA write | +schema c . s`,
		`TRUNCATE TABLE c.s.t`:                              `TRUNCATE write | +c . s . t`,
		`ALTER TABLE s.t SET TBLPROPERTIES ('a.b' = 'x.y')`: `ALTER TABLE write | +s . t`,
		`ALTER TABLE IF EXISTS t RENAME TO s.u`:             `ALTER TABLE write | +t | +s . u`,
		`ALTER TABLE t CREATE BRANCH dev`:                   `ALTER TABLE write | +t`,
		`ALTER TABLE t EXECUTE optimize`:                    `ALTER TABLE write | +t`,
		`ALTER SCHEMA c.s SET TAGS ('a')`:                   `ALTER SCHEMA write | +schema c . s`,
		`ALTER VIEW v RENAME TO w`:                          ` write?`,
		`ANALYZE TABLE c.s.t WITH (columns = ARRAY['a'])`:   `ANALYZE write | +c . s . t`,
		`ANALYZE "t"`:                                       `ANALYZE write | +"t"`,
		`COMMENT ON TABLE c.s.t IS 'FROM x'`:                `COMMENT write | +c . s . t`,
		`COMMENT ON COLUMN s.t.col IS NULL`:                 `COMMENT write | +s . t`,
		`COMMENT ON SCHEMA s IS 'x'`:                        `COMMENT write?`,
		`GRANT SELECT ON sales TO ROLE analyst`:             `GRANT write?`,
		`REVOKE SELECT ON sales FROM ROLE analyst`:          `REVOKE write?`,
		// EXPLAIN, DESCRIBE, SHOW.
		`EXPLAIN SELECT 'é' FROM s.t`:                `EXPLAIN read | s . t`,
		`EXPLAIN ANALYZE /* é */ SELECT * FROM s.t`:  `EXPLAIN read | s . t`,
		`EXPLAIN ANALYZE DELETE FROM t`:              `EXPLAIN write | +t`,
		`EXPLAIN (FORMAT json) SELECT 1`:             `EXPLAIN write?`,
		`EXPLAIN EXPLAIN SELECT 1`:                   ` write?`,
		`DESCRIBE c.s.t`:                             `DESCRIBE read | c . s . t`,
		`DESC OUTPUT p`:                              `DESCRIBE read`,
		`SHOW CATALOGS`:                              `SHOW read`,
		`SHOW SCHEMAS IN c`:                          `SHOW read | catalog c`,
		`SHOW TABLES IN c.s LIKE 'a.b'`:              `SHOW read | schema c . s`,
		`SHOW VIEWS FROM s FROM c`:                   `SHOW read | schema c . s`,
		`SHOW CREATE TABLE "C".s.t`:                  `SHOW read | "C" . s . t`,
		`SHOW CREATE SCHEMA c.s`:                     `SHOW CREATE SCHEMA read | schema c . s`,
		`SHOW STATS FOR s.t`:                         `SHOW read | s . t`,
		`SHOW EFFECTIVE POLICY FOR USER "ON" ON s.t`: `SHOW read | s . t`,
		`SHOW EFFECTIVE GRANTS FOR USER "a"`:         `SHOW read`,
		`SHOW GRANTS ON c.s.t`:                       `SHOW read | catalog c`,
		`SHOW ROLE GRANTS`:                           `SHOW read`,
		`SHOW TABLES IN schema`:                      `SHOW read?`,
		`SHOW CREATE TABLE t EXTENDED`:               `SHOW read?`,
		`DESCRIBE EXTENDED s.t`:                      `DESCRIBE read?`,
		`DESCRIBE SELECT * FROM s.t`:                 `EXPLAIN read | s . t`,
		`SHOW COLUMNS FROM s.t`:                      `SHOW read | s . t`,
		`SHOW PARTITIONS t`:                          `SHOW read | t`,
		`SHOW TABLES IN 'c.s'`:                       `SHOW read?`,
		`SHOW NONSENSE t`:                            ` write?`,
		// CALL.
		`CALL system.rewrite_data_files(table => 'ns.t')`:                              `CALL write | +ns . t`,
		`CALL c.system.expire_snapshots(table => 'c . ns . t', retain_last => 3)`:      `CALL write | +catalog c | +c . ns . t`,
		`CALL system.table_health(table => 't')`:                                       `CALL read | t`,
		`CALL system.suggest_bloom_filter_columns(TABLE => 'ns.t')`:                    `CALL read | ns . t`,
		`CALL system.rollback_to_snapshot('ns', 't', -5)`:                              `CALL write | +ns . t`,
		`CALL system.rollback_to_snapshot('c.ns', 't', 5)`:                             `CALL write | +c . ns . t`,
		`CALL sqe.system.reproject_column_tags(namespace => 'ns')`:                     `CALL write | +schema ns`,
		`CALL system.refresh_catalog_cache`:                                            `CALL read`,
		`CALL system.remove_orphan_files(table => 'ns.t')`:                             `CALL write | +ns . t`,
		`CALL system.remove_orphan_files(table => 'ns.t', dry_run => true)`:            `CALL read | ns . t`,
		`CALL system.purge_orphan_locations(namespace => 'ns')`:                        `CALL read | schema ns`,
		`CALL system.purge_orphan_locations(namespace => 'ns', dry_run => false)`:      `CALL write | +schema ns`,
		`CALL system.reproject_column_tags(catalog => 'c')`:                            `CALL write | +catalog c`,
		`CALL system.register_table(table => 'ns.t', metadata_location => 's3://a.b')`: `CALL write | +ns . t`,
		`CALL system.refresh_catalog_cache()`:                                          `CALL read`,
		`CALL system.drop_table(table => concat('a', 'b'))`:                            `CALL write?`,
		`CALL system.drop_table(purge => true)`:                                        `CALL write?`,
		`CALL system.invented(table => 'ns.t')`:                                        ` write?`,
		`CALL other.table_health(table => 'ns.t')`:                                     ` write?`,
		// Session, catalog management and unknown forms.
		`USE c.s`:                   `USE read`,
		`SET a = 1`:                 `SET write`,
		`CREATE CATALOG x`:          `CREATE CATALOG write | +catalog x`,
		`DROP CATALOG x`:            `DROP CATALOG write | +catalog x`,
		`CREATE SECRET s (TYPE s3)`: `CREATE SECRET write?`,
		`ATTACH 'x' AS y`:           `ATTACH write?`,
		`VACUUM t`:                  ` write?`,
		`SELECT 1; DROP TABLE t`:    ` write?`,
		`SELECT 'open`:              ` write?`,
	} {
		if got := describe(t, sql); got != want {
			t.Errorf("%q:\n got %s\nwant %s", sql, got, want)
		}
	}
}

// Where "IN name" goes in a SHOW that names nowhere.
func TestListedOffsets(t *testing.T) {
	t.Parallel()
	for marked, listed := range map[string]sqesql.Object{
		`SHOW SCHEMAS|`:                        sqesql.Catalog,
		`SHOW TERSE SCHEMAS HISTORY| LIKE 'é'`: sqesql.Catalog,
		`SHOW TABLES|;`:                        sqesql.Schema,
		"SHOW /* é */ TABLES|\r\n-- IN x":      sqesql.Schema,
		`SHOW VIEWS| STARTS WITH 'a'`:          sqesql.Schema,
		`SHOW MATERIALIZED VIEWS| LIMIT 1`:     sqesql.Schema,
		`SHOW TABLES IN s|`:                    0,
		`EXPLAIN SHOW TABLES|`:                 0,
	} {
		sql := strings.Replace(marked, "|", "", 1)
		a := sqesql.Analyze(sql)
		if a.Listed != listed || listed != 0 && a.At != strings.Index(marked, "|") {
			t.Errorf("%q: listed %d at %d", sql, a.Listed, a.At)
		}
	}
}

func TestMetadataAndArgumentNames(t *testing.T) {
	t.Parallel()
	n := sqesql.Analyze(`SELECT * FROM s."T$Snapshots"`).Names[0]
	if n.Metadata != "snapshots" || n.Parts[1].Value != "T" || n.Argument {
		t.Errorf("metadata table: %+v", n)
	}
	n = sqesql.Analyze(`SELECT * FROM table_history('a.b', 't')`).Names[0]
	if n.Metadata != "history" || n.Parts[0].Value != "a.b" || !n.Argument {
		t.Errorf("table function: %+v", n)
	}
}

// Of the statements the parser keeps opaque, only these may read.
func TestOpaqueCorpus(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../dialect/testdata/sqe/opaque.sql")
	if err != nil {
		t.Fatal(err)
	}
	var reads []string
	for line := range strings.Lines(string(b)) {
		if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		a := sqesql.Analyze(line)
		if a.Form == "" {
			t.Errorf("not analysed: %s", line)
		}
		if !a.Write {
			reads = append(reads, strings.Fields(line)[0])
		}
	}
	if got := fmt.Sprint(reads); got != "[EXPLAIN EXPLAIN SHOW SHOW]" {
		t.Errorf("reads: %s", got)
	}
}

// What the parser reads whole, the analysis names whole.
func TestAcceptedCorpusIsComplete(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../dialect/testdata/sqe/accepted.sql")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		if a := sqesql.Analyze(line); !a.Complete {
			t.Errorf("incomplete: %s: %+v", line, a)
		}
	}
}

func FuzzAnalyze(f *testing.F) {
	for _, file := range []string{"accepted", "opaque", "rejected", "fallback"} {
		b, err := os.ReadFile("../dialect/testdata/sqe/" + file + ".sql")
		if err != nil {
			f.Fatal(err)
		}
		for line := range strings.Lines(string(b)) {
			f.Add(line)
		}
	}
	f.Add(`CALL system.rollback_to_snapshot('é', 't', 1)`)
	f.Add(`EXPLAIN SHOW EFFECTIVE`)
	// Not UTF-8: offsets into it must still be inside.
	f.Add("CALL system.drop_table(table => '\xff\xff')")
	f.Fuzz(func(t *testing.T, sql string) {
		a := sqesql.Analyze(sql)
		if a.Listed != 0 && (a.At <= 0 || a.At > len(sql)) {
			t.Fatalf("%q: offset %d outside the text", sql, a.At)
		}
		for _, n := range a.Names {
			if len(n.Parts) == 0 {
				t.Fatalf("%q: a name without parts", sql)
			}
			for _, p := range n.Parts {
				if p.Start < 0 || p.End > len(sql) || p.Start > p.End {
					t.Fatalf("%q: range %d:%d outside the text", sql, p.Start, p.End)
				}
			}
		}
	})
}
