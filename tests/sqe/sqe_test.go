//go:build sqee2e

package sqe_test

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// The rows of e2e.numbers: 1 to 10000.
const (
	rowCount = "10000"
	rowSum   = "50005000"
)

// cancelledQueries counts the queries SQE ended because they were cancelled.
const cancelledQueries = `sqe_query_count_total{error_code="QUERY_CANCELLED",statement_type="query",status="cancelled"}`

// TestSQE runs one of the five setups; run.sh installs each and names it.
func TestSQE(t *testing.T) { //nolint:paralleltest // the tests share one stack
	setup := env(t, "SQE_E2E_SETUP")
	s := setUp(t)
	switch setup {
	case "sqe":
		engine := s.sqeEngine(t)
		checkSQE(t, s, engine)
		s.seed(t, engine)
		checkPolaris(t, s, engine)
		checkScope(t, s, engine)
		checkTabs(t, s, engine)
		checkSnapshots(t, s, engine)
		checkFileFunctions(t, s, engine)
	case "both":
		engine := s.sqeEngine(t)
		checkSQE(t, s, engine)
		trino := s.trinoEngine(t)
		checkTrino(t, s, trino)
		s.seed(t, engine)
		checkSnapshots(t, s, engine)
		checkDataPolicy(t, s, engine, trino)
	case "workers":
		// Everything "sqe" and "both" check, with the scans on two workers.
		engine := s.sqeEngine(t)
		bothWorkers(t, s, s.target(engine))
		checkSQE(t, s, engine)
		// Before the rest is trusted: this setup proves nothing otherwise.
		checkDistributed(t, s, s.target(engine))
		s.seed(t, engine)
		checkPolaris(t, s, engine)
		checkScope(t, s, engine)
		checkTabs(t, s, engine)
		checkSnapshots(t, s, engine)
		checkFileFunctions(t, s, engine)
		trino := s.trinoEngine(t)
		checkTrino(t, s, trino)
		checkDataPolicy(t, s, engine, trino)
		checkCancelledWorkers(t, s, s.target(engine))
		checkLostWorker(t, s, s.target(engine))
	case "union":
		checkUnion(t, s, s.sqeEngine(t))
	case "trino":
		checkSQEOff(t, s)
		checkTrino(t, s, s.trinoEngine(t))
	case "external":
		engine := s.sqeEngine(t)
		trino := s.trinoEngine(t)
		checkExternalDataPolicies(t, s, engine, trino)
	default:
		t.Fatalf("unknown SQE_E2E_SETUP %q", setup)
	}
}

