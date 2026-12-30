package activities

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// stmtRow is one query_statements row of statementStore.
type stmtRow struct {
	id     db.UUID
	status string
	code   string
	handle []byte
	result string
	// What the statement recorded about itself (#1209, #1204).
	updated      *int64
	line, column *int32
	// effect is the data policy effect recorded when it started.
	effect *string
}

// statementStore keeps an execution's statements in memory with the same
// guarded transitions as the SQL queries.
type statementStore struct {
	db.Querier
	mu        sync.Mutex
	rows      map[int32]*stmtRow
	execKey   string
	handleErr error
}

func newStatementStore(n int) *statementStore {
	st := &statementStore{rows: map[int32]*stmtRow{}}
	for i := int32(1); i <= int32(n); i++ {
		st.rows[i] = &stmtRow{id: db.UUID{Bytes: [16]byte{byte(i)}, Valid: true}, status: "pending"}
	}
	return st
}

func (st *statementStore) status() []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]string, len(st.rows))
	for pos, r := range st.rows {
		out[pos-1] = r.status
	}
	return out
}

func (st *statementStore) row(pos int32) stmtRow {
	st.mu.Lock()
	defer st.mu.Unlock()
	return *st.rows[pos]
}

func (st *statementStore) GetQueryExecutionByID(_ context.Context, id db.UUID) (db.QueryExecution, error) {
	return db.QueryExecution{ID: id, WorkspaceID: db.UUID{Bytes: [16]byte{0xB1}, Valid: true}}, nil
}

func (st *statementStore) StartQueryStatement(_ context.Context, p db.StartQueryStatementParams) (int64, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if r := st.rows[p.Position]; r != nil && r.status == "pending" {
		r.status, r.effect = "running", p.PolicyEffect
		return 1, nil
	}
	return 0, nil
}

func (st *statementStore) ListQueryStatements(context.Context, db.UUID) ([]db.QueryStatement, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []db.QueryStatement
	for pos, r := range st.rows {
		out = append(out, db.QueryStatement{ID: r.id, Position: pos, Status: r.status})
	}
	return out, nil
}

func (st *statementStore) UpdateQueryStatement(_ context.Context, p db.UpdateQueryStatementParams) (db.QueryStatement, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, r := range st.rows {
		if r.id != p.ID {
			continue
		}
		if r.status != "running" {
			return db.QueryStatement{}, db.ErrNoRows
		}
		r.status = p.Status
		if p.ErrorCode != nil {
			r.code = *p.ErrorCode
		}
		if p.ResultKey != nil {
			r.result = *p.ResultKey
		}
		r.updated, r.line, r.column = p.UpdateCount, p.ErrorLine, p.ErrorColumn
		return db.QueryStatement{}, nil
	}
	return db.QueryStatement{}, db.ErrNoRows
}

func (st *statementStore) SetExecutionResult(_ context.Context, p db.SetExecutionResultParams) error {
	st.mu.Lock()
	st.execKey = *p.ResultKey
	st.mu.Unlock()
	return nil
}

func (st *statementStore) SetStatementQueryHandle(_ context.Context, p db.SetStatementQueryHandleParams) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if r := st.rows[p.Position]; r != nil && r.status == "running" {
		r.handle = p.QueryHandle
	}
	return st.handleErr
}

func (st *statementStore) SkipPendingStatements(context.Context, db.UUID) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, r := range st.rows {
		if r.status == "pending" {
			r.status = "skipped"
		}
	}
	return nil
}

func (st *statementStore) ListRunningStatementHandles(context.Context, db.UUID) ([]db.ListRunningStatementHandlesRow, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []db.ListRunningStatementHandlesRow
	for pos, r := range st.rows {
		if r.status == "running" && r.handle != nil {
			out = append(out, db.ListRunningStatementHandlesRow{Position: pos, QueryHandle: r.handle})
		}
	}
	return out, nil
}

func (st *statementStore) AbandonRunningStatements(_ context.Context, p db.AbandonRunningStatementsParams) ([]db.AbandonRunningStatementsRow, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []db.AbandonRunningStatementsRow
	for pos, r := range st.rows {
		if r.status == "running" {
			r.status = p.Status
			if p.ErrorCode != nil {
				r.code = *p.ErrorCode
			}
			out = append(out, db.AbandonRunningStatementsRow{Position: pos, QueryHandle: r.handle})
		}
	}
	return out, nil
}

// TestExecuteScript_UserSessionCarriesWorkspaceScope pins ADR 0018 §5 on the
// execution path: the session resolves the execution's workspace scope on the
// statement's engine, so the guard allows the workspace's catalog (#839).
func TestExecuteScript_UserSessionCarriesWorkspaceScope(t *testing.T) {
	otherEngine := db.UUID{Bytes: [16]byte{0xE2}, Valid: true}
	store := &scopeStore{
		statementStore: newStatementStore(1),
		targets: []db.ListWorkspaceTargetsRow{
			{EngineID: testEngineID, EngineCatalogName: "tpch_test", BindingEnabled: true, EngineEnabled: true, CatalogEnabled: true},
			{EngineID: otherEngine, EngineCatalogName: "elsewhere", BindingEnabled: true, EngineEnabled: true, CatalogEnabled: true},
		},
	}
	eng := &scopeEngine{fakeEngine: &fakeEngine{Engine: testTrino}}
	if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: eng, results: &fakeS3{}, cfg: testActivitiesConfig()},
		scriptParams("SELECT count(*) FROM tpch_test.tiny.nation")); err != nil {
		t.Fatal(err)
	}
	if eng.scopeErr != nil {
		t.Fatalf("scope: %v", eng.scopeErr)
	}
	if len(eng.scope) != 1 || eng.scope[0] != "tpch_test" {
		t.Fatalf("session scope = %v, want [tpch_test]", eng.scope)
	}
	// The scope is the execution's workspace, not the caller's or a default.
	if want := (db.UUID{Bytes: [16]byte{0xB1}, Valid: true}); store.workspace != want {
		t.Fatalf("scope resolved for workspace %v, want %v", store.workspace, want)
	}
}

