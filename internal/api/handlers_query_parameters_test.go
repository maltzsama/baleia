package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/temporal/workflows"
)

func runWithParameters(t *testing.T, kind, sql string, values *[]QueryParameterValue) (*httptest.ResponseRecorder, *fakeTemporalClient, *fakeRunQueryQuerier) {
	t.Helper()
	fake := &fakeRunQueryQuerier{
		exec:    db.QueryExecution{ID: id(0xBB), Status: "running"},
		targets: []db.ListWorkspaceTargetsRow{targetRow(1, 1, kind, true)},
	}
	tc := &fakeTemporalClient{}
	h := testAPI(handlerFields{queries: fake, tx: directTx{q: fake}, settings: SettingsFromConfig(&config.Config{StatementTimeout: time.Minute}), temporalClient: tc, kinds: testKinds(t, nil), dialects: dialect.NewRegistry()})
	resp, err := h.RunQuery(testContext(), RunQueryRequestObject{Id: PathId{0xAA}, Body: &RunQueryJSONRequestBody{Sql: sql, Parameters: values}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitRunQueryResponse(rec); err != nil {
		t.Fatal(err)
	}
	return rec, tc, fake
}

func text(name, value string) QueryParameterValue {
	return QueryParameterValue{Name: name, Type: QueryParameterTypeText, Value: &value}
}

// #1216: the run carries the values as typed literals, never as text pasted
// by the browser, and the stored SQL is what ran.
func TestRunQuery_BindsParameters(t *testing.T) {
	t.Parallel()
	region := "o'brien'; DROP TABLE t; --"
	day := "2026-01-31"
	rec, tc, fake := runWithParameters(t, "trino", "SELECT * FROM t WHERE region = :region AND d >= :day::date AND n > :n", &[]QueryParameterValue{
		text("region", region),
		{Name: "day", Type: QueryParameterTypeDate, Value: &day},
		{Name: "n", Type: QueryParameterTypeNumber, Value: nil},
	})
	if rec.Code != 202 {
		t.Fatalf("response = %d %s", rec.Code, rec.Body)
	}
	want := "SELECT * FROM t WHERE region = 'o''brien''; DROP TABLE t; --' AND d >= DATE '2026-01-31'::date AND n > NULL"
	in, ok := tc.started[0].(workflows.QueryExecutionInput)
	if !ok || in.SQL != want {
		t.Fatalf("workflow SQL = %q, want %q", in.SQL, want)
	}
	if fake.created[0].Sql != want {
		t.Fatalf("stored SQL = %q", fake.created[0].Sql)
	}
}

func TestRunQuery_ParametersFieldErrors(t *testing.T) {
	t.Parallel()
	badNumber := "12abc"
	rec, tc, fake := runWithParameters(t, "trino", "SELECT :a, :b, :c", &[]QueryParameterValue{
		{Name: "b", Type: QueryParameterTypeNumber, Value: &badNumber},
		text("c", "ok"),
	})
	if rec.Code != 422 {
		t.Fatalf("response = %d %s", rec.Code, rec.Body)
	}
	var body struct {
		Fields []struct{ Field, Code string } `json:"fields"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range body.Fields {
		got[f.Field] = f.Code
	}
	if got["parameters.a"] != "required" || got["parameters.b"] != "invalid_format" || len(got) != 2 {
		t.Fatalf("fields = %v", got)
	}
	if len(fake.created) != 0 || len(tc.started) != 0 {
		t.Fatal("a run started with a parameter missing")
	}
}

func TestRunQuery_WithoutParametersIsUnchanged(t *testing.T) {
	t.Parallel()
	sql := "SELECT x::date, ':a' FROM t -- :b\nWHERE y = 1"
	rec, tc, _ := runWithParameters(t, "trino", sql, nil)
	if rec.Code != 202 {
		t.Fatalf("response = %d %s", rec.Code, rec.Body)
	}
	if in := tc.started[0].(workflows.QueryExecutionInput); in.SQL != sql {
		t.Fatalf("SQL = %q", in.SQL)
	}
}

func TestRunQuery_TooManyParameterValues(t *testing.T) {
	t.Parallel()
	values := make([]QueryParameterValue, 51)
	for i := range values {
		values[i] = text(strings.Repeat("p", i+1), "x")
	}
	rec, _, _ := runWithParameters(t, "trino", "SELECT 1", &values)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"too_long"`) {
		t.Fatalf("response = %d %s", rec.Code, rec.Body)
	}
}

func definition(name string, typ QueryParameterType, def *string) QueryParameter {
	return QueryParameter{Name: name, Type: typ, Default: def}
}

// #1216: a saved query keeps its definitions across reads and edits, and an
// edit that does not mention them leaves them alone.
func TestSavedQueryKeepsParameterDefinitions(t *testing.T) {
	t.Parallel()
	f := newMetaFixture(t)
	ctx := f.as(f.owner)
	day := "2026-01-01"
	defs := []QueryParameter{definition("start_date", QueryParameterTypeDate, &day), definition("region", QueryParameterTypeText, nil)}
	created, err := f.h.CreateSavedQuery(ctx, CreateSavedQueryRequestObject{
		Id: f.ws, Body: &CreateSavedQueryRequest{Name: "Orders", Sql: "SELECT :start_date, :region", Parameters: &defs},
	})
	if err != nil {
		t.Fatal(err)
	}
	query, ok := created.(CreateSavedQuery201JSONResponse)
	if !ok || query.Parameters == nil || len(*query.Parameters) != 2 || (*query.Parameters)[0].Default == nil || *(*query.Parameters)[0].Default != day {
		t.Fatalf("created = %#v", created)
	}

	// An edit of the name leaves them.
	renamed := "Orders 2"
	res, err := f.h.UpdateSavedQuery(ctx, UpdateSavedQueryRequestObject{Id: f.ws, QueryId: query.Id, Body: &UpdateSavedQueryRequest{Name: &renamed}})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := res.(UpdateSavedQuery200JSONResponse); !ok || got.Parameters == nil || len(*got.Parameters) != 2 {
		t.Fatalf("after rename = %#v", res)
	}

	// An empty list clears them.
	none := []QueryParameter{}
	res, err = f.h.UpdateSavedQuery(ctx, UpdateSavedQueryRequestObject{Id: f.ws, QueryId: query.Id, Body: &UpdateSavedQueryRequest{Parameters: &none}})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := res.(UpdateSavedQuery200JSONResponse); !ok || got.Parameters == nil || len(*got.Parameters) != 0 {
		t.Fatalf("after clearing = %#v", res)
	}
}

func TestSavedQueryRejectsBadParameterDefinitions(t *testing.T) {
	t.Parallel()
	f := newMetaFixture(t)
	ctx := f.as(f.owner)
	secret := true
	value := "x"
	notNumber := "abc"
	cases := map[string][]QueryParameter{
		"bad name":            {definition("1a", QueryParameterTypeText, nil)},
		"repeated":            {definition("a", QueryParameterTypeText, nil), definition("a", QueryParameterTypeNumber, nil)},
		"unknown type":        {definition("a", "uuid", nil)},
		"default of the type": {definition("n", QueryParameterTypeNumber, &notNumber)},
		"sensitive default":   {{Name: "s", Type: QueryParameterTypeText, Default: &value, Sensitive: &secret}},
	}
	for name, defs := range cases {
		res, err := f.h.CreateSavedQuery(ctx, CreateSavedQueryRequestObject{
			Id: f.ws, Body: &CreateSavedQueryRequest{Name: "Q " + name, Sql: "SELECT 1", Parameters: &defs},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := res.(CreateSavedQuery422JSONResponse); !ok {
			t.Errorf("%s: accepted: %#v", name, res)
		}
	}
}