// checkSQE covers register (done by the caller), browse, query and cancel.
func checkSQE(t *testing.T, s stack, engineID string) { //nolint:thelper // a failure points at its step
	target := s.target(engineID)

	var readiness struct{ State, Code string }
	s.user.do(http.MethodGet, "/engines/"+engineID+"/readiness", nil, &readiness)
	if readiness.State != "ready" {
		t.Fatalf("SQE is %s %s, want ready", readiness.State, readiness.Code)
	}

	// Written through SQE with vended credentials: its own key opens nothing.
	s.user.run(s.workspace, "CREATE SCHEMA IF NOT EXISTS e2e", map[string]string{"catalog_id": s.catalog, "engine_id": engineID})
	// Two files at least: SQE keeps a single small one on the coordinator.
	s.user.run(s.workspace, "CREATE TABLE IF NOT EXISTS numbers AS SELECT * FROM generate_series(1, 5000) AS g(n)", target)
	if rows := s.user.query(s.workspace, "SELECT count(*) AS c FROM numbers", target); fmt.Sprint(rows) == "[map[c:5000]]" {
		s.user.run(s.workspace, "INSERT INTO numbers SELECT * FROM generate_series(5001, 10000) AS g(n)", target)
	}

	browse(t, s)
	sameRows(t, s, target)

	cancelled := metric(t, cancelledQueries)
	// Not a join of the table: while SQE 0.59.1 computes one, it may stop
	// answering anything, and stay so (README.md).
	long := s.user.submit(s.workspace, "SELECT sum(value) FROM generate_series(1, 1000000000000)", target)
	events := s.user.watch(s.workspace, long.ID)
	events.until(func(status string) bool { return status == "running" })
	eventually(t, "SQE to run the long query", func() bool {
		var e execution
		s.user.do(http.MethodGet, "/workspaces/"+s.workspace+"/executions/"+long.ID, nil, &e)
		if e.terminal() {
			t.Fatalf("the long query ended %s before it was cancelled: %s", e.Status, e.ErrorCode)
		}
		return metric(t, "sqe_active_queries") != "0"
	})
	s.user.do(http.MethodPost, "/workspaces/"+s.workspace+"/executions/"+long.ID+"/cancel", nil, nil)
	events.until(func(status string) bool { return status == "cancelled" })
	// What SQE says: it may still use CPU for the query (ADR 0032).
	start := time.Now()
	eventually(t, "SQE to end the cancelled query", func() bool {
		return metric(t, "sqe_active_queries") == "0" && metric(t, cancelledQueries) != cancelled
	})
	// The cancel travels with a heartbeat, sent every 5 seconds (#1488).
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("SQE ended the cancelled query after %s", took.Round(time.Second))
	} else {
		t.Logf("SQE ended the cancelled query after %s", took.Round(time.Second))
	}

	// The engine serves the next statement.
	sameRows(t, s, target)
}

// sameRows reads the table by its short name, which Baleia completes.
func sameRows(t *testing.T, s stack, target map[string]string) {
	t.Helper()
	rows := s.user.query(s.workspace, numbersSQL, target)
	if countAndSum(rows) != rowCount+" "+rowSum {
		t.Fatalf("rows = %v, want count %s and sum %s", rows, rowCount, rowSum)
	}
}

const numbersSQL = "SELECT count(*) AS c, sum(n) AS s FROM numbers"

// countAndSum is the one row of numbersSQL, "" when that is not what rows is.
func countAndSum(rows []map[string]any) string {
	if len(rows) != 1 {
		return ""
	}
	return fmt.Sprintf("%.0f %.0f", rows[0]["c"], rows[0]["s"])
}

// browse lists the schema and the table as the data explorer does.
func browse(t *testing.T, s stack) {
	t.Helper()
	s.table(t, s.workspace, s.catalog, "numbers")
}

// table waits for the metadata of a table of the e2e schema and returns its id.
func (s stack) table(t *testing.T, workspaceID, catalogID, name string) (id string) {
	t.Helper()
	base := "/workspaces/" + workspaceID + "/metadata/catalogs/" + catalogID
	eventually(t, "the metadata of e2e."+name, func() bool {
		var namespaces struct{ Items []struct{ Path []string } }
		s.user.do(http.MethodGet, base+"/namespaces", nil, &namespaces)
		var tables struct{ Items []named }
		s.user.do(http.MethodGet, base+"/tables?ns=e2e", nil, &tables)
		if id = find(tables.Items, name); id != "" && len(namespaces.Items) > 0 {
			return true
		}
		// 409 while a pass runs.
		s.admin.call(http.MethodPost, "/catalogs/"+catalogID+"/metadata/sync", nil)
		return false
	})
	return id
}

type snapshot struct {
	SnapshotID string `json:"snapshot_id"`
	Operation  string
	ParentID   string `json:"parent_snapshot_id"`
	Current    bool
	Summary    map[string]string
	Refs       []struct{ Name, Type string }
}

