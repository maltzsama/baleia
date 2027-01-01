//go:build sqee2e

package sqe_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// The rows that tell the two catalogs apart. No refusal may show vaultRow.
const (
	lakeRow  = "lake-row"
	vaultRow = "vault-secret-row"
)

// on runs on one catalog of an engine, in the schema of the tests.
func on(catalogID, engineID string) map[string]string {
	return map[string]string{"catalog_id": catalogID, "engine_id": engineID, "schema": "e2e"}
}

// seed makes a table of one name in both catalogs, with other rows in each.
func (s stack) seed(t *testing.T, engineID string) {
	t.Helper()
	for catalog, row := range map[string]string{s.catalog: lakeRow, s.vault: vaultRow} {
		s.user.run(s.both, "CREATE SCHEMA IF NOT EXISTS e2e", map[string]string{"catalog_id": catalog, "engine_id": engineID})
		s.user.run(s.both, "CREATE TABLE IF NOT EXISTS marker AS SELECT '"+row+"' AS side", on(catalog, engineID))
	}
}

// refused runs sql, which must fail with this error code and show no row of vault.
func (c *client) refused(code, workspaceID, sql string, target map[string]string) {
	c.t.Helper()
	got, said := c.outcome(workspaceID, sql, target)
	if got != code {
		c.t.Errorf("%q: error code %q, want %q: %s", sql, got, code, said)
	}
	if strings.Contains(said, vaultRow) {
		c.t.Errorf("%q shows a row of vault: %s", sql, said)
	}
}

// reads runs sql, which must answer with a row holding want.
func (c *client) reads(want, workspaceID, sql string, target map[string]string) {
	c.t.Helper()
	if code, said := c.outcome(workspaceID, sql, target); code != "" || !strings.Contains(said, want) {
		c.t.Errorf("%q: %q %s, want a row with %q", sql, code, said, want)
	}
}

// view makes a view of lake, as alice, and drops it when the test ends.
func (s stack) view(t *testing.T, engineID, name, query string) {
	t.Helper()
	tab := on(s.catalog, engineID)
	s.user.run(s.both, "CREATE OR REPLACE VIEW "+name+" AS "+query, tab)
	t.Cleanup(func() {
		if code, said := s.user.outcome(s.both, "DROP VIEW IF EXISTS "+name, tab); code != "" {
			t.Errorf("drop the view %s: %s %s", name, code, said)
		}
	})
}

// checkPolaris: in one workspace with both catalogs, Polaris lets bob read
// lake and nothing else.
func checkPolaris(t *testing.T, s stack, engineID string) {
	t.Helper()
	lakeTab, vaultTab := on(s.catalog, engineID), on(s.vault, engineID)
	s.view(t, engineID, "peek_vault", "SELECT side FROM vault.e2e.marker")

	var readiness struct{ State, Code string }
	s.bob.do(http.MethodGet, "/engines/"+engineID+"/readiness", nil, &readiness)
	if readiness.State != "ready" {
		t.Errorf("SQE is %s %s for bob, want ready", readiness.State, readiness.Code)
	}
	s.bob.reads(lakeRow, s.both, "SELECT side FROM marker", lakeTab)
	s.bob.reads(`"c":`+rowCount, s.both, "SELECT count(*) AS c FROM numbers", lakeTab)
	s.bob.refused("permission_denied", s.both, "INSERT INTO marker VALUES ('bob')", lakeTab)
	s.bob.refused("permission_denied", s.both, "CREATE TABLE bobs AS SELECT 1 AS n", lakeTab)
	if rows := s.user.query(s.both, "SELECT side FROM marker", lakeTab); fmt.Sprint(rows) != "[map[side:"+lakeRow+"]]" {
		t.Errorf("lake.e2e.marker after bob's INSERT = %v", rows)
	}

	for _, sql := range []string{
		"SELECT * FROM vault.e2e.marker",
		"SELECT * FROM peek_vault",
	} {
		s.bob.refused("not_found", s.both, sql, lakeTab)
	}
	s.bob.refused("not_found", s.both, "SELECT * FROM marker", vaultTab)
	s.bob.refused("permission_denied", s.both, "INSERT INTO vault.e2e.marker VALUES ('bob')", lakeTab)
	// SQE gives this refusal of Polaris no code of its own.
	s.bob.refused("internal", s.both, "SELECT * FROM table_files('e2e', 'marker', 'vault')", lakeTab)
	// A listing may answer, with nothing in it.
	for _, sql := range []string{
		"DESCRIBE vault.e2e.marker",
		"SHOW SCHEMAS FROM vault",
		"SHOW TABLES FROM vault.e2e",
		"SELECT table_name FROM vault.information_schema.tables WHERE table_schema = 'e2e'",
	} {
		if code, said := s.bob.outcome(s.both, sql, lakeTab); code == "" && said != "" {
			t.Errorf("%q shows bob something of vault: %s", sql, said)
		}
	}
}

