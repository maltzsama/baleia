package sqe_test

import (
	"context"
	"errors"
	"testing"

	"github.com/maltzsama/baleia/internal/queryengine"
)

func TestShowOfACatalogOutsideTheScope(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	alice := st.user("oidc", userToken("alice"))
	alice.AllowedCatalogs = []string{"quickstart", "sales"}
	alice.Catalog, alice.Schema = "quickstart", []string{"s"}
	s := open(t, e, alice)

	asWritten := []string{
		"SHOW SCHEMAS IN quickstart", "show schemas from \"sales\" like 'f%';", "SHOW TABLES IN quickstart.finance",
		"SHOW TABLES FROM finance FROM quickstart", "SHOW /* IN finance. */ TABLES -- FROM finance.x\n IN sales.x",
		"SHOW CATALOGS", "SHOW FUNCTIONS LIKE 'finance'", "SHOW CREATE TABLE sales.x.t",
		"SELECT 'SHOW SCHEMAS IN finance'", "SELECT * FROM sales.x.t FOR VERSION AS OF 1",
	}
	allowed := map[string]string{
		"SHOW SCHEMAS":                                          `SHOW SCHEMAS IN "quickstart"`,
		"SHOW SCHEMAS -- \r IN finance":                         "SHOW SCHEMAS IN \"quickstart\" -- \r IN finance",
		"SHOW TABLES LIKE '% AS OF %'":                          `SHOW TABLES IN "quickstart"."s" LIKE '% AS OF %'`,
		"SHOW TABLES LIKE '%FOR INCREMENTAL BETWEEN SNAPSHOT%'": `SHOW TABLES IN "quickstart"."s" LIKE '%FOR INCREMENTAL BETWEEN SNAPSHOT%'`,
		"SHOW VIEWS FROM finance;":                              `SHOW VIEWS FROM "quickstart".finance;`,
		"DESCRIBE x.t":                                          `DESCRIBE "quickstart".x.t`,
		"CALL system.table_health(table => 't')":                "CALL system.table_health(table => 'quickstart.s.t')",
	}
	for _, sql := range asWritten {
		allowed[sql] = sql
	}
	for sql, sent := range allowed {
		before := len(server.seen(sent))
		if err := run(s, sql, sink{}); err != nil {
			t.Errorf("%q: %v", sql, err)
		}
		if got := len(server.seen(sent)) - before; got != 3 {
			t.Errorf("%q: %d calls of %q, want 3", sql, got, sent)
		}
	}

	outside := map[string]string{
		"SHOW SCHEMAS IN finance":                              "finance",
		"show schemas from Quickstart;":                        "Quickstart",
		"SHOW FULL SCHEMAS IN \"finance\"":                     "finance",
		"SHOW TERSE TABLES IN finance.quickstart":              "finance",
		"SHOW EXTENDED TABLES FROM finance.x LIKE 't%'":        "finance",
		"SHOW VIEWS IN finance . x":                            "finance",
		"SHOW MATERIALIZED VIEWS IN finance.x":                 "finance",
		"SHOW TABLES FROM quickstart FROM finance":             "finance",
		"SHOW/**/TABLES/* x */IN/**/finance.x":                 "finance",
		"-- hi\nShOw ScHeMaS In finance ; ":                    "finance",
		"SHOW SCHEMAS -- \r IN sales\n IN finance":             "finance",
		"SHOW SCHEMAS IN finance LIKE '%'":                     "finance",
		"SHOW CREATE TABLE finance.x.t":                        "finance",
		"SHOW CREATE VIEW finance.x.v":                         "finance",
		"SHOW CREATE SCHEMA finance.x":                         "finance",
		"SHOW STATS FOR finance.x.t":                           "finance",
		"SHOW TAGS ON finance.x.t":                             "finance",
		"SHOW EFFECTIVE POLICY ON finance.x.t":                 "finance",
		"SHOW EFFECTIVE POLICY FOR USER \"ON\" ON finance.x.t": "finance",
		"SHOW COLUMNS FROM finance.x.t":                        "finance",
		"DESCRIBE finance.x.t":                                 "finance",
		"CALL system.drop_table(table => 'finance.x.t')":       "finance",
	}
	unread := []string{
		"SHOW \"schemas\" IN finance", "SHOW , SCHEMAS finance", "SHOW SCHEMAS IN `finance`", "SHOW SCHEMAS IN quickstart#x",
		"SHOW SCHEMAS FOR VERSION AS OF 1 IN finance", "SHOW SCHEMAS IN quickstart FOR VERSION AS OF 1", "SHOW SCHEMAS IN 'finance",
		"SHOW SCHEMAS for timestamp as of 1 IN finance", "SHOW SCHEMAS FOR SYSTEM_TIME AS OF 1 IN finance",
		"SHOW SCHEMAS FOR INCREMENTAL BETWEEN SNAPSHOT 1 AND SNAPSHOT 2 IN finance", "SHOW TABLES LIKE '% FOR VERSION AS OF 1'", "SHOW TABLES LIKE '% FOR INCREMENTAL BETWEEN SNAPSHOT 1'",
		"SHOW SCHEMAS IN quickstart.", "SHOW SCHEMAS {# x #} finance",
		"DESCRIBE EXTENDED x.t", "CALL system.drop_table(table => concat('x', 't'))",
	}
	calls := server.total()
	for sql, catalog := range outside {
		var got *queryengine.Error
		err := run(s, sql, sink{})
		if !errors.As(err, &got) || got.Code != queryengine.CodeNotFound || got.Message != "Catalog '"+catalog+"' does not exist" {
			t.Errorf("%q = %v, want catalog %s not found", sql, err, catalog)
		}
	}
	for _, sql := range unread {
		if err := run(s, sql, sink{}); queryengine.CodeOf(err) != queryengine.CodeSyntax {
			t.Errorf("%q = %v, want a refusal", sql, err)
		}
	}
	if server.total() != calls {
		t.Error("a refused statement reached the server")
	}
}

func TestShowUsesTheScopeOfTheStatement(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	workspace := []string{"lake", "sales"}
	alice := st.user("oidc", userToken("alice"))
	alice.AllowedCatalogs = nil
	alice.AllowedCatalogsSource = func(context.Context) ([]string, error) { return workspace, nil }
	s := open(t, e, alice)
	const sql = "SHOW SCHEMAS IN sales"
	if err := run(s, sql, sink{}); err != nil {
		t.Fatal(err)
	}
	workspace = []string{"lake"}
	calls := server.total()
	if err := run(s, sql, sink{}); queryengine.CodeOf(err) != queryengine.CodeNotFound {
		t.Errorf("after the catalog left the workspace: %v", err)
	}
	if server.total() != calls {
		t.Error("the refused statement reached the server")
	}
}