// TestExecuteScript_ServiceSessionLeavesScopeOut: the service identity runs
// trusted, so the session carries no scope source and the activity does not
// read the execution for one (ADR 0018 §5, #839).
func TestExecuteScript_ServiceSessionLeavesScopeOut(t *testing.T) {
	store := &scopeStore{statementStore: newStatementStore(1)}
	eng := &scopeEngine{fakeEngine: &fakeEngine{Engine: testTrino}}
	p := scriptParams("SELECT 1")
	p.Identity = queryengine.Identity{}
	if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: eng, results: &fakeS3{}, cfg: testActivitiesConfig()}, p); err != nil {
		t.Fatal(err)
	}
	if eng.sourceSet {
		t.Fatal("the service identity must not carry a catalog scope source")
	}
	if store.workspace.Valid {
		t.Fatalf("the service identity must not resolve a workspace scope (got %v)", store.workspace)
	}
}

// scopeStore adds the workspace catalog scope to a statement store.
type scopeStore struct {
	*statementStore
	targets   []db.ListWorkspaceTargetsRow
	workspace db.UUID
}

func (s *scopeStore) ListWorkspaceTargets(_ context.Context, workspaceID db.UUID) ([]db.ListWorkspaceTargetsRow, error) {
	s.workspace = workspaceID
	return s.targets, nil
}

// scopeEngine resolves the session's scope the way the Trino adapter does
// before a request.
type scopeEngine struct {
	*fakeEngine
	scope     []string
	scopeErr  error
	sourceSet bool
}

func (s *scopeEngine) Get(context.Context, db.UUID) (queryengine.Engine, error) { return s, nil }

func (s *scopeEngine) OpenSession(ctx context.Context, spec queryengine.SessionSpec) (queryengine.Session, error) {
	s.sourceSet = spec.AllowedCatalogsSource != nil
	if spec.AllowedCatalogsSource != nil {
		s.scope, s.scopeErr = spec.AllowedCatalogsSource(ctx)
	}
	return s.fakeEngine.OpenSession(ctx, spec)
}

var testEngineID = db.UUID{Bytes: [16]byte{0xE1}, Valid: true}

func scriptParams(sqls ...string) ExecuteScriptParams {
	refs := make([]StatementRef, len(sqls))
	for i, s := range sqls {
		refs[i] = StatementRef{Position: int32(i + 1), SQL: s}
	}
	return ExecuteScriptParams{
		ExecutionID: testExecID,
		Target:      queryengine.Target{EngineID: testEngineID, EngineKind: "trino", EngineCatalog: "cat"},
		Identity:    queryengine.Identity{UserID: "u_1"},
		Statements:  refs,
		Timeout:     time.Minute,
		RequestID:   "req-1",
	}
}

// runScript runs ExecuteScript in a test activity environment.
func runScript(t *testing.T, a *Activities, p ExecuteScriptParams) (*ExecuteScriptResult, error) {
	t.Helper()
	before := defaultActivities
	t.Cleanup(func() { defaultActivities = before })
	defaultActivities = a
	ts := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	ts.RegisterActivityWithOptions(ExecuteScript, activity.RegisterOptions{Name: "ExecuteScript"})
	v, err := ts.ExecuteActivity(ExecuteScript, p)
	if err != nil {
		return nil, err
	}
	var r *ExecuteScriptResult
	if err := v.Get(&r); err != nil {
		t.Fatal(err)
	}
	return r, nil
}

// TestExecuteScript_SessionStatePersists: every statement of an execution
// runs on ONE session, so session state set by one statement is visible to
// the next (it would not be with a session per statement).
func TestExecuteScript_SessionStatePersists(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino}
	store := newStatementStore(2)
	r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()},
		scriptParams("SET x=42", "SELECT var x"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Statements) != 2 || r.Statements[1].Status != "finished" || r.Statements[1].RowCount != 1 {
		t.Fatalf("outcomes = %+v", r.Statements)
	}
	if fake.sessions != 1 || fake.closed != 1 {
		t.Fatalf("sessions opened/closed = %d/%d, want 1/1", fake.sessions, fake.closed)
	}
	if got := store.status(); got[0] != "finished" || got[1] != "finished" {
		t.Fatalf("statuses = %v", got)
	}
	if store.row(2).result == "" || store.execKey != store.row(2).result {
		t.Fatalf("the execution's result must be the last statement's: %q vs %q", store.execKey, store.row(2).result)
	}
	if store.row(1).result != "" {
		t.Fatalf("SET has no result set, got key %q", store.row(1).result)
	}
}

