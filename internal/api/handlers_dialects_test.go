package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf16"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
)

func TestGetDialect(t *testing.T) {
	t.Parallel()
	h := testAPI(handlerFields{dialects: dialect.NewRegistry()})
	resp, err := h.GetDialect(testContext(), GetDialectRequestObject{Name: "tsql"})
	if err != nil {
		t.Fatal(err)
	}
	ok, isOK := resp.(GetDialect200JSONResponse)
	if !isOK || ok.Body.Name != "tsql" || ok.Body.FormatterLanguage != "transactsql" || ok.Body.CodemirrorBase != "MSSQL" ||
		ok.Headers.ETag == "" || ok.Headers.CacheControl == "" {
		t.Fatalf("response = %#v", resp)
	}
	for _, inm := range []string{ok.Headers.ETag, "W/" + ok.Headers.ETag, `"other", ` + ok.Headers.ETag, "*"} {
		resp, _ := h.GetDialect(testContext(), GetDialectRequestObject{Name: "tsql", Params: GetDialectParams{IfNoneMatch: &inm}})
		if nm, is304 := resp.(GetDialect304Response); !is304 || nm.Headers.ETag != ok.Headers.ETag {
			t.Errorf("If-None-Match %s: %T", inm, resp)
		}
	}
	other := `"nope"`
	if resp, _ := h.GetDialect(testContext(), GetDialectRequestObject{Name: "tsql", Params: GetDialectParams{IfNoneMatch: &other}}); func() bool { _, ok := resp.(GetDialect200JSONResponse); return !ok }() {
		t.Error("a stale ETag must get the document")
	}
	if resp, _ := h.GetDialect(testContext(), GetDialectRequestObject{Name: "cobol"}); func() bool { _, ok := resp.(GetDialect404JSONResponse); return !ok }() {
		t.Error("unknown dialect must be 404")
	}
	if resp, _ := h.GetDialect(context.Background(), GetDialectRequestObject{Name: "tsql"}); func() bool { _, ok := resp.(GetDialect401JSONResponse); return !ok }() {
		t.Error("anonymous must be 401")
	}
}

func TestSplitStatements_UTF16Offsets(t *testing.T) {
	t.Parallel()
	h := testAPI(handlerFields{dialects: dialect.NewRegistry()})
	sql := "SELECT 'é😀';\n  SELECT \"a;b\" -- x\n"
	resp, err := h.SplitStatements(testContext(), SplitStatementsRequestObject{Name: "trino", Body: &SplitStatementsRequest{Sql: sql}})
	if err != nil {
		t.Fatal(err)
	}
	spans, ok := resp.(SplitStatements200JSONResponse)
	if !ok || len(spans) != 2 {
		t.Fatalf("response = %#v", resp)
	}
	js := utf16.Encode([]rune(sql)) // what the editor indexes
	text := func(s StatementSpan) string { return string(utf16.Decode(js[s.Start:s.End])) }
	if text(spans[0]) != "SELECT 'é😀'" || text(spans[1]) != `SELECT "a;b" -- x` {
		t.Errorf("spans %v cut %q / %q", spans, text(spans[0]), text(spans[1]))
	}

	for name, sql := range map[string]string{"trino": "SELECT 'open", "mysql": "DELIMITER //\nSELECT 1//"} {
		resp, _ := h.SplitStatements(testContext(), SplitStatementsRequestObject{Name: name, Body: &SplitStatementsRequest{Sql: sql}})
		if _, ok := resp.(SplitStatements422JSONResponse); !ok {
			t.Errorf("%s %q: %T", name, sql, resp)
		}
	}
	long := strings.Repeat("é", maxSplitSQL+1) // characters, not bytes, count
	if resp, _ := h.SplitStatements(testContext(), SplitStatementsRequestObject{Name: "trino", Body: &SplitStatementsRequest{Sql: long}}); func() bool { _, ok := resp.(SplitStatements422JSONResponse); return !ok }() {
		t.Error("sql over maxLength must be 422")
	}
	if resp, _ := h.SplitStatements(testContext(), SplitStatementsRequestObject{Name: "trino", Body: &SplitStatementsRequest{Sql: long[:len(long)-2]}}); func() bool { _, ok := resp.(SplitStatements200JSONResponse); return !ok }() {
		t.Error("sql at maxLength must be accepted")
	}
	if resp, _ := h.SplitStatements(testContext(), SplitStatementsRequestObject{Name: "cobol", Body: &SplitStatementsRequest{Sql: "x"}}); func() bool { _, ok := resp.(SplitStatements404JSONResponse); return !ok }() {
		t.Error("unknown dialect must be 404")
	}
}