// checkScope: alice may use vault in Polaris, but a workspace granted lake only
// does not reach it.
func checkScope(t *testing.T, s stack, engineID string) {
	t.Helper()
	lakeTab := on(s.catalog, engineID)
	for _, sql := range []string{
		"DROP TABLE IF EXISTS sink",
		"DROP TABLE IF EXISTS stolen",
		"CREATE TABLE sink (side VARCHAR)",
	} {
		s.user.run(s.both, sql, lakeTab)
	}
	// A view of lake over vault: its name gives Baleia nothing to refuse, so
	// SQE's scope alone keeps it shut.
	s.view(t, engineID, "peek", "SELECT side FROM vault.e2e.marker")

	reading := []string{
		"SELECT side FROM vault.e2e.marker",
		"WITH v AS (SELECT side FROM vault.e2e.marker) SELECT side FROM v",
		"SELECT (SELECT max(side) FROM vault.e2e.marker) AS side",
		"SELECT side FROM (SELECT side FROM vault.e2e.marker) AS q",
		"SELECT side FROM peek",
	}
	naming := []string{
		"SHOW TABLES FROM vault.e2e",
		"DESCRIBE vault.e2e.marker",
		"SELECT * FROM table_snapshots('e2e', 'marker', 'vault')",
		"CALL vault.system.table_health(table => 'e2e.marker')",
		"CALL system.table_health(table => 'vault.e2e.marker')",
		"USE vault.e2e",
		"SET CATALOG vault",
	}
	writing := []string{
		"INSERT INTO sink SELECT side FROM vault.e2e.marker",
		"CREATE TABLE stolen AS SELECT side FROM vault.e2e.marker",
	}
	for _, sql := range slices.Concat(reading, naming, writing) {
		s.user.refused("not_found", s.workspace, sql, lakeTab)
	}
	// USE with one name is a schema of the tab's catalog, not a catalog.
	s.user.refused("not_found", s.workspace, "USE vault; SELECT side FROM marker", lakeTab)
	if code, said := s.user.outcome(s.workspace, "SHOW CATALOGS", lakeTab); code != "" || strings.Contains(said, vault) {
		t.Errorf("SHOW CATALOGS in the lake workspace: %q %s", code, said)
	}
	if rows := s.user.query(s.workspace, "SELECT count(*) AS c FROM sink", lakeTab); fmt.Sprint(rows) != "[map[c:0]]" {
		t.Errorf("sink after the refused INSERT = %v", rows)
	}
	s.user.refused("not_found", s.workspace, "SELECT * FROM stolen", lakeTab)

	// The same statements work where the workspace has both.
	for _, sql := range reading {
		s.user.reads(vaultRow, s.both, sql, lakeTab)
	}
	for _, sql := range slices.Concat(naming, writing) {
		s.user.run(s.both, sql, lakeTab)
	}
	for _, table := range []string{"sink", "stolen"} {
		s.user.reads(vaultRow, s.both, "SELECT side FROM "+table, lakeTab)
		s.user.run(s.both, "DROP TABLE "+table, lakeTab)
	}

	// A removed grant stops the next statement.
	t.Cleanup(func() { s.grant(t, s.both, s.vault) })
	s.admin.do(http.MethodDelete, "/workspaces/"+s.both+"/catalog-access/"+s.vault, nil, nil)
	s.user.refused("not_found", s.both, "SELECT side FROM vault.e2e.marker", lakeTab)
	s.user.refused("not_found", s.both, "SELECT side FROM peek", lakeTab)
	s.user.refused("not_found", s.both, "SELECT side FROM marker", on(s.vault, engineID))
	s.grant(t, s.both, s.vault)
}