// TestExecuteScript_StopsOnFailure: statement 2 fails with its engine code,
// 3 and 4 never run and are skipped.
func TestExecuteScript_StopsOnFailure(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino, failOn: "SELECT 2"}
	store := newStatementStore(4)
	r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()},
		scriptParams("SELECT 1", "SELECT 2", "SELECT 3", "SELECT 4"))
	if err != nil {
		t.Fatal(err)
	}
	if got := store.status(); strings.Join(got, ",") != "finished,failed,skipped,skipped" {
		t.Fatalf("statuses = %v", got)
	}
	if code := store.row(2).code; code != string(queryengine.CodeSyntax) {
		t.Fatalf("error code = %q, want syntax", code)
	}
	if len(r.Statements) != 2 || r.Statements[1].ErrorCode != "syntax" || r.Statements[1].Error == "" {
		t.Fatalf("outcomes = %+v", r.Statements)
	}
	if len(fake.sqls) != 2 {
		t.Fatalf("statements sent to the engine = %v", fake.sqls)
	}
}

// TestExecuteScript_RecordsUpdateCount: what a write reports it affected is
// stored with the statement; zero is stored, and a count the engine did not
// report stays unset (#1209).
func TestExecuteScript_RecordsUpdateCount(t *testing.T) {
	zero, twelve := int64(0), int64(12)
	for _, tt := range []struct {
		name    string
		updated *int64
		want    *int64
	}{
		{"many", &twelve, &twelve},
		{"zero", &zero, &zero},
		{"not reported", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeEngine{Engine: testTrino, noColumns: true, updated: tt.updated}
			store := newStatementStore(1)
			if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()},
				scriptParams("DELETE FROM t")); err != nil {
				t.Fatal(err)
			}
			got := store.row(1).updated
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("update count = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestExecuteScript_RecordsEngineCodes: the codes of a distributed engine
// reach the statement, and none of them runs it again.
func TestExecuteScript_RecordsEngineCodes(t *testing.T) {
	for _, code := range []queryengine.ErrorCode{queryengine.CodeWorkerLost, queryengine.CodeAlreadyExists, queryengine.CodeNotSupported} {
		fake := &fakeEngine{Engine: testTrino, err: queryengine.NewError(code, "fake", "", "m")}
		r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()},
			scriptParams("SELECT 1"))
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Statements[0].ErrorCode; got != string(code) || len(fake.sqls) != 1 {
			t.Errorf("error code = %q after %d attempts, want %s after one", got, len(fake.sqls), code)
		}
	}
}

// TestExecuteScript_RecordsErrorPosition: the position the engine reported for
// a failure is stored with the statement; half a position is not (#1204).
func TestExecuteScript_RecordsErrorPosition(t *testing.T) {
	for _, tt := range []struct {
		name         string
		err          error
		line, column int32
	}{
		{"reported", queryengine.NewError(queryengine.CodeNotFound, "fake", "COLUMN_NOT_FOUND", "m").WithPosition(2, 8), 2, 8},
		{"not reported", queryengine.NewError(queryengine.CodeNotFound, "fake", "", "m"), 0, 0},
		{"a line without a column", &queryengine.Error{Code: queryengine.CodeNotFound, Message: "m", Line: 2}, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeEngine{Engine: testTrino, err: tt.err}
			store := newStatementStore(1)
			if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()},
				scriptParams("SELECT regionn FROM t")); err != nil {
				t.Fatal(err)
			}
			row := store.row(1)
			if row.status != "failed" {
				t.Fatalf("status = %s", row.status)
			}
			if tt.line == 0 {
				if row.line != nil || row.column != nil {
					t.Errorf("position = %v:%v, want none", row.line, row.column)
				}
				return
			}
			if row.line == nil || row.column == nil || *row.line != tt.line || *row.column != tt.column {
				t.Errorf("position = %v:%v, want %d:%d", row.line, row.column, tt.line, tt.column)
			}
		})
	}
}

// TestPositive: a position is stored whole or not at all.
func TestPositive(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		v, other int
		want     bool
	}{
		{"both set", 2, 8, true},
		{"no column", 2, 0, false},
		{"no line", 0, 8, false},
		{"neither", 0, 0, false},
		{"negative", -1, 8, false},
		{"too large to store", math.MaxInt32 + 1, 8, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := positive(tt.v, tt.other)
			if (got != nil) != tt.want || (got != nil && int(*got) != tt.v) {
				t.Errorf("positive(%d, %d) = %v, want set=%v", tt.v, tt.other, got, tt.want)
			}
		})
	}
}

// TestExecuteScript_RunsOnTarget: the session is opened on the target's
// engine with its catalog, schema, read-only flag and identity.
func TestExecuteScript_RunsOnTarget(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino}
	p := scriptParams("SELECT 1")
	p.Target.EngineCatalog, p.Target.Schema, p.Target.ReadOnly = "sales", "eu", true
	if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()}, p); err != nil {
		t.Fatal(err)
	}
	if len(fake.gotEngine) != 1 || fake.gotEngine[0] != "e1000000-0000-0000-0000-000000000000" {
		t.Fatalf("engines asked for = %v", fake.gotEngine)
	}
	spec := fake.lastSpec
	if spec.Catalog != "sales" || len(spec.Schema) != 1 || spec.Schema[0] != "eu" || !spec.ReadOnly || spec.Identity.UserID != "u_1" || spec.Tags.ExecutionID != testExecID {
		t.Fatalf("session spec = %+v", spec)
	}
}

