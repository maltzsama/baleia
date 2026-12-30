package api

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/storage"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"go.temporal.io/sdk/client"
)

// fakeQuerier embeds db.Querier so only the methods a test exercises need an
// implementation; any other call panics on the nil embedded interface.
type fakeQuerier struct {
	db.Querier
	hasWorkspaceAccess bool
	// notOwner makes IsWorkspaceOwner say the caller is a member but not the
	// workspace owner, so only their own executions are visible (#611).
	notOwner      bool
	execErr       error
	exec          db.QueryExecution
	gotExecParams *db.GetQueryExecutionByIDAndWorkspaceParams
	cancelErr     error
	cancelResult  db.QueryExecution
	statements    []db.QueryStatement
}

func (f *fakeQuerier) IsWorkspaceOwner(context.Context, db.IsWorkspaceOwnerParams) (bool, error) {
	return !f.notOwner, nil
}

func (f *fakeQuerier) IsWorkspaceStructuralOwner(context.Context, db.IsWorkspaceStructuralOwnerParams) (bool, error) {
	return !f.notOwner, nil
}

func (f *fakeQuerier) GetWorkspaceMemberRole(context.Context, db.GetWorkspaceMemberRoleParams) (string, error) {
	switch {
	case !f.hasWorkspaceAccess:
		return "", nil
	case f.notOwner:
		return "editor", nil
	}
	return "admin", nil
}

func (f *fakeQuerier) CheckWorkspaceAccess(context.Context, db.CheckWorkspaceAccessParams) (bool, error) {
	return f.hasWorkspaceAccess, nil
}

func (f *fakeQuerier) GetQueryExecutionByIDAndWorkspace(_ context.Context, arg db.GetQueryExecutionByIDAndWorkspaceParams) (db.QueryExecution, error) {
	f.gotExecParams = &arg
	if f.execErr != nil {
		return db.QueryExecution{}, f.execErr
	}
	return f.exec, nil
}

func (f *fakeQuerier) CancelQueryExecution(context.Context, db.CancelQueryExecutionParams) (db.QueryExecution, error) {
	return f.cancelResult, f.cancelErr
}

func (f *fakeQuerier) ListQueryStatementsByWorkspace(context.Context, db.ListQueryStatementsByWorkspaceParams) ([]db.QueryStatement, error) {
	return f.statements, nil
}

const testUserID = "11111111-1111-1111-1111-111111111111"

func testContext() context.Context {
	return context.WithValue(context.Background(), auth.ContextKeyUserID, testUserID)
}

func execRequest() (PathId, openapi_types.UUID) {
	return PathId{0xAA}, openapi_types.UUID{0xBB}
}

