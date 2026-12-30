package api

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/arrowipc"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/storage"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// resultObjects is an S3 store that holds the objects of one bucket.
type resultObjects struct {
	mu      sync.Mutex
	objects map[string][]byte
	reads   int
}

func (o *resultObjects) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A read that finds nothing asks whether the bucket is there.
	if strings.Trim(r.URL.Path, "/") == "results" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.reads++
	data, ok := o.objects[strings.TrimPrefix(r.URL.Path, "/results/")]
	if !ok {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apache.arrow.file")
	w.Header().Set("ETag", `"x"`)
	http.ServeContent(w, r, "", time.Unix(3600, 0), bytes.NewReader(data))
}

func arrowResult(t *testing.T) []byte {
	t.Helper()
	schema := arrow.NewSchema([]arrow.Field{{Name: "secret", Type: arrow.BinaryTypes.String}}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	b.Field(0).(*array.StringBuilder).AppendValues([]string{"a", "b"}, nil)
	rec := b.NewRecordBatch()
	defer rec.Release()
	var buf bytes.Buffer
	w, err := arrowipc.NewFileWriter(&buf, schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Write(rec); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// resultFixture is a personal workspace of an owner, with a member who runs
// queries, another member, a global admin and the runner's agent, over the
// data policy fixture's catalog and enforcing Trino engine.
type resultFixture struct {
	*dataPolicyFixture
	q       *repo.Repo
	objects *resultObjects
	ws      openapi_types.UUID

	ownerCtx, runnerCtx, otherCtx, adminCtx context.Context
	agentCtx, otherAgentCtx                 context.Context
	runnerID, agentID                       string
}

func newResultFixture(t *testing.T) *resultFixture {
	t.Helper()
	f := &resultFixture{dataPolicyFixture: newDataPolicyFixture(t), objects: &resultObjects{objects: map[string][]byte{}}}
	f.q = repo.New(f.gdb)
	ctx := context.Background()

	srv := httptest.NewServer(f.objects)
	t.Cleanup(srv.Close)
	s3, err := storage.New(storage.Options{Endpoint: srv.URL, AccessKey: "k", SecretKey: "s", Bucket: "results", Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	f.h.s3 = s3
	f.h.results = testResultStore(t, s3, f.gdb)

	user := func(email string) string {
		password := "x"
		row := model.User{ID: model.UUID(repo.NewUUID()), Name: email, Email: model.Text(email), Role: "member", PasswordHash: &password}
		if err := f.gdb.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return string(row.ID)
	}
	ownerID, otherID := user("owner@results.test"), user("other@results.test")
	f.runnerID = user("runner@results.test")
	ws, err := f.q.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "results", Type: "personal", PolarisCatalogName: "ws_results", OwnerUserID: repo.PGUUID(ownerID)})
	if err != nil {
		t.Fatal(err)
	}
	f.ws = openapi_types.UUID(ws.ID.Bytes)
	// An admin reaches a workspace only as a member of it.
	adminID := auth.UserIDFromContext(f.admin)
	for _, id := range []string{f.runnerID, otherID, adminID} {
		member := model.WorkspaceMember{WorkspaceID: model.UUID(ws.ID.String()), UserID: model.UUID(id), Role: "editor", Source: "manual"}
		if err := f.gdb.Create(&member).Error; err != nil {
			t.Fatal(err)
		}
	}
	f.ownerCtx, f.runnerCtx, f.otherCtx = ctxAs(ownerID, "member"), ctxAs(f.runnerID, "member"), ctxAs(otherID, "member")
	f.adminCtx = f.admin

	agent := func(name string) string {
		row := model.Agent{ID: model.UUID(repo.NewUUID()), OwnerID: model.UUID(f.runnerID), Kind: "external", Name: name}
		if err := f.gdb.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.q.AddAgentWorkspace(ctx, db.AddAgentWorkspaceParams{AgentID: repo.PGUUID(string(row.ID)), WorkspaceID: ws.ID}); err != nil {
			t.Fatal(err)
		}
		return string(row.ID)
	}
	f.agentID = agent("mine")
	f.agentCtx = auth.WithAgentPrincipal(ctx, f.runnerID, f.agentID)
	f.otherAgentCtx = auth.WithAgentPrincipal(ctx, f.runnerID, agent("second"))
	return f
}

// runSpec is a finished run of one statement with stored rows.
type runSpec struct {
	agentID string
	// effect is the policy effect recorded on the statement.
	effect *string
	// engineID and catalogID default to the fixture's Trino and catalog.
	engineID  db.UUID
	catalogID db.UUID
	// gone leaves the object out of storage.
	gone bool
}

func (f *resultFixture) run(t *testing.T, spec runSpec) openapi_types.UUID {
	t.Helper()
	ctx := context.Background()
	wsID := workspaceIDFromRequest(f.ws)
	if !spec.engineID.Valid {
		spec.engineID = f.engineID
	}
	if !spec.catalogID.Valid {
		spec.catalogID = db.UUID{Bytes: f.catalog, Valid: true}
	}
	var agentID db.UUID
	if spec.agentID != "" {
		agentID = repo.PGUUID(spec.agentID)
	}
	exec, err := f.q.CreateQueryExecution(ctx, db.CreateQueryExecutionParams{
		WorkspaceID: wsID, UserID: repo.PGUUID(f.runnerID), Status: "running", Sql: "SELECT secret FROM t",
		EngineID: spec.engineID, TargetCatalogID: spec.catalogID, AgentID: agentID,
	})
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := f.q.CreateQueryStatement(ctx, db.CreateQueryStatementParams{ExecutionID: exec.ID, Position: 1, Sql: "SELECT secret FROM t", Status: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	key := "query-results/" + uuid.UUID(exec.ID.Bytes).String() + "/1/0.arrow"
	if !spec.gone {
		f.objects.mu.Lock()
		f.objects.objects[key] = arrowResult(t)
		f.objects.mu.Unlock()
	}
	set := func(m any, id string, values map[string]any) {
		if err := f.gdb.Model(m).Where("id = ?", id).Updates(values).Error; err != nil {
			t.Fatal(err)
		}
	}
	set(&model.QueryStatement{}, stmt.ID.String(), map[string]any{
		"policy_effect": spec.effect, "status": "finished", "result_key": key, "rows_returned": 2,
		"result_sets": model.JSON(`[{"result_index":0,"result_key":"` + key + `","rows":2,"bytes":1,"truncated":false}]`),
	})
	set(&model.QueryExecution{}, exec.ID.String(), map[string]any{"status": "finished", "result_key": key})
	return openapi_types.UUID(exec.ID.Bytes)
}

// readResults reads both result routes and returns their statuses and bodies.
func (f *resultFixture) readResults(t *testing.T, ctx context.Context, id openapi_types.UUID) (int, string) { //nolint:revive // thelper wants t first
	t.Helper()
	whole, err := f.h.GetResults(ctx, GetResultsRequestObject{Id: f.ws, ExecutionId: id})
	if err != nil {
		t.Fatal(err)
	}
	a := httptest.NewRecorder()
	if err := whole.VisitGetResultsResponse(a); err != nil {
		t.Fatal(err)
	}
	stmt, err := f.h.GetStatementResults(ctx, GetStatementResultsRequestObject{Id: f.ws, ExecutionId: id, Position: 1})
	if err != nil {
		t.Fatal(err)
	}
	b := httptest.NewRecorder()
	if err := stmt.VisitGetStatementResultsResponse(b); err != nil {
		t.Fatal(err)
	}
	if a.Code != b.Code {
		t.Fatalf("the routes disagree: execution %d %s, statement %d %s", a.Code, a.Body, b.Code, b.Body)
	}
	if a.Code != http.StatusOK {
		return a.Code, a.Body.String() + b.Body.String()
	}
	return a.Code, ""
}

// downloads are the results.download events recorded since the last call.
func (f *resultFixture) downloads() []audit.Event {
	f.audit.mu.Lock()
	defer f.audit.mu.Unlock()
	var out []audit.Event
	for _, e := range f.audit.events {
		if e.Action == audit.ResultsDownload {
			out = append(out, e)
		}
	}
	f.audit.events = nil
	return out
}

func (f *resultFixture) wantDownloads(t *testing.T, name string, n int, outcome audit.Outcome, reason string) {
	t.Helper()
	got := f.downloads()
	if len(got) != n {
		t.Errorf("%s: %d results.download events, want %d: %+v", name, len(got), n, got)
		return
	}
	for _, e := range got {
		if e.Outcome != outcome || e.Reason != reason || e.ResourceID == "" || e.WorkspaceID == "" {
			t.Errorf("%s: event = %s %q on %q, want %s %q", name, e.Outcome, e.Reason, e.ResourceID, outcome, reason)
		}
	}
}