// TestExecuteScript_AgentSessionTag: an agent execution carries its agent id
// and is tagged as an agent session (#59).
func TestExecuteScript_AgentSessionTag(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino}
	p := scriptParams("SELECT 1")
	p.Target.ReadOnly = true
	p.Identity.AgentID = "a-1"
	if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()}, p); err != nil {
		t.Fatal(err)
	}
	spec := fake.lastSpec
	if spec.Identity.AgentID != "a-1" || spec.Tags.Source != "agent" || !spec.ReadOnly {
		t.Fatalf("session spec = %+v", spec)
	}
}

// TestExecuteScript_NoEngineFailsFirst: a target without an engine never
// falls back to a default engine; the first statement fails, the rest skip.
func TestExecuteScript_NoEngineFailsFirst(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino}
	store := newStatementStore(2)
	p := scriptParams("SELECT 1", "SELECT 2")
	p.Target.EngineID = db.UUID{}
	if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()}, p); err != nil {
		t.Fatal(err)
	}
	if got := store.status(); strings.Join(got, ",") != "failed,skipped" {
		t.Fatalf("statuses = %v", got)
	}
	if len(fake.gotEngine) != 0 {
		t.Fatalf("no engine may be looked up: %v", fake.gotEngine)
	}
}

// TestExecuteScript_HeartbeatsHandle: the heartbeat carries the running
// statement's position and engine handle as soon as it is known, and the
// handle is persisted for cross-process cancel.
func TestExecuteScript_HeartbeatsHandle(t *testing.T) {
	store := newStatementStore(2)
	before := defaultActivities
	defer func() { defaultActivities = before }()
	defaultActivities = &Activities{dialects: dialect.NewRegistry(), store: store, engines: &fakeEngine{Engine: testTrino, assignID: true}, results: &fakeS3{}, cfg: testActivitiesConfig()}

	var mu sync.Mutex
	var beats []heartbeatDetails
	recordBefore := recordHeartbeat
	defer func() { recordHeartbeat = recordBefore }()
	recordHeartbeat = func(ctx context.Context, details ...any) {
		mu.Lock()
		beats = append(beats, details[0].(heartbeatDetails))
		mu.Unlock()
	}
	ts := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	ts.RegisterActivityWithOptions(ExecuteScript, activity.RegisterOptions{Name: "ExecuteScript"})
	if _, err := ts.ExecuteActivity(ExecuteScript, scriptParams("SELECT 1", "SELECT 2")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	withHandle := map[int32]bool{}
	for _, b := range beats {
		if b.Handle.QueryID == testQueryID {
			withHandle[b.Position] = true
		}
	}
	if !withHandle[1] || !withHandle[2] {
		t.Fatalf("heartbeats must carry each statement's handle: %+v", beats)
	}
	var h queryengine.QueryHandle
	if err := json.Unmarshal(store.row(1).handle, &h); err != nil || h.QueryID != testQueryID {
		t.Fatalf("persisted handle = %s", store.row(1).handle)
	}
}

// TestExecuteScript_HeartbeatsWhileBlocked: an engine that blocks without
// reporting progress (a direct database) still heartbeats.
func TestExecuteScript_HeartbeatsWhileBlocked(t *testing.T) {
	intervalBefore := heartbeatInterval
	heartbeatInterval = 10 * time.Millisecond
	defer func() { heartbeatInterval = intervalBefore }()
	before := defaultActivities
	defer func() { defaultActivities = before }()
	defaultActivities = &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: &fakeEngine{Engine: testTrino, block: 200 * time.Millisecond}, results: &fakeS3{}, cfg: testActivitiesConfig()}

	var mu sync.Mutex
	beats := 0
	recordBefore := recordHeartbeat
	defer func() { recordHeartbeat = recordBefore }()
	recordHeartbeat = func(ctx context.Context, details ...any) {
		mu.Lock()
		beats++
		mu.Unlock()
		recordBefore(ctx, details...)
	}
	ts := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	ts.RegisterActivityWithOptions(ExecuteScript, activity.RegisterOptions{Name: "ExecuteScript"})
	if _, err := ts.ExecuteActivity(ExecuteScript, scriptParams("SELECT 1")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if beats < 5 {
		t.Fatalf("heartbeats while blocked = %d, want several", beats)
	}
}

// TestExecuteScript_RetriesOnlyBeforeHandle pins the duplicate-run fix: a
// transport failure before the engine accepted the statement is retried with
// a bounded backoff, never after a handle exists.
func TestExecuteScript_RetriesOnlyBeforeHandle(t *testing.T) {
	backoffBefore := statementTransportBackoff
	statementTransportBackoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { statementTransportBackoff = backoffBefore }()

	fake := &fakeEngine{Engine: testTrino, err: queryengine.NewError(queryengine.CodeUnavailable, "trino", "", "connection refused")}
	store := newStatementStore(1)
	r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()}, scriptParams("INSERT INTO t VALUES (1)"))
	if err != nil {
		t.Fatal(err)
	}
	if fake.callCount != 4 { // initial + 3 bounded retries
		t.Fatalf("attempts = %d, want 4", fake.callCount)
	}
	if r.Statements[0].ErrorCode != string(queryengine.CodeUnavailable) {
		t.Fatalf("outcome = %+v", r.Statements[0])
	}

	fake = &fakeEngine{Engine: testTrino, assignID: true, err: queryengine.NewError(queryengine.CodeUnavailable, "trino", "", "connection reset")}
	if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: fake, cfg: testActivitiesConfig()}, scriptParams("INSERT INTO t VALUES (1)")); err != nil {
		t.Fatal(err)
	}
	if fake.callCount != 1 {
		t.Fatalf("a statement with a handle must not be retried: %d attempts", fake.callCount)
	}

	fake = &fakeEngine{Engine: testTrino, assignID: true, noID: true, err: queryengine.NewError(queryengine.CodeUnavailable, "flightsql", "", "connection reset")}
	if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: fake, cfg: testActivitiesConfig()}, scriptParams("INSERT INTO t VALUES (1)")); err != nil {
		t.Fatal(err)
	}
	if fake.callCount != 1 {
		t.Fatalf("a started statement without a query id must not be retried: %d attempts", fake.callCount)
	}
}