// TestGetExecutionRejectsForeignWorkspace pins the leak fix: an execution that
// belongs to another workspace yields db.ErrNoRows from the scoped query, so
// the handler answers 404 instead of returning the foreign execution.
func TestGetExecutionRejectsForeignWorkspace(t *testing.T) {
	t.Parallel()
	fake := &fakeQuerier{hasWorkspaceAccess: true, execErr: db.ErrNoRows}
	h := testAPI(handlerFields{queries: fake, tx: directTx{q: fake}})
	wsID, execID := execRequest()

	resp, err := h.GetExecution(testContext(), GetExecutionRequestObject{Id: wsID, ExecutionId: execID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := resp.(GetExecution404JSONResponse); !ok {
		t.Fatalf("want 404 for a foreign execution, got %T", resp)
	}
	if fake.gotExecParams == nil {
		t.Fatal("scoped lookup was not called")
	}
	if got := fake.gotExecParams.WorkspaceID.Bytes[0]; got != byte(0xAA) {
		t.Fatalf("query workspace = %#x, want 0xaa (the request workspace must scope the lookup)", got)
	}
}

func TestGetExecutionRequiresWorkspaceAccess(t *testing.T) {
	t.Parallel()
	h := testAPI(handlerFields{queries: &fakeQuerier{hasWorkspaceAccess: false}})
	wsID, execID := execRequest()

	resp, err := h.GetExecution(testContext(), GetExecutionRequestObject{Id: wsID, ExecutionId: execID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := resp.(GetExecution401JSONResponse); !ok {
		t.Fatalf("want 401 without workspace access, got %T", resp)
	}
}

func TestGetExecutionReturnsOwnExecution(t *testing.T) {
	t.Parallel()
	h := testAPI(handlerFields{queries: &fakeQuerier{hasWorkspaceAccess: true}})
	wsID, execID := execRequest()

	resp, err := h.GetExecution(testContext(), GetExecutionRequestObject{Id: wsID, ExecutionId: execID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := resp.(GetExecution200JSONResponse); !ok {
		t.Fatalf("want 200 for own execution, got %T", resp)
	}
}

// TestGetExecutionHidesAnotherMembersExecution pins #611: a member who is not
// the workspace owner sees only their own executions.
func TestGetExecutionHidesAnotherMembersExecution(t *testing.T) {
	t.Parallel()
	fake := &fakeQuerier{
		hasWorkspaceAccess: true,
		notOwner:           true,
		exec:               db.QueryExecution{UserID: db.UUID{Bytes: [16]byte{0xCC}, Valid: true}},
	}
	h := testAPI(handlerFields{queries: fake, tx: directTx{q: fake}})
	wsID, execID := execRequest()

	resp, err := h.GetExecution(testContext(), GetExecutionRequestObject{Id: wsID, ExecutionId: execID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := resp.(GetExecution404JSONResponse); !ok {
		t.Fatalf("want 404 for another member's execution, got %T", resp)
	}
}

// TestGetExecutionShowsOwnExecutionToNonOwner: the creator still sees their own
// execution even without the workspace owner role (#611).
func TestGetExecutionShowsOwnExecutionToNonOwner(t *testing.T) {
	t.Parallel()
	me, err := uuidFromString(testUserID)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeQuerier{hasWorkspaceAccess: true, notOwner: true, exec: db.QueryExecution{UserID: me}}
	h := testAPI(handlerFields{queries: fake, tx: directTx{q: fake}})
	wsID, execID := execRequest()

	resp, err := h.GetExecution(testContext(), GetExecutionRequestObject{Id: wsID, ExecutionId: execID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := resp.(GetExecution200JSONResponse); !ok {
		t.Fatalf("want 200 for the caller's own execution, got %T", resp)
	}
}

func TestCancelExecutionCancelsRunning(t *testing.T) {
	t.Parallel()
	fake := &fakeQuerier{hasWorkspaceAccess: true, cancelResult: db.QueryExecution{Status: "cancelled"}}
	h := testAPI(handlerFields{queries: fake, tx: directTx{q: fake}, temporalClient: &fakeTemporalClient{}})
	wsID, execID := execRequest()

	resp, err := h.CancelExecution(testContext(), CancelExecutionRequestObject{Id: wsID, ExecutionId: execID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, ok := resp.(CancelExecution200JSONResponse)
	if !ok {
		t.Fatalf("want 200, got %T", resp)
	}
	if got.Status != "cancelled" {
		t.Fatalf("status = %q, want cancelled", got.Status)
	}
}

// TestCancelExecutionDoesNotOverrideCompletion pins the race fix: when the
// conditional cancel matches nothing (the query already finished), the handler
// returns the real terminal status instead of reporting cancelled.
func TestCancelExecutionDoesNotOverrideCompletion(t *testing.T) {
	t.Parallel()
	fake := &fakeQuerier{
		hasWorkspaceAccess: true,
		cancelErr:          db.ErrNoRows,
		exec:               db.QueryExecution{Status: "finished"},
	}
	h := testAPI(handlerFields{queries: fake, tx: directTx{q: fake}})
	wsID, execID := execRequest()

	resp, err := h.CancelExecution(testContext(), CancelExecutionRequestObject{Id: wsID, ExecutionId: execID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, ok := resp.(CancelExecution200JSONResponse)
	if !ok {
		t.Fatalf("want 200, got %T", resp)
	}
	if got.Status != "finished" {
		t.Fatalf("status = %q, want finished (the completion must win the race)", got.Status)
	}
}

func TestListStatementsReturns404ForForeignExecution(t *testing.T) {
	t.Parallel()
	h := testAPI(handlerFields{queries: &fakeQuerier{hasWorkspaceAccess: true, execErr: db.ErrNoRows}})
	wsID, execID := execRequest()

	resp, err := h.ListStatements(testContext(), ListStatementsRequestObject{Id: wsID, ExecutionId: execID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := resp.(ListStatements404JSONResponse); !ok {
		t.Fatalf("want 404 for a foreign execution, got %T", resp)
	}
}

// fakeRunQueryQuerier supports the RunQuery start-failure path: it answers the
// workspace and creates the running execution.
type fakeRunQueryQuerier struct {
	db.Querier
	exec         db.QueryExecution
	markStatuses []string
	workspace    db.Workspace
	targets      []db.ListWorkspaceTargetsRow
	created      []db.CreateQueryExecutionParams
	agentBound   bool
	// role is the caller's workspace role (#653); empty means editor.
	role string
	// agentKind is the calling agent's kind; empty means external.
	agentKind string
}

func (f *fakeRunQueryQuerier) GetAgentByID(_ context.Context, id db.UUID) (db.Agent, error) {
	kind := f.agentKind
	if kind == "" {
		kind = "external"
	}
	return db.Agent{ID: id, Kind: kind, Status: "active"}, nil
}

func (f *fakeRunQueryQuerier) GetWorkspaceMemberRole(context.Context, db.GetWorkspaceMemberRoleParams) (string, error) {
	if f.role == "" {
		return "editor", nil
	}
	return f.role, nil
}

func (f *fakeRunQueryQuerier) ListWorkspaceTargets(context.Context, db.UUID) ([]db.ListWorkspaceTargetsRow, error) {
	return f.targets, nil
}

func (f *fakeRunQueryQuerier) CheckWorkspaceAccess(context.Context, db.CheckWorkspaceAccessParams) (bool, error) {
	return true, nil
}

func (f *fakeRunQueryQuerier) GetWorkspaceByID(context.Context, db.UUID) (db.Workspace, error) {
	return f.workspace, nil
}

func (f *fakeRunQueryQuerier) AgentWorkspaceBound(context.Context, db.AgentWorkspaceBoundParams) (bool, error) {
	return f.agentBound, nil
}

func (f *fakeRunQueryQuerier) CreateQueryExecution(_ context.Context, p db.CreateQueryExecutionParams) (db.QueryExecution, error) {
	f.created = append(f.created, p)
	return f.exec, nil
}

func (f *fakeRunQueryQuerier) UpdateQueryExecution(_ context.Context, arg db.UpdateQueryExecutionParams) (db.QueryExecution, error) {
	f.markStatuses = append(f.markStatuses, arg.Status)
	return f.exec, nil
}

// fakeTemporalClient lets a test make ExecuteWorkflow fail at start or accept
// CancelWorkflow without a real Temporal server.
type fakeTemporalClient struct {
	client.Client
	startErr error
	started  []any // the args of the last ExecuteWorkflow
	// startedID is the workflow id of the last ExecuteWorkflow.
	startedID string
}

func (f *fakeTemporalClient) ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, wf any, args ...any) (client.WorkflowRun, error) {
	f.started = args
	f.startedID = options.ID
	return nil, f.startErr
}

func (f *fakeTemporalClient) CancelWorkflow(ctx context.Context, workflowID, runID string) error {
	return nil
}

// TestRunQuery_WorkflowStartFailureFailsRow pins the orphan-row fix: when the
// workflow cannot start, the running execution row is failed instead of stuck.
func TestRunQuery_WorkflowStartFailureFailsRow(t *testing.T) {
	t.Parallel()
	fake := &fakeRunQueryQuerier{
		exec:    db.QueryExecution{ID: db.UUID{Bytes: [16]byte{0xBB}, Valid: true}, Status: "running"},
		targets: []db.ListWorkspaceTargetsRow{targetRow(1, 1, "trino", true)},
	}
	h := testAPI(handlerFields{
		queries: fake, tx: directTx{q: fake},
		settings:       SettingsFromConfig(&config.Config{StatementTimeout: 30 * time.Minute}),
		temporalClient: &fakeTemporalClient{startErr: errors.New("temporal down")},
		kinds:          testKinds(t, nil),
		dialects:       dialect.NewRegistry(),
	})

	_, err := h.RunQuery(testContext(), RunQueryRequestObject{
		Id:   PathId{0xAA},
		Body: &RunQueryJSONRequestBody{Sql: "SELECT 1"},
	})
	if err == nil {
		t.Fatal("expected an error when the workflow fails to start")
	}

	if len(fake.markStatuses) != 1 || fake.markStatuses[0] != "failed" {
		t.Fatalf("execution row mark statuses = %v, want [failed]", fake.markStatuses)
	}
}

type handlesQuerier struct {
	*fakeQuerier
	rows []db.ListRunningStatementHandlesRow
}

func (q *handlesQuerier) ListRunningStatementHandles(context.Context, db.UUID) ([]db.ListRunningStatementHandlesRow, error) {
	return q.rows, nil
}

// cancelRecorder is an engine that records Cancel calls.
type cancelRecorder struct {
	queryengine.Engine
	handles []queryengine.QueryHandle
}

func (c *cancelRecorder) Cancel(_ context.Context, h queryengine.QueryHandle) error {
	c.handles = append(c.handles, h)
	return nil
}

// TestCancelExecutionCancelsOnTheEngine: the running statement is also
// cancelled through its persisted handle, so a dead worker cannot leave it
// running.
func TestCancelExecutionCancelsOnTheEngine(t *testing.T) {
	t.Parallel()
	q := &handlesQuerier{
		fakeQuerier: &fakeQuerier{hasWorkspaceAccess: true, cancelResult: db.QueryExecution{ID: db.UUID{Bytes: [16]byte{0xBB}, Valid: true}, Status: "cancelled"}},
		rows:        []db.ListRunningStatementHandlesRow{{Position: 1, QueryHandle: []byte(`{"engine_id":"e","query_id":"20260101_000000_00001_abcde"}`)}},
	}
	rec := &cancelRecorder{}
	h := testAPI(handlerFields{queries: q, tx: directTx{q: q}, temporalClient: &fakeTemporalClient{}, engines: fixedEngines{rec}})
	wsID, execID := execRequest()
	if _, err := h.CancelExecution(testContext(), CancelExecutionRequestObject{Id: wsID, ExecutionId: execID}); err != nil {
		t.Fatal(err)
	}
	if len(rec.handles) != 1 || rec.handles[0].QueryID != "20260101_000000_00001_abcde" {
		t.Fatalf("engine cancels = %+v", rec.handles)
	}
}

// TestResultReadFailed: a stored result that is gone answers 404, which no retry
// can change; any other storage failure stays an error so a transient one can be
// retried (#1298).
func TestResultReadFailed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		err      error
		wantGone bool
	}{
		{name: "object gone", err: fmt.Errorf("s3 get stat: %w", storage.ErrNotFound), wantGone: true},
		{name: "object gone, wrapped twice", err: fmt.Errorf("read: %w", fmt.Errorf("s3: %w", storage.ErrNotFound)), wantGone: true},
		{name: "storage failure", err: errors.New("s3 get stat: connection reset")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := &QueryHandlers{core: &core{}}

			got, err := h.resultReadFailed(context.Background(), audit.Event{}, tt.err)

			if !tt.wantGone {
				if !errors.Is(err, tt.err) || got != nil {
					t.Fatalf("resultReadFailed() = (%v, %v), want the storage error returned", got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resultReadFailed() error = %v, want a 404 response", err)
			}
			notFound, ok := got.(GetStatementResults404JSONResponse)
			if !ok {
				t.Fatalf("resultReadFailed() = %T, want GetStatementResults404JSONResponse", got)
			}
			if notFound.Code != ErrorCodeResultsExpired {
				t.Errorf("code = %q, want %q", notFound.Code, ErrorCodeResultsExpired)
			}
		})
	}
}