type failingEngines struct{}

func (failingEngines) Get(context.Context, db.UUID) (queryengine.Engine, error) {
	return nil, errors.New("no adapter")
}
func (failingEngines) DefaultTrino(context.Context) (queryengine.Engine, error) {
	return nil, errors.New("no adapter")
}

func TestDescribeEngine(t *testing.T) {
	t.Parallel()
	var infoCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/info" {
			infoCalls.Add(1)
			_, _ = w.Write([]byte(`{"nodeVersion":{"version":"483"},"coordinator":true,"starting":false}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	engines, _ := trinoBackends(srv.URL)
	h := testAPI(handlerFields{dialects: dialect.NewRegistry(), queries: noEngineRows{}, engines: engines, versionCache: NewTTLStore[engineProbe](engineVersionTTL)})
	row := db.Engine{ID: db.UUID{Bytes: [16]byte{1}, Valid: true}, Name: "trino", Kind: "trino", Class: "federated",
		IdentityMode: "impersonation", Enabled: true, UpdatedAt: db.Timestamptz{Time: time.Unix(10, 0), Valid: true}}

	for range 2 {
		e := h.describeEngine(context.Background(), row)
		if e.Version == nil || *e.Version != "483" {
			t.Fatalf("version = %v", e.Version)
		}
		if e.Dialect == nil || e.Dialect.Name != "trino" || e.Capabilities == nil || e.Capabilities.Dialect != "trino" ||
			!e.Capabilities.SupportsCatalogDdl || e.Capabilities.ReadOnly != "enforced" || e.Capabilities.CancelScope == nil {
			t.Fatalf("engine = %+v", e)
		}
	}
	if n := infoCalls.Load(); n != 1 {
		t.Errorf("version fetched %d times, want 1 (cached)", n)
	}

	// No adapter for the kind (or a disabled engine): the dialect is still known.
	h = testAPI(handlerFields{dialects: dialect.NewRegistry(), queries: noEngineRows{}, engines: failingEngines{}})
	row.Kind = "postgresql"
	e := h.describeEngine(context.Background(), row)
	if e.Capabilities != nil || e.Version != nil || e.Dialect == nil || e.Dialect.Name != "postgresql" {
		t.Errorf("engine without adapter = %+v", e)
	}
}

// slowEngines answers like failingEngines after a delay.
type slowEngines struct{ delay time.Duration }

func (s slowEngines) Get(context.Context, db.UUID) (queryengine.Engine, error) {
	time.Sleep(s.delay)
	return nil, errors.New("no adapter")
}
func (s slowEngines) DefaultTrino(context.Context) (queryengine.Engine, error) {
	return nil, errors.New("no adapter")
}

// TestDescribeEngines_ParallelInOrder: slow engines overlap and the list
// keeps its order. The bubble's clock makes the overlap exact (#374).
func TestDescribeEngines_ParallelInOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const delay = 100 * time.Millisecond
		h := testAPI(handlerFields{dialects: dialect.NewRegistry(), queries: noEngineRows{}, engines: slowEngines{delay: delay}})
		rows := make([]db.Engine, 8)
		for i := range rows {
			rows[i] = db.Engine{ID: db.UUID{Bytes: [16]byte{byte(i)}, Valid: true}, Name: string(rune('a' + i)), Kind: "postgresql"}
		}
		start := time.Now()
		out := h.describeEngines(context.Background(), rows)
		if d := time.Since(start); d != delay {
			t.Errorf("8 slow engines took %s, want %s: lookups must overlap", d, delay)
		}
		for i, e := range out {
			if e.Name != rows[i].Name {
				t.Fatalf("order lost: %d is %s", i, e.Name)
			}
		}
	})
}

func TestExplainSQL(t *testing.T) {
	t.Parallel()
	h := testAPI(handlerFields{dialects: dialect.NewRegistry()})
	resp, err := h.ExplainSQL(testContext(), ExplainSQLRequestObject{Name: "sqlite", Body: &ExplainRequest{Sql: "SELECT 1;"}})
	if err != nil {
		t.Fatal(err)
	}
	ok, isOK := resp.(ExplainSQL200JSONResponse)
	if !isOK || !ok.Supported || ok.Sql == nil || *ok.Sql != "EXPLAIN QUERY PLAN SELECT 1" {
		t.Fatalf("response = %#v", resp)
	}

	if resp, _ := h.ExplainSQL(testContext(), ExplainSQLRequestObject{Name: "tsql", Body: &ExplainRequest{Sql: "SELECT 1"}}); func() bool {
		r, ok := resp.(ExplainSQL200JSONResponse)
		return !ok || r.Supported
	}() {
		t.Errorf("tsql has no explain: %#v", resp)
	}
	if _, ok := mustExplain(t, h, ExplainSQLRequestObject{Name: "cobol", Body: &ExplainRequest{Sql: "x"}}).(ExplainSQL404JSONResponse); !ok {
		t.Error("unknown dialect must be 404")
	}
	if _, ok := mustExplain(t, h, ExplainSQLRequestObject{Name: "sqlite", Body: &ExplainRequest{Sql: "  "}}).(ExplainSQL422JSONResponse); !ok {
		t.Error("empty sql must be 422")
	}
	if resp, err := h.ExplainSQL(context.Background(), ExplainSQLRequestObject{Name: "sqlite", Body: &ExplainRequest{Sql: "SELECT 1"}}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(ExplainSQL401JSONResponse); !ok {
		t.Error("anonymous must be 401")
	}
}

// TestExplainSQL_OneStatement guards #1196: the execution splits a script and
// runs every statement, so EXPLAIN is built only from a lone statement and a
// script is refused instead of running its later statements for real.
func TestExplainSQL_OneStatement(t *testing.T) {
	t.Parallel()
	h := testAPI(handlerFields{dialects: dialect.NewRegistry()})
	tests := []struct {
		name     string
		dialect  string
		sql      string
		want     string
		wantCode ErrorCode
	}{
		{name: "single statement", dialect: "sqlite", sql: "SELECT 1", want: "EXPLAIN QUERY PLAN SELECT 1"},
		{name: "trailing terminator", dialect: "trino", sql: "SELECT * FROM orders;", want: "EXPLAIN SELECT * FROM orders"},
		{name: "trailing whitespace and comment", dialect: "trino", sql: "SELECT 1; -- done\n", want: "EXPLAIN SELECT 1"},
		{name: "semicolon inside a string", dialect: "trino", sql: "SELECT 'a;b'", want: "EXPLAIN SELECT 'a;b'"},
		{name: "later statement is a write", dialect: "trino", sql: "SELECT * FROM orders; DELETE FROM orders", wantCode: ErrorCodeInvalidSql},
		{name: "later statement is a write, terminated", dialect: "sqlite", sql: "SELECT 1;\nDELETE FROM orders;", wantCode: ErrorCodeInvalidSql},
		{name: "two selects", dialect: "trino", sql: "SELECT 1; SELECT 2", wantCode: ErrorCodeInvalidSql},
		{name: "no statement at all", dialect: "trino", sql: ";", wantCode: ErrorCodeInvalidSql},
		{name: "script that cannot be split", dialect: "trino", sql: "SELECT 1; SELECT 'open", wantCode: ErrorCodeInvalidSql},
		{name: "mysql client command", dialect: "mysql", sql: "DELIMITER //\nSELECT 1//", wantCode: ErrorCodeUnsupportedSyntax},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resp := mustExplain(t, h, ExplainSQLRequestObject{Name: tt.dialect, Body: &ExplainRequest{Sql: tt.sql}})
			if tt.wantCode != "" {
				got, ok := resp.(ExplainSQL422JSONResponse)
				if !ok {
					t.Fatalf("response = %#v, want 422", resp)
				}
				if got.Code != tt.wantCode {
					t.Errorf("code = %q, want %q (%s)", got.Code, tt.wantCode, got.Message)
				}
				return
			}
			got, ok := resp.(ExplainSQL200JSONResponse)
			if !ok || !got.Supported || got.Sql == nil {
				t.Fatalf("response = %#v, want an explain statement", resp)
			}
			if *got.Sql != tt.want {
				t.Errorf("sql = %q, want %q", *got.Sql, tt.want)
			}
		})
	}
}

func mustExplain(t *testing.T, h *API, req ExplainSQLRequestObject) ExplainSQLResponseObject {
	t.Helper()
	resp, err := h.ExplainSQL(testContext(), req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// TestEngineHealth_FromProbe guards #110: a failed version probe is cached as
// unreachable with its error code instead of leaving health unknown.
func TestEngineHealth_FromProbe(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer srv.Close()

	engines, _ := trinoBackends(srv.URL)
	h := testAPI(handlerFields{dialects: dialect.NewRegistry(), queries: noEngineRows{}, engines: engines, versionCache: NewTTLStore[engineProbe](engineVersionTTL)})
	row := db.Engine{ID: db.UUID{Bytes: [16]byte{2}, Valid: true}, Name: "trino", Kind: "trino", Class: "federated",
		IdentityMode: "impersonation", Enabled: true, UpdatedAt: db.Timestamptz{Time: time.Unix(20, 0), Valid: true}}

	e := h.describeEngine(context.Background(), row)
	if e.Health == nil {
		t.Fatal("health is nil")
	}
	if e.Health.Status != "unreachable" {
		t.Fatalf("health.status = %q, want unreachable", e.Health.Status)
	}
	if e.Health.ErrorCode == nil || *e.Health.ErrorCode == "" {
		t.Fatalf("error_code = %v", e.Health.ErrorCode)
	}
	if e.Health.CheckedAt == nil {
		t.Fatal("checked_at is nil")
	}
}

// noEngineRows has no connection or binding for any engine, so describeEngine
// reports neither.
type noEngineRows struct{ db.Querier }

func (noEngineRows) GetCatalogConnectionByID(context.Context, db.UUID) (db.CatalogConnection, error) {
	return db.CatalogConnection{}, db.ErrNoRows
}

func (noEngineRows) ListBindingsByEngine(context.Context, db.UUID) ([]db.CatalogBinding, error) {
	return nil, nil
}

func TestGenerateViewSQL(t *testing.T) {
	t.Parallel()
	h := testAPI(handlerFields{dialects: dialect.NewRegistry()})
	generate := func(ctx context.Context, name string, body GenerateViewRequest) GenerateViewSQLResponseObject {
		t.Helper()
		resp, err := h.GenerateViewSQL(ctx, GenerateViewSQLRequestObject{Name: name, Body: &body})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	catalog, schema, yes := "lake", []string{"sales"}, true

	// The destination is quoted by the dialect, so a hostile name stays one identifier.
	ok, isOK := generate(testContext(), "trino", GenerateViewRequest{
		Sql: "SELECT 1;", Catalog: &catalog, Schema: &schema, Name: `v" AS SELECT 2; --`,
	}).(GenerateViewSQL200JSONResponse)
	if !isOK || !ok.Supported || ok.Sql == nil || ok.Object == nil ||
		*ok.Object != `"lake"."sales"."v"" AS SELECT 2; --"` ||
		*ok.Sql != "CREATE VIEW "+*ok.Object+" SECURITY INVOKER AS\nSELECT 1" {
		t.Fatalf("response = %#v", ok)
	}

	// Replacing is asked for, never assumed.
	replaced, _ := generate(testContext(), "postgresql", GenerateViewRequest{Sql: "SELECT 1", Schema: &schema, Name: "v", Replace: &yes}).(GenerateViewSQL200JSONResponse)
	if replaced.Sql == nil || !strings.HasPrefix(*replaced.Sql, "CREATE OR REPLACE VIEW ") {
		t.Fatalf("replace = %#v", replaced)
	}
	plain, _ := generate(testContext(), "postgresql", GenerateViewRequest{Sql: "SELECT 1", Schema: &schema, Name: "v"}).(GenerateViewSQL200JSONResponse)
	if plain.Sql == nil || strings.Contains(*plain.Sql, "REPLACE") {
		t.Fatalf("no replace = %#v", plain)
	}

	// An engine that cannot says so, and says which part it cannot.
	for _, tc := range []struct {
		dialect string
		replace bool
		reason  GenerateViewResultReason
	}{
		{"flightsql-generic", false, ViewsUnsupported},
		{"sqlite", true, ReplaceUnsupported},
	} {
		got, _ := generate(testContext(), tc.dialect, GenerateViewRequest{Sql: "SELECT 1", Name: "v", Replace: &tc.replace}).(GenerateViewSQL200JSONResponse)
		if got.Supported || got.Sql != nil || got.Reason == nil || *got.Reason != tc.reason {
			t.Errorf("%s replace=%v = %#v", tc.dialect, tc.replace, got)
		}
	}

	// Anything but exactly one query is refused, so nothing else rides along.
	for name, sql := range map[string]string{
		"a script":  "SELECT 1; DROP TABLE t",
		"a delete":  "DELETE FROM t",
		"a drop":    "DROP VIEW v",
		"an insert": "INSERT INTO t SELECT 1",
	} {
		resp := generate(testContext(), "trino", GenerateViewRequest{Sql: sql, Name: "v"})
		if got, is422 := resp.(GenerateViewSQL422JSONResponse); !is422 || got.Code != ErrorCodeInvalidSql {
			t.Errorf("%s = %#v", name, resp)
		}
	}
	if _, is422 := generate(testContext(), "trino", GenerateViewRequest{Sql: "SELECT 1", Name: " "}).(GenerateViewSQL422JSONResponse); !is422 {
		t.Error("an empty name must be 422")
	}
	if _, is422 := generate(testContext(), "trino", GenerateViewRequest{Sql: "SELECT 1", Name: "v", Schema: &[]string{"a", "b"}}).(GenerateViewSQL422JSONResponse); !is422 {
		t.Error("a schema path deeper than the engine allows must be 422")
	}
	// SQL Server names a view [schema.]view, never with the database.
	dbo := []string{"dbo"}
	withDatabase, _ := generate(testContext(), "tsql", GenerateViewRequest{Sql: "SELECT 1", Catalog: &catalog, Schema: &dbo, Name: "v"}).(GenerateViewSQL200JSONResponse)
	if withDatabase.Object == nil || *withDatabase.Object != "[dbo].[v]" {
		t.Errorf("tsql with a catalog = %#v", withDatabase)
	}
	// What is not a query is refused whether or not the engine has views.
	for _, d := range []string{"flightsql-generic", "sqlite"} {
		resp := generate(testContext(), d, GenerateViewRequest{Sql: "SELECT 1; SELECT 2", Name: "v", Replace: &yes})
		if got, is422 := resp.(GenerateViewSQL422JSONResponse); !is422 || got.Code != ErrorCodeInvalidSql {
			t.Errorf("%s with a script = %#v", d, resp)
		}
	}
	// An engine kind stands in for the dialect: SQL Server runs T-SQL.
	byKind, _ := generate(testContext(), "sqlserver", GenerateViewRequest{Sql: "SELECT 1", Name: "v", Replace: &yes}).(GenerateViewSQL200JSONResponse)
	if byKind.Sql == nil || !strings.HasPrefix(*byKind.Sql, "CREATE OR ALTER VIEW ") {
		t.Errorf("by engine kind = %#v", byKind)
	}
	if _, is404 := generate(testContext(), "cobol", GenerateViewRequest{Sql: "SELECT 1", Name: "v"}).(GenerateViewSQL404JSONResponse); !is404 {
		t.Error("unknown dialect must be 404")
	}
	if _, is401 := generate(context.Background(), "trino", GenerateViewRequest{Sql: "SELECT 1", Name: "v"}).(GenerateViewSQL401JSONResponse); !is401 {
		t.Error("anonymous must be 401")
	}
}