// TestExecuteScript_Truncates: crossing the row cap stops the stream, cancels
// the statement and stores a truncated (not failed) result.
func TestExecuteScript_Truncates(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino, assignID: true, deliver: 5}
	r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: fake, results: &fakeS3{},
		cfg: &config.Config{ResultMaxRows: 2, ResultMaxBytes: 1 << 20}}, scriptParams("SELECT 1"))
	if err != nil {
		t.Fatal(err)
	}
	o := r.Statements[0]
	if o.Status != "finished" || !o.Truncated || o.RowCount != 2 || o.Error != "" {
		t.Fatalf("outcome = %+v", o)
	}
	if fake.killCalls == 0 {
		t.Fatal("the over-cap statement must be cancelled")
	}
}

// TestExecuteScript_TruncatesOnBytes: the byte cap counts what was written
// to the stored stream.
func TestExecuteScript_TruncatesOnBytes(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino, assignID: true, deliver: 50}
	r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: fake, results: &fakeS3{},
		cfg: &config.Config{ResultMaxRows: 1000, ResultMaxBytes: 1024}}, scriptParams("SELECT 1"))
	if err != nil {
		t.Fatal(err)
	}
	o := r.Statements[0]
	if !o.Truncated || o.RowCount == 0 || o.RowCount >= 50 || o.Error != "" {
		t.Fatalf("outcome = %+v", o)
	}
}

// TestExecuteScript_DDLNoUpload: statements without a result schema upload
// nothing and carry no result key.
func TestExecuteScript_DDLNoUpload(t *testing.T) {
	s3 := &fakeS3{}
	r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: &fakeEngine{Engine: testTrino, noColumns: true}, results: s3, cfg: testActivitiesConfig()},
		scriptParams("CREATE TABLE x (a int)"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Statements[0].ResultKey != "" || s3.uploadCalls != 0 {
		t.Fatalf("DDL stored a result: %+v, %d uploads", r.Statements[0], s3.uploadCalls)
	}
}

// TestExecuteScript_UploadFailureFails: a failed upload fails the statement,
// never finishes it without a result.
func TestExecuteScript_UploadFailureFails(t *testing.T) {
	store := newStatementStore(2)
	r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: &fakeEngine{Engine: testTrino, assignID: true}, results: &fakeS3{err: errors.New("s3 down")}, cfg: testActivitiesConfig()},
		scriptParams("SELECT 1", "SELECT 2"))
	if err != nil {
		t.Fatal(err)
	}
	o := r.Statements[0]
	if o.Status != "failed" || !strings.Contains(o.Error, "store results") || o.ResultKey != "" {
		t.Fatalf("outcome = %+v", o)
	}
	if got := store.status(); strings.Join(got, ",") != "failed,skipped" {
		t.Fatalf("statuses = %v", got)
	}
}

// TestExecuteScript_ForbiddenStatement: the editor gate runs again before
// each statement (defense in depth) and fails it without reaching the engine.
func TestExecuteScript_ForbiddenStatement(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino}
	store := newStatementStore(1)
	if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()},
		scriptParams("CREATE CATALOG evil USING memory")); err != nil {
		t.Fatal(err)
	}
	if store.row(1).status != "failed" || store.row(1).code != codeEditorRejected || len(fake.sqls) != 0 {
		t.Fatalf("row = %+v, engine saw %v", store.row(1), fake.sqls)
	}
}

// scriptWorkflow runs ExecuteScript the way QueryExecutionWorkflowV3 does,
// so a test can cancel it through the workflow. The short heartbeat timeout
// makes the SDK send heartbeats (which deliver the cancel) without delay.
func scriptWorkflow(ctx workflow.Context, p ExecuteScriptParams) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
		HeartbeatTimeout:    100 * time.Millisecond,
		WaitForCancellation: true,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
	})
	return workflow.ExecuteActivity(ctx, ExecuteScript, p).Get(ctx, nil)
}