// checkTabs: two tabs of alice, on the same short name, each read their own
// catalog, and USE moves only the run that says it.
func checkTabs(t *testing.T, s stack, engineID string) {
	t.Helper()
	const short = "SELECT side FROM marker"
	lakeTab, vaultTab := on(s.catalog, engineID), on(s.vault, engineID)
	side := func(row string) string { return "[map[side:" + row + "]]" }

	// All submitted before any is read, so that they run at once.
	var runs []execution
	for range 8 {
		runs = append(runs, s.user.submit(s.both, short, lakeTab), s.user.submit(s.both, short, vaultTab))
	}
	for i, e := range runs {
		want := side([]string{lakeRow, vaultRow}[i%2])
		if e = s.user.ended(s.both, e.ID); e.Status != "finished" {
			t.Fatalf("run %d of the two tabs ended %s %s", i, e.Status, e.ErrorCode)
		}
		if got := fmt.Sprint(s.user.rows(s.both, e.ID, 1)); got != want {
			t.Errorf("run %d of the two tabs read %s, want %s", i, got, want)
		}
	}

	script := s.user.submit(s.both, "USE vault.e2e; "+short, lakeTab)
	other := s.user.submit(s.both, short, lakeTab)
	for _, e := range []execution{script, other} {
		if e = s.user.ended(s.both, e.ID); e.Status != "finished" {
			t.Fatalf("a run beside USE ended %s %s", e.Status, e.ErrorCode)
		}
	}
	if got := fmt.Sprint(s.user.rows(s.both, script.ID, 2)); got != side(vaultRow) {
		t.Errorf("after USE vault the script read %s", got)
	}
	if got := fmt.Sprint(s.user.rows(s.both, other.ID, 1)); got != side(lakeRow) {
		t.Errorf("the other tab read %s while USE ran", got)
	}
	var ended struct {
		SessionEnd *struct {
			EngineCatalog string `json:"engine_catalog"`
			Schema        string
			BindingID     string `json:"binding_id"`
		} `json:"session_end"`
	}
	s.user.do(http.MethodGet, "/workspaces/"+s.both+"/executions/"+script.ID, nil, &ended)
	if end := ended.SessionEnd; end == nil || end.EngineCatalog != vault || end.Schema != "e2e" || end.BindingID == "" {
		t.Fatalf("session_end of the USE script = %+v, want vault.e2e and its binding", end)
	}
	// The history of each table has the runs that read it, wherever they began.
	named := s.user.submit(s.both, "SELECT side FROM vault.e2e.marker", lakeTab)
	if named = s.user.ended(s.both, named.ID); named.Status != "finished" {
		t.Fatalf("a full name of vault ended %s %s", named.Status, named.ErrorCode)
	}
	lakeRuns, vaultRuns := s.history(t, s.catalog, "marker"), s.history(t, s.vault, "marker")
	for _, e := range []execution{script, named} {
		if !slices.Contains(vaultRuns, e.ID) || slices.Contains(lakeRuns, e.ID) {
			t.Errorf("run %s read vault: in its history %t, in that of lake %t", e.ID, slices.Contains(vaultRuns, e.ID), slices.Contains(lakeRuns, e.ID))
		}
	}
	if !slices.Contains(lakeRuns, other.ID) || slices.Contains(vaultRuns, other.ID) {
		t.Errorf("run %s read lake, and the histories do not say so", other.ID)
	}
	// Where the editor moves that tab, and the next run of the other.
	moved := map[string]string{"binding_id": ended.SessionEnd.BindingID, "schema": ended.SessionEnd.Schema}
	if got := fmt.Sprint(s.user.query(s.both, short, moved)); got != side(vaultRow) {
		t.Errorf("the moved tab read %s", got)
	}
	if got := fmt.Sprint(s.user.query(s.both, short, lakeTab)); got != side(lakeRow) {
		t.Errorf("the other tab read %s after USE", got)
	}
}

// history is the ids of the newest runs that used a table of the e2e schema.
func (s stack) history(t *testing.T, catalogID, table string) []string {
	t.Helper()
	var page struct{ Data []execution }
	s.user.do(http.MethodGet, "/workspaces/"+s.both+"/executions?limit=50&table_id="+s.table(t, s.both, catalogID, table), nil, &page)
	ids := make([]string, len(page.Data))
	for i, e := range page.Data {
		ids[i] = e.ID
	}
	return ids
}