// checkSnapshots lists the snapshots of a table as its tab does, one page at a
// time, and runs the query that opens each version.
func checkSnapshots(t *testing.T, s stack, engineID string) {
	t.Helper()
	target := on(s.catalog, engineID)
	for _, sql := range []string{
		"DROP TABLE IF EXISTS versions",
		"CREATE TABLE versions AS SELECT 1 AS n",
		"INSERT INTO versions VALUES (2)",
		"INSERT INTO versions VALUES (3)",
	} {
		s.user.run(s.both, sql, target)
	}
	var bindings []struct {
		ID       string
		EngineID string `json:"engine_id"`
	}
	s.admin.do(http.MethodGet, "/catalogs/"+s.catalog+"/bindings", nil, &bindings)
	binding := ""
	for _, b := range bindings {
		if b.EngineID == engineID {
			binding = b.ID
		}
	}
	path := "/workspaces/" + s.both + "/metadata/tables/" + s.table(t, s.both, s.catalog, "versions") + "/snapshots"
	query := "?binding_id=" + binding

	var all []snapshot
	for cursor := ""; ; {
		var page struct {
			Data []snapshot
			Next string `json:"next_cursor"`
		}
		s.user.do(http.MethodGet, path+query+"&limit=1&cursor="+url.QueryEscape(cursor), nil, &page)
		all = append(all, page.Data...)
		if cursor = page.Next; cursor == "" {
			break
		}
		if len(all) > 10 {
			t.Fatalf("the snapshots do not end: %+v", all)
		}
	}
	if len(all) < 3 {
		t.Fatalf("snapshots = %+v, want one for each of the 3 writes", all)
	}
	for i, got := range all {
		if got.Current != (i == 0) || (len(got.Refs) == 1 && got.Refs[0].Name == "main") != (i == 0) {
			t.Errorf("snapshot %d = %+v, want only the newest to be the current one, on main", i, got)
		}
		if got.Operation == "" || i+1 < len(all) && got.ParentID != all[i+1].SnapshotID {
			t.Errorf("snapshot %d = %+v, want an operation and the next one as its parent", i, got)
		}
	}
	if all[0].Summary["added-data-files"] != "1" {
		t.Errorf("summary = %v, want 1 added data file", all[0].Summary)
	}

	// The rows of each of the three newest. CREATE TABLE AS may commit an empty
	// table before its row, so the oldest snapshot is not always the third.
	for i, want := range map[int]string{0: "3", 1: "2", 2: "1"} {
		var open struct {
			SQL     string
			Binding string `json:"binding_id"`
		}
		s.user.do(http.MethodGet, path+"/"+all[i].SnapshotID+"/query"+query, nil, &open)
		rows := s.user.query(s.both, open.SQL, map[string]string{"binding_id": open.Binding})
		if fmt.Sprint(len(rows)) != want {
			t.Errorf("%q read %v, want %s rows", open.SQL, rows, want)
		}
	}
	status, body := s.user.call(http.MethodGet, path+"/1/query"+query, nil)
	if status != http.StatusNotFound || !strings.Contains(string(body), "snapshot_expired") {
		t.Errorf("a snapshot that does not exist: HTTP %d: %s", status, body)
	}
}

// checkTrino reads the rows that SQE wrote, once Trino has the catalog.
func checkTrino(t *testing.T, s stack, engineID string) { //nolint:thelper // a failure points at its step
	target := s.target(engineID)
	eventually(t, "Trino to load the catalog", func() bool {
		e := s.user.submit(s.workspace, "SELECT 1 FROM numbers LIMIT 1", target)
		return s.user.ended(s.workspace, e.ID).Status == "finished"
	})
	sameRows(t, s, target)
}

// checkSQEOff: without the setting, SQE is not offered and cannot be registered.
func checkSQEOff(t *testing.T, s stack) { //nolint:thelper // a failure points at its step
	var providers []struct{ Kind string }
	s.admin.do(http.MethodGet, "/connection-providers", nil, &providers)
	if slices.ContainsFunc(providers, func(p struct{ Kind string }) bool { return p.Kind == "sqe" }) {
		t.Fatal("SQE is offered while it is off")
	}
	status, body := s.admin.call(http.MethodPost, "/engines", sqeRegistration(t, s.connection))
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "provider_unsupported") {
		t.Fatalf("registering SQE while it is off: HTTP %d: %s", status, body)
	}
}
