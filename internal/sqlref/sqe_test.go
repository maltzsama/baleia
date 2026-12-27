package sqlref

import (
	"fmt"
	"testing"

	"github.com/maltzsama/baleia/internal/dialect"
)

func TestExtractResolved_sqeTables(t *testing.T) {
	t.Parallel()
	d := dialect.NewRegistry().MustGet(dialect.SQE)
	for sql, want := range map[string]string{
		`CALL system.rewrite_data_files(table => 'Ns.T')`:                           "[{[Ns T] T write}]",
		`ANALYZE TABLE C.S.T`:                                                       "[{[C S T] T write}]",
		`SHOW CREATE TABLE S.T`:                                                     "[{[S T] T read}]",
		`TRUNCATE TABLE T`:                                                          "[{[def T] T write}]",
		`DELETE FROM T WHERE a IN (SELECT a FROM U)`:                                "[{[def T] T write} {[def u] u read}]",
		`SELECT * FROM "T$history" AS h`:                                            "[{[def T] h read}]",
		`SELECT a FROM table_snapshots('S', 'T', 'C')`:                              "[{[C S T] T read}]",
		`SELECT f.a FROM table_snapshots('s', 't') AS f`:                            "[{[s t] f read}]",
		`SELECT * FROM table_files('s', 't') "F" JOIN table_refs('s', 'u') ON true`: "[{[s t] F read} {[s u] u read}]",
		"SELECT 1 -- \r, x\n FROM \"a\r\"\"b\"":                                     "[{[def a\r\"b] a\r\"b read}]",
		"CALL system.drop_table(table => 's.a\rb')":                                 "[{[s a\rb] a\rb write}]",
		`SELECT * FROM a JOIN read_csv('x') ON true JOIN b ON true`:                 "[{[def a] a read} {[def b] b read}]",
		`INSERT INTO a SELECT * FROM b`:                                             "[{[def a] a write} {[def b] b read}]",
		`CREATE SCHEMA c.s`:                                                         "[]",
		`GRANT SELECT ON sales TO ROLE r`:                                           "[]",
	} {
		if got := fmt.Sprint(ExtractResolved(d, "def", sql).Tables); got != want {
			t.Errorf("%q: %s, want %s", sql, got, want)
		}
	}
	if columns := ExtractResolved(d, "def", `SELECT c FROM s."cost$eur"`).Columns; len(columns) != 1 || columns[0].Table != "s.cost$eur" && columns[0].Table != "cost$eur" {
		t.Errorf("columns of cost$eur = %+v", columns)
	}
	for _, column := range ExtractResolved(d, "def", `SELECT snapshot_id FROM s."t$snapshots"`).Columns {
		if column.Table != "" {
			t.Errorf("column of a metadata table: %+v", column)
		}
	}
}