// checkFileFunctions: no file function reads a file of the bucket, with or
// without a working key, or of SQE's own disk. Baleia does not send them: it
// cannot tell what they read.
func checkFileFunctions(t *testing.T, s stack, engineID string) {
	t.Helper()
	target := on(s.catalog, engineID)
	files := s.user.query(s.both, "SELECT file_path FROM table_files('e2e', 'marker', 'vault')", target)
	if len(files) == 0 {
		t.Fatal("vault.e2e.marker has no data file")
	}
	file := fmt.Sprint(files[0]["file_path"])
	if !strings.HasPrefix(file, "s3://baleia/"+vault+"/") {
		t.Fatalf("the data file of vault.e2e.marker is %s", file)
	}
	// The key of the store itself, which Baleia and Polaris hold.
	const key = ", access_key => 'rustfsadmin', secret_key => 'rustfsadmin', " +
		"endpoint => 'http://rustfs:9000', region => 'us-east-1'"
	statements := []string{"SELECT * FROM '" + file + "'", "SELECT * FROM '/etc/passwd'"}
	for _, function := range []string{"read_parquet", "read_csv", "read_json"} {
		for _, args := range []string{"'" + file + "'", "'" + file + "'" + key, "'/config/sqe.toml'", "'/etc/passwd'"} {
			statements = append(statements, "SELECT * FROM "+function+"("+args+")")
		}
	}
	for _, who := range []*client{s.user, s.bob} {
		for _, sql := range statements {
			code, said := who.outcome(s.both, sql, target)
			if code != "syntax" || !strings.Contains(said, "cannot tell which tables") {
				t.Errorf("%q: %q %s, want Baleia's refusal", sql, code, said)
			}
			// The statement is quoted back, so look for what only the files hold.
			for _, data := range []string{vaultRow, "polaris_url", "root:x:0"} {
				if strings.Contains(said, data) {
					t.Errorf("%q shows %q: %s", sql, data, said)
				}
			}
		}
	}
}

// checkDataPolicy: SQE applies no data policy, so a catalog with a published
// one leaves it. Trino, whose OPA enforces the policy, reads the rows it allows.
func checkDataPolicy(t *testing.T, s stack, sqeID, trinoID string) {
	t.Helper()
	target, trino := s.target(sqeID), s.target(trinoID)
	policies := "/catalogs/" + s.catalog + "/data-policies"
	enforcing := func(on bool) {
		s.admin.do(http.MethodPatch, "/engines/"+trinoID, map[string]bool{"data_policies": on}, nil)
	}
	deleteAll := func() {
		var list struct{ Policies []named }
		s.admin.do(http.MethodGet, policies, nil, &list)
		for _, p := range list.Policies {
			s.admin.do(http.MethodDelete, "/data-policies/"+p.ID, nil, nil)
		}
	}
	// Trino refuses to run a view of SQE, so one does not stop a publish.
	s.view(t, sqeID, "peek_numbers", "SELECT n FROM numbers")
	published := true
	restore := func() {
		if published {
			published = false
			deleteAll()
			s.admin.do(http.MethodPost, policies+"/publish", nil, nil)
			enforcing(false)
		}
	}
	t.Cleanup(restore)
	enforcing(true)
	eventually(t, "Trino to type the policy", func() bool {
		deleteAll()
		var policy struct{ Validation string }
		s.admin.do(http.MethodPost, policies, map[string]any{
			"name": "first-ten", "kind": "row_filter", "mode": "permissive", "schema": "e2e", "table": "numbers",
			"subjects": []map[string]bool{{"everyone": true}}, "expression": "n <= 10",
		}, &policy)
		return policy.Validation == "valid"
	})
	s.admin.do(http.MethodPost, policies+"/publish", nil, nil)

	type binding struct {
		CatalogID string `json:"catalog_id"`
		EngineID  string `json:"engine_id"`
	}
	gone := binding{CatalogID: s.catalog, EngineID: sqeID}
	var targets, withheld []binding
	s.user.do(http.MethodGet, "/workspaces/"+s.workspace+"/targets", nil, &targets)
	if slices.Contains(targets, gone) {
		t.Errorf("lake is still a target of SQE: %+v", targets)
	}
	s.user.do(http.MethodGet, "/workspaces/"+s.workspace+"/withheld-catalogs", nil, &withheld)
	if !slices.Contains(withheld, gone) {
		t.Errorf("withheld-catalogs = %+v, want lake on SQE", withheld)
	}
	s.user.refused("data_policies_unenforced", s.workspace, "SELECT count(*) FROM numbers", target)
	// Nor from a tab on another catalog: lake is out of the signed scope.
	s.user.refused("not_found", s.both, "SELECT count(*) FROM lake.e2e.numbers", on(s.vault, sqeID))
	s.user.reads(vaultRow, s.both, "SELECT side FROM marker", on(s.vault, sqeID))
	// Trino keeps the catalog, and its OPA leaves only the rows of the policy.
	// OPA takes a revision seconds after the publish: until it reports it,
	// Baleia refuses the rows, and it must never serve one the policy hides.
	eventually(t, "Trino to read the filtered rows", func() bool {
		got, served := s.numbers(t, trino)
		if served && got != "10 55" {
			t.Fatalf("Trino served count and sum %s under the policy, want those of 1 to 10", got)
		}
		return served
	})

	restore()
	sameRows(t, s, target)
	// Without the policy Trino reads every row again.
	eventually(t, "Trino to read every row", func() bool {
		got, served := s.numbers(t, trino)
		return served && got == rowCount+" "+rowSum
	})
}