// TestExecuteScript_CancelUsesHandle: cancelling the workflow cancels the
// script, which asks the engine to stop the running statement by its handle,
// marks it cancelled and skips the rest.
func TestExecuteScript_CancelUsesHandle(t *testing.T) {
	// Cancellation reaches an activity through its next heartbeat.
	intervalBefore := heartbeatInterval
	heartbeatInterval = 10 * time.Millisecond
	defer func() { heartbeatInterval = intervalBefore }()
	fake := &fakeEngine{Engine: testTrino, assignID: true, block: time.Minute, started: make(chan struct{})}
	store := newStatementStore(2)
	before := defaultActivities
	defer func() { defaultActivities = before }()
	defaultActivities = &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()}

	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterWorkflow(scriptWorkflow)
	env.RegisterActivity(ExecuteScript)
	done := make(chan struct{})
	go func() {
		env.ExecuteWorkflow(scriptWorkflow, scriptParams("SELECT 1", "SELECT 2"))
		close(done)
	}()
	<-fake.started
	env.CancelWorkflow()
	<-done
	// The test environment resolves a cancelled activity at once; wait for
	// the activity's own cleanup (it closes the session last).
	deadline := time.Now().Add(5 * time.Second)
	for {
		fake.mu.Lock()
		closed := fake.closed
		fake.mu.Unlock()
		if closed == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	if got := store.status(); strings.Join(got, ",") != "cancelled,skipped" {
		t.Fatalf("statuses = %v", got)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.cancelled) != 1 || fake.cancelled[0].QueryID != testQueryID {
		t.Fatalf("engine cancels = %+v, want the running statement's handle", fake.cancelled)
	}
	if fake.closed != 1 {
		t.Fatalf("the session must be closed, closed=%d", fake.closed)
	}
}

// TestAbandonStatements_CancelsAndSkips: after a crash the statement still
// recorded as running is stopped on the engine by its persisted handle and
// ends interrupted; the rest are skipped. Running it twice changes nothing.
func TestAbandonStatements_CancelsAndSkips(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino}
	store := newStatementStore(3)
	store.rows[1].status = "finished"
	store.rows[2].status = "running"
	store.rows[2].handle = []byte(`{"engine_id":"e1","query_id":"q-2"}`)
	a := &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake}
	p := AbandonStatementsParams{ExecutionID: testExecID, EngineID: testEngineID, Status: "failed", ErrorCode: CodeInterrupted, Error: "interrupted"}
	ts := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	before := defaultActivities
	defer func() { defaultActivities = before }()
	defaultActivities = a
	ts.RegisterActivity(AbandonStatements)
	for range 2 {
		if _, err := ts.ExecuteActivity(AbandonStatements, p); err != nil {
			t.Fatal(err)
		}
	}
	if got := store.status(); strings.Join(got, ",") != "finished,failed,skipped" {
		t.Fatalf("statuses = %v", got)
	}
	if store.row(2).code != CodeInterrupted {
		t.Fatalf("code = %q", store.row(2).code)
	}
	if len(fake.cancelled) != 1 || fake.cancelled[0].QueryID != "q-2" {
		t.Fatalf("engine cancels = %+v", fake.cancelled)
	}
}

// TestExecuteScript_CancelledOnEngine: a statement the engine reports as
// cancelled (the cancel endpoint killed it by handle before the workflow's
// cancel arrived) ends cancelled, not failed, and the rest are skipped.
func TestExecuteScript_CancelledOnEngine(t *testing.T) {
	fake := &fakeEngine{Engine: testTrino, err: queryengine.NewError(queryengine.CodeCancelled, "trino", "ADMINISTRATIVELY_KILLED", "killed")}
	store := newStatementStore(2)
	r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()}, scriptParams("SELECT 1", "SELECT 2"))
	if err != nil {
		t.Fatal(err)
	}
	if got := store.status(); strings.Join(got, ",") != "cancelled,skipped" {
		t.Fatalf("statuses = %v", got)
	}
	if len(r.Statements) != 1 || r.Statements[0].Status != "cancelled" {
		t.Fatalf("outcomes = %+v", r.Statements)
	}
}

// TestExecuteScript_DeadlineIsTimeout: when the script's own deadline
// expires mid-statement, the statement ends failed/timeout (not cancelled),
// is stopped on the engine, the rest are skipped, and its partial result is
// not stored.
func TestExecuteScript_DeadlineIsTimeout(t *testing.T) {
	intervalBefore := heartbeatInterval
	heartbeatInterval = 10 * time.Millisecond
	defer func() { heartbeatInterval = intervalBefore }()
	fake := &fakeEngine{Engine: testTrino, assignID: true, beginThenBlock: true, block: time.Minute, started: make(chan struct{})}
	store := newStatementStore(2)
	s3 := &fakeS3{}
	before := defaultActivities
	defer func() { defaultActivities = before }()
	defaultActivities = &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: s3, cfg: testActivitiesConfig()}

	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterWorkflow(shortScriptWorkflow)
	env.RegisterActivity(ExecuteScript)
	env.ExecuteWorkflow(shortScriptWorkflow, scriptParams("SELECT 1", "SELECT 2"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		fake.mu.Lock()
		closed := fake.closed
		fake.mu.Unlock()
		if closed == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := store.status(); strings.Join(got, ",") != "failed,skipped" {
		t.Fatalf("statuses = %v", got)
	}
	if code := store.row(1).code; code != string(queryengine.CodeTimeout) {
		t.Fatalf("code = %q, want timeout", code)
	}
	fake.mu.Lock()
	cancels := len(fake.cancelled)
	fake.mu.Unlock()
	if cancels != 1 {
		t.Fatalf("engine cancels = %d, want 1", cancels)
	}
	s3.mu.Lock()
	defer s3.mu.Unlock()
	if len(s3.readErrs) != 1 || !errors.Is(s3.readErrs[0], errResultAborted) {
		t.Fatalf("the partial upload must fail, got %v", s3.readErrs)
	}
}

// shortScriptWorkflow runs ExecuteScript with a deadline shorter than the
// statement.
func shortScriptWorkflow(ctx workflow.Context, p ExecuteScriptParams) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 300 * time.Millisecond,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
	})
	return workflow.ExecuteActivity(ctx, ExecuteScript, p).Get(ctx, nil)
}

// TestExecuteScript_InteractiveReadsAnyCatalog: Baleia neither filters nor
// rewrites the statements it runs. A join across catalogs, a table
// created earlier in the same script and a table missing from the synced
// metadata all reach the engine, which decides (#649).
func TestExecuteScript_InteractiveReadsAnyCatalog(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		"SELECT * FROM iceberg.sales.orders o JOIN pg.public.customers c ON o.customer_id = c.id",
		"INSERT INTO sales.fresh SELECT 1",
		"SELECT * FROM other.not_synced",
	} {
		store := newStatementStore(1)
		fake := &fakeEngine{Engine: testTrino}
		p := scriptParams(sql)
		if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()}, p); err != nil {
			t.Fatalf("%q: %v", sql, err)
		}
		if got := store.status(); len(got) != 1 || got[0] != "finished" {
			t.Fatalf("%q: statement = %v, want finished", sql, got)
		}
		if len(fake.sqls) != 1 || fake.sqls[0] != sql {
			t.Fatalf("%q: the engine got %q, want the statement unchanged", sql, fake.sqls)
		}
	}
}

// agentRoleStore answers the role recheck of a queued agent run (#653).
type agentRoleStore struct {
	*statementStore
	kind, status, role string
	unbound            bool
	policy             string
}

func (s *agentRoleStore) AgentWorkspaceBound(context.Context, db.AgentWorkspaceBoundParams) (bool, error) {
	return !s.unbound, nil
}

func (s *agentRoleStore) GetQueryExecutionByID(_ context.Context, id db.UUID) (db.QueryExecution, error) {
	return db.QueryExecution{
		ID: id, AgentID: db.UUID{Bytes: [16]byte{0xA1}, Valid: true}, WorkspaceID: db.UUID{Bytes: [16]byte{0xB1}, Valid: true},
		TargetCatalogID: db.UUID{Bytes: [16]byte{0xD1}, Valid: true}, EngineID: db.UUID{Bytes: [16]byte{0xE1}, Valid: true},
	}, nil
}

func (s *agentRoleStore) GetAgentByID(_ context.Context, id db.UUID) (db.Agent, error) {
	policy := s.policy
	if policy == "" {
		policy = "{}"
	}
	return db.Agent{ID: id, OwnerID: db.UUID{Bytes: [16]byte{0xC1}, Valid: true}, Kind: s.kind, Status: s.status, Policy: []byte(policy)}, nil
}

func (s *agentRoleStore) GetWorkspaceMemberRole(context.Context, db.GetWorkspaceMemberRoleParams) (string, error) {
	return s.role, nil
}

// TestExecuteScript_AgentWriteRechecksRole (#653): an agent run submitted as
// a write opens a read-only session when, by the time it runs, its owner is
// no longer an editor, the agent is disabled, or it is the assistant.
func TestExecuteScript_AgentWriteRechecksRole(t *testing.T) {
	const (
		catalog = "d1000000-0000-0000-0000-000000000000"
		engine  = "e1000000-0000-0000-0000-000000000000"
	)
	cases := []struct {
		name, kind, status, role string
		unbound                  bool
		policy                   string
		readOnly                 bool
	}{
		{name: "still editor", kind: "external", status: "active", role: "editor"},
		{name: "allowed by the policy", kind: "external", status: "active", role: "editor", policy: `{"catalogs":["` + catalog + `"],"engines":["` + engine + `"]}`},
		{name: "demoted to viewer", kind: "external", status: "active", role: "viewer", readOnly: true},
		{name: "removed from workspace", kind: "external", status: "active", readOnly: true},
		{name: "agent disabled", kind: "external", status: "disabled", role: "admin", readOnly: true},
		{name: "assistant", kind: "assistant", status: "active", role: "admin", readOnly: true},
		{name: "unbound from workspace", kind: "external", status: "active", role: "editor", unbound: true, readOnly: true},
		{name: "catalog no longer allowed", kind: "external", status: "active", role: "editor", policy: `{"catalogs":["99999999-9999-9999-9999-999999999999"]}`, readOnly: true},
		{name: "engine no longer allowed", kind: "external", status: "active", role: "editor", policy: `{"engines":["99999999-9999-9999-9999-999999999999"]}`, readOnly: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeEngine{Engine: testTrino}
			p := scriptParams("INSERT INTO t VALUES (1)")
			p.Target.ReadOnly = false
			p.Identity.AgentID = "a-1"
			store := &agentRoleStore{statementStore: newStatementStore(1), kind: tc.kind, status: tc.status, role: tc.role, unbound: tc.unbound, policy: tc.policy}
			if _, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: store, engines: fake, results: &fakeS3{}, cfg: testActivitiesConfig()}, p); err != nil {
				t.Fatal(err)
			}
			if fake.lastSpec.ReadOnly != tc.readOnly {
				t.Fatalf("read-only = %t, want %t", fake.lastSpec.ReadOnly, tc.readOnly)
			}
		})
	}
}