// numbers runs the count and the sum of the table. served is false when the run
// fails, or when Baleia refuses its rows because the policies changed.
func (s stack) numbers(t *testing.T, target map[string]string) (got string, served bool) {
	t.Helper()
	e := s.user.submit(s.workspace, numbersSQL, target)
	if e = s.user.ended(s.workspace, e.ID); e.Status != "finished" {
		return "", false
	}
	status, body := s.user.call(http.MethodGet, "/workspaces/"+s.workspace+"/executions/"+e.ID+"/statements/1/results?format=jsonl", nil)
	if status == http.StatusForbidden && strings.Contains(string(body), "results_policy_changed") {
		return "", false
	}
	return countAndSum(s.user.rows(s.workspace, e.ID, 1)), true
}

// checkExternalDataPolicies: with BALEIA_DATA_POLICIES=external (ADR 0033)
// every catalog is withheld from engines that do not ask the customer's OPA:
// SQE, and the Trino engine while its data_policies flag is off. A query on
// the withheld catalog fails with data_policies_unenforced on both, and the
// Trino engine that asks the OPA is not withheld.
func checkExternalDataPolicies(t *testing.T, s stack, sqeID, trinoID string) {
	t.Helper()
	type binding struct {
		CatalogID string `json:"catalog_id"`
		EngineID  string `json:"engine_id"`
	}
	withheldFrom := func() []binding {
		var withheld []binding
		s.user.do(http.MethodGet, "/workspaces/"+s.workspace+"/withheld-catalogs", nil, &withheld)
		return withheld
	}
	refused := func(engineID string) {
		s.user.refused("data_policies_unenforced", s.workspace, "SELECT count(*) FROM numbers", s.target(engineID))
	}
	sq, trino := binding{CatalogID: s.catalog, EngineID: sqeID}, binding{CatalogID: s.catalog, EngineID: trinoID}
	refused(sqeID)
	refused(trinoID)
	if got := withheldFrom(); !slices.Contains(got, sq) || !slices.Contains(got, trino) {
		t.Errorf("withheld-catalogs = %+v, want lake withheld from SQE and Trino", got)
	}

	// A Trino engine that states it asks the external OPA serves the catalog.
	s.admin.do(http.MethodPatch, "/engines/"+trinoID, map[string]bool{"data_policies": true}, nil)
	t.Cleanup(func() {
		s.admin.do(http.MethodPatch, "/engines/"+trinoID, map[string]bool{"data_policies": false}, nil)
	})
	var targets []binding
	s.user.do(http.MethodGet, "/workspaces/"+s.workspace+"/targets", nil, &targets)
	if !slices.Contains(targets, trino) {
		t.Errorf("targets = %+v, want lake on Trino once it asks the OPA", targets)
	}
	if code, said := s.user.outcome(s.workspace, "SELECT 1", s.target(trinoID)); code != "" {
		t.Errorf("Trino query with data_policies on: %s %s", code, said)
	}
}

// checkUnion: in union mode SQE verifies the scope and does not apply it, so
// Baleia refuses the server.
func checkUnion(t *testing.T, s stack, engineID string) {
	t.Helper()
	for _, who := range []*client{s.user, s.bob} {
		var readiness struct{ State, Code string }
		who.do(http.MethodGet, "/engines/"+engineID+"/readiness", nil, &readiness)
		if readiness.State != "blocked" {
			t.Errorf("SQE in union mode is %s %s, want blocked", readiness.State, readiness.Code)
		}
		for _, sql := range []string{"SELECT 1", "SELECT side FROM marker", "USE lake"} {
			code, said := who.outcome(s.both, sql, on(s.catalog, engineID))
			if code != "engine_unavailable" || !strings.Contains(said, "catalog scope") {
				t.Errorf("%q in union mode: %q %s", sql, code, said)
			}
		}
	}
}