// movingEngine opens sessions that USE catalog.schema moves, as Trino's do.
type movingEngine struct{ *fakeEngine }

func (e movingEngine) Get(context.Context, db.UUID) (queryengine.Engine, error) { return e, nil }

func (e movingEngine) OpenSession(ctx context.Context, spec queryengine.SessionSpec) (queryengine.Session, error) {
	s, err := e.fakeEngine.OpenSession(ctx, spec)
	return &movingSession{Session: s, catalog: spec.Catalog, schema: spec.Schema[0]}, err
}

type movingSession struct {
	queryengine.Session
	catalog, schema string
}

func (s *movingSession) Location() (catalog, schema string, ok bool) {
	return s.catalog, s.schema, true
}

func (s *movingSession) Execute(ctx context.Context, sql string, cb queryengine.Callbacks, sink queryengine.RecordSink) error {
	if to, ok := strings.CutPrefix(sql, "USE "); ok {
		s.catalog, s.schema, _ = strings.Cut(to, ".")
	}
	return s.Session.Execute(ctx, sql, cb, sink)
}

// TestExecuteScript_ReferencesFollowTheSession: each statement's tables are
// stored under the catalog and schema it ran with, not those the run started
// on (#1522).
func TestExecuteScript_ReferencesFollowTheSession(t *testing.T) {
	gdb := testdb.New(t)
	store := repo.New(gdb)
	ctx := context.Background()
	user := seedUser(t, gdb, "refs", "refs@script.test")
	conn := seedConnection(t, gdb, "refs-src", user)
	engine := seedEngine(t, gdb, "refs-e", seedConnection(t, gdb, "refs-eng", user), user)
	lake, _ := seedCatalogBinding(t, gdb, conn, engine, "lake")
	vault, _ := seedCatalogBinding(t, gdb, conn, engine, "vault")
	ungranted, _ := seedCatalogBinding(t, gdb, conn, engine, "ungranted")
	ws, err := store.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "refs", Type: "personal", PolarisCatalogName: "refs", OwnerUserID: user})
	if err != nil {
		t.Fatal(err)
	}
	for _, catalog := range []db.UUID{lake, vault} {
		if err := gdb.Create(&model.WorkspaceCatalogGrant{
			WorkspaceID: model.UUID(repo.UUIDString(ws.ID)), CatalogID: model.UUID(repo.UUIDString(catalog)),
			GrantedBy: model.UUID(repo.UUIDString(user)), GrantedAt: time.Now().UTC(),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec, err := store.CreateQueryExecution(ctx, db.CreateQueryExecutionParams{WorkspaceID: ws.ID, UserID: user, Status: "running", Sql: "script"})
	if err != nil {
		t.Fatal(err)
	}
	p := scriptParams(
		"SELECT * FROM orders",
		"SELECT * FROM vault.hr.people",
		"USE vault.sales",
		"SELECT * FROM orders",
		"SELECT * FROM ungranted.s.t",
		"USE ungranted.s",
		"SELECT * FROM t",
	)
	p.ExecutionID = repo.UUIDString(exec.ID)
	p.Target = queryengine.Target{EngineID: engine, EngineKind: "trino", EngineCatalog: "lake", CatalogID: lake, Schema: "s"}
	for _, st := range p.Statements {
		if _, err := store.CreateQueryStatement(ctx, db.CreateQueryStatementParams{ExecutionID: exec.ID, Position: st.Position, Sql: st.SQL, Status: "pending"}); err != nil {
			t.Fatal(err)
		}
	}
	a := &Activities{
		dialects: dialect.NewRegistry(), store: store, results: &fakeS3{}, cfg: testActivitiesConfig(),
		engines: movingEngine{&fakeEngine{Engine: testTrino, noColumns: true}},
	}
	res, err := runScript(t, a, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range res.Statements {
		if o.Status != "finished" {
			t.Fatalf("statement %d: %+v", o.Position, o)
		}
	}
	names := map[string]string{repo.UUIDString(lake): "lake", repo.UUIDString(vault): "vault", repo.UUIDString(ungranted): "ungranted"}
	var refs []model.StatementReference
	if err := gdb.Find(&refs).Error; err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(refs))
	for _, ref := range refs {
		got = append(got, names[string(*ref.CatalogID)]+"."+string(ref.Namespace)+"."+string(ref.TableNameValue))
	}
	slices.Sort(got)
	if want := []string{"lake.s.orders", "vault.hr.people", "vault.sales.orders"}; !slices.Equal(got, want) {
		t.Errorf("references = %v, want %v", got, want)
	}

	// The backfill leaves the indexed statements alone: it does not know where
	// the session was.
	left, err := store.ListStatementsForReferenceBackfill(ctx, db.ListStatementsForReferenceBackfillParams{Lim: 100})
	if err != nil {
		t.Fatal(err)
	}
	if want := len(p.Statements) - len(refs); len(left) != want {
		t.Errorf("the backfill lists %d statements, want the %d without references", len(left), want)
	}
	for _, row := range left {
		if strings.HasSuffix(row.Sql, "orders") || strings.HasSuffix(row.Sql, "people") {
			t.Errorf("the backfill lists the indexed %q", row.Sql)
		}
	}
}
