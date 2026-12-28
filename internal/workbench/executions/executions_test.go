package executions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/temporal/workflows"
	"github.com/maltzsama/baleia/internal/workload"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

func newID() db.UUID { return db.UUID{Bytes: uuid.New(), Valid: true} }

type fakeStore struct {
	execs   map[[16]byte]db.QueryExecution
	handles []db.ListRunningStatementHandlesRow
	owner   bool
	// capacities is what ListEngineQueueCapacities returns.
	capacities []db.EngineQueueCapacity
	// engineClass is the class of every engine; "" is federated.
	engineClass string
	// rules is what ListWorkloadRules returns.
	rules []db.WorkloadRule
	// lastCreate is the CreateQueryExecution the service sent.
	lastCreate db.CreateQueryExecutionParams
	// lastHistory is the query History sent.
	lastHistory db.ListExecutionHistoryParams
	history     []db.ListExecutionHistoryRow
}

func newStore() *fakeStore { return &fakeStore{execs: map[[16]byte]db.QueryExecution{}} }

func (f *fakeStore) CreateQueryExecution(_ context.Context, arg db.CreateQueryExecutionParams) (db.QueryExecution, error) {
	f.lastCreate = arg
	e := db.QueryExecution{ID: newID(), WorkspaceID: arg.WorkspaceID, UserID: arg.UserID, Status: arg.Status, Sql: arg.Sql, EngineID: arg.EngineID, TargetSchema: arg.TargetSchema, AgentID: arg.AgentID}
	f.execs[e.ID.Bytes] = e
	return e, nil
}

func (f *fakeStore) UpdateQueryExecution(_ context.Context, arg db.UpdateQueryExecutionParams) (db.QueryExecution, error) {
	e := f.execs[arg.ID.Bytes]
	e.Status = arg.Status
	f.execs[arg.ID.Bytes] = e
	return e, nil
}

func (f *fakeStore) GetQueryExecutionByIDAndWorkspace(_ context.Context, arg db.GetQueryExecutionByIDAndWorkspaceParams) (db.QueryExecution, error) {
	if e, ok := f.execs[arg.ID.Bytes]; ok && e.WorkspaceID == arg.WorkspaceID {
		return e, nil
	}
	return db.QueryExecution{}, db.ErrNoRows
}

func (f *fakeStore) CancelQueryExecution(_ context.Context, arg db.CancelQueryExecutionParams) (db.QueryExecution, error) {
	e, ok := f.execs[arg.ID.Bytes]
	if !ok || e.WorkspaceID != arg.WorkspaceID || e.Status != "running" {
		return db.QueryExecution{}, db.ErrNoRows
	}
	e.Status = "cancelled"
	f.execs[arg.ID.Bytes] = e
	return e, nil
}

func (f *fakeStore) FailQueryExecution(_ context.Context, arg db.FailQueryExecutionParams) (db.QueryExecution, error) {
	e, ok := f.execs[arg.ID.Bytes]
	if !ok {
		return db.QueryExecution{}, db.ErrNoRows
	}
	e.Status = "failed"
	if arg.ErrorCode != nil {
		e.ErrorCode = arg.ErrorCode
	}
	f.execs[arg.ID.Bytes] = e
	return e, nil
}

func (f *fakeStore) ListRunningStatementHandles(context.Context, db.UUID) ([]db.ListRunningStatementHandlesRow, error) {
	return f.handles, nil
}

func (f *fakeStore) ListExecutionHistory(_ context.Context, arg db.ListExecutionHistoryParams) ([]db.ListExecutionHistoryRow, error) {
	f.lastHistory = arg
	if int(arg.Lim) < len(f.history) {
		return f.history[:arg.Lim], nil
	}
	return f.history, nil
}

func (f *fakeStore) IsWorkspaceStructuralOwner(context.Context, db.IsWorkspaceStructuralOwnerParams) (bool, error) {
	return f.owner, nil
}

func (f *fakeStore) ListQueryStatementsByWorkspace(context.Context, db.ListQueryStatementsByWorkspaceParams) ([]db.QueryStatement, error) {
	return []db.QueryStatement{{Position: 0}}, nil
}

func (f *fakeStore) GetQueryStatementByPosition(context.Context, db.GetQueryStatementByPositionParams) (db.QueryStatement, error) {
	return db.QueryStatement{}, db.ErrNoRows
}

func (f *fakeStore) ListEngineQueueCapacities(context.Context, db.UUID) ([]db.EngineQueueCapacity, error) {
	return f.capacities, nil
}

func (f *fakeStore) ListWorkloadRules(context.Context) ([]db.WorkloadRule, error) {
	return f.rules, nil
}

func (f *fakeStore) GetEngineByID(_ context.Context, id db.UUID) (db.Engine, error) {
	return db.Engine{ID: id, Class: cmp.Or(f.engineClass, "federated")}, nil
}

func (f *fakeStore) ListWorkspaceTargets(context.Context, db.UUID) ([]db.ListWorkspaceTargetsRow, error) {
	return nil, nil
}

type fakeWorkflows struct {
	started []workflows.QueryExecutionInput
	// admissions are the states admission workflows started with.
	admissions []workflows.AdmissionState
	ids        []string
	startErr   error
	cancelled  []string
	cancelErr  error
}

func (w *fakeWorkflows) ExecuteWorkflow(_ context.Context, o client.StartWorkflowOptions, _ any, args ...any) (client.WorkflowRun, error) {
	if w.startErr != nil {
		return nil, w.startErr
	}
	w.ids = append(w.ids, o.ID)
	// The admission workflow starts with an engine id, not an input.
	if in, ok := args[0].(workflows.QueryExecutionInput); ok {
		w.started = append(w.started, in)
	}
	if len(args) == 2 {
		if state, ok := args[1].(workflows.AdmissionState); ok {
			w.admissions = append(w.admissions, state)
		}
	}
	return nil, nil
}

func (w *fakeWorkflows) CancelWorkflow(_ context.Context, id, _ string) error {
	w.cancelled = append(w.cancelled, id)
	return w.cancelErr
}

// fakeEngine records the handles it was asked to cancel.
type fakeEngine struct {
	queryengine.Engine
	cancelled []string
}

func (e *fakeEngine) Cancel(_ context.Context, h queryengine.QueryHandle) error {
	e.cancelled = append(e.cancelled, h.QueryID)
	return nil
}

type fakeEngines struct{ e *fakeEngine }

func (f fakeEngines) Get(context.Context, db.UUID) (queryengine.Engine, error) { return f.e, nil }
func (f fakeEngines) DefaultTrino(context.Context) (queryengine.Engine, error) { return f.e, nil }

func setup() (*Service, *fakeStore, *fakeWorkflows, *fakeEngine) {
	st, wf, eng := newStore(), &fakeWorkflows{}, &fakeEngine{}
	return New(st, wf, fakeEngines{eng}, dialect.NewRegistry(), Config{}), st, wf, eng
}

func TestStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, st, wf, _ := setup()
	ws := newID()
	e, err := s.Start(ctx, Run{
		WorkspaceID: ws, UserID: newID(), SQL: "select 1",
		Target:    queryengine.Target{EngineKind: "postgresql", EngineID: newID(), Schema: "public"},
		RequestID: "req-1",
	})
	if err != nil || e.Status != "running" {
		t.Fatalf("Start = %+v, %v", e, err)
	}
	if len(wf.started) != 1 || wf.ids[0] != WorkflowID(e.ID) {
		t.Fatalf("workflows = %v", wf.ids)
	}
	in := wf.started[0]
	if in.Dialect != dialect.PostgreSQL || in.SQL != "select 1" || in.RequestID != "req-1" || in.ExecutionID != uuid.UUID(e.ID.Bytes).String() {
		t.Errorf("input = %+v", in)
	}
	if st.execs[e.ID.Bytes].TargetSchema == nil || *st.execs[e.ID.Bytes].TargetSchema != "public" {
		t.Error("the resolved target is recorded with the execution")
	}

	// A kind without a dialect splits as Trino.
	if _, err := s.Start(ctx, Run{WorkspaceID: ws, Target: queryengine.Target{EngineKind: "unknown"}}); err != nil {
		t.Fatal(err)
	}
	if wf.started[1].Dialect != dialect.Trino {
		t.Errorf("dialect = %q, want trino by default", wf.started[1].Dialect)
	}
}

func TestStart_RecordsWorkloadClassWhenEnabled(t *testing.T) {
	t.Parallel()
	st, wf := newStore(), &fakeWorkflows{}
	s := New(st, wf, fakeEngines{&fakeEngine{}}, dialect.NewRegistry(), Config{WorkloadEnabled: true})
	if _, err := s.Start(context.Background(), Run{
		WorkspaceID: newID(),
		SQL:         "select 1",
		Target:      queryengine.Target{EngineKind: "trino", EngineID: newID()},
		Origin:      workload.OriginAgent,
	}); err != nil {
		t.Fatal(err)
	}
	if st.lastCreate.QueueClass == nil || *st.lastCreate.QueueClass != string(queryengine.ClassBackground) {
		t.Errorf("queue_class = %v, want background", st.lastCreate.QueueClass)
	}
	if st.lastCreate.QueueReason == nil || *st.lastCreate.QueueReason != "origin:agent" {
		t.Errorf("queue_reason = %v, want origin:agent", st.lastCreate.QueueReason)
	}
	if len(wf.started) != 1 || wf.started[0].Class != queryengine.ClassBackground {
		t.Errorf("workflow class = %+v", wf.started)
	}
}

func TestStart_NoWorkloadClassWhenDisabled(t *testing.T) {
	t.Parallel()
	st, wf := newStore(), &fakeWorkflows{}
	s := New(st, wf, fakeEngines{&fakeEngine{}}, dialect.NewRegistry(), Config{})
	if _, err := s.Start(context.Background(), Run{
		WorkspaceID: newID(),
		SQL:         "select 1",
		Target:      queryengine.Target{EngineKind: "trino", EngineID: newID()},
		Origin:      workload.OriginAgent,
	}); err != nil {
		t.Fatal(err)
	}
	if st.lastCreate.QueueClass != nil || st.lastCreate.QueueReason != nil {
		t.Errorf("queue columns written with the flag off: %v %v", st.lastCreate.QueueClass, st.lastCreate.QueueReason)
	}
	if wf.started[0].Class != queryengine.ClassInteractive {
		t.Errorf("workflow class = %q, want interactive", wf.started[0].Class)
	}
}

func TestStart_RuleSetsClassAndWeight(t *testing.T) {
	t.Parallel()
	st, wf := newStore(), &fakeWorkflows{}
	ruleID := newID()
	st.rules = []db.WorkloadRule{{
		ID:       ruleID,
		Position: 1,
		Enabled:  true,
		Match:    []byte(`{"origin":"editor"}`),
		Class:    string(queryengine.ClassHeavy),
		Weight:   3,
	}}
	s := New(st, wf, fakeEngines{&fakeEngine{}}, dialect.NewRegistry(), Config{WorkloadEnabled: true})
	if _, err := s.Start(context.Background(), Run{
		WorkspaceID: newID(),
		SQL:         "select 1",
		Target:      queryengine.Target{EngineKind: "trino", EngineID: newID()},
		Origin:      workload.OriginEditor,
	}); err != nil {
		t.Fatal(err)
	}
	if st.lastCreate.QueueClass == nil || *st.lastCreate.QueueClass != string(queryengine.ClassHeavy) {
		t.Errorf("queue_class = %v, want heavy", st.lastCreate.QueueClass)
	}
	wantReason := "rule:" + uuid.UUID(ruleID.Bytes).String()
	if st.lastCreate.QueueReason == nil || *st.lastCreate.QueueReason != wantReason {
		t.Errorf("queue_reason = %v, want %q", st.lastCreate.QueueReason, wantReason)
	}
	if wf.started[0].Class != queryengine.ClassHeavy || wf.started[0].Weight != 3 {
		t.Errorf("workflow class/weight = %q/%d, want heavy/3", wf.started[0].Class, wf.started[0].Weight)
	}
}

func TestStart_WorkflowFailureFailsTheRow(t *testing.T) {
	t.Parallel()
	s, st, wf, _ := setup()
	wf.startErr = errors.New("temporal down")
	if _, err := s.Start(context.Background(), Run{WorkspaceID: newID()}); !errors.Is(err, wf.startErr) {
		t.Fatalf("Start = %v, want the start error", err)
	}
	for _, e := range st.execs {
		if e.Status != "failed" {
			t.Errorf("status = %q, want failed so it never stays running", e.Status)
		}
	}
}

func TestCancel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, st, wf, eng := setup()
	ws := newID()
	e, _ := s.Start(ctx, Run{WorkspaceID: ws, Target: queryengine.Target{EngineID: newID()}})
	handle, _ := json.Marshal(queryengine.QueryHandle{QueryID: "q-7"})
	st.handles = []db.ListRunningStatementHandlesRow{{QueryHandle: handle}}
	wf.cancelErr = serviceerror.NewNotFound("workflow already ended")

	got, cancelled, err := s.Cancel(ctx, ws, e.ID)
	if err != nil || !cancelled || got.Status != "cancelled" {
		t.Fatalf("Cancel = %q, %v, %v", got.Status, cancelled, err)
	}
	if len(wf.cancelled) != 1 || wf.cancelled[0] != WorkflowID(e.ID) {
		t.Errorf("workflow cancels = %v", wf.cancelled)
	}
	if len(eng.cancelled) != 1 || eng.cancelled[0] != "q-7" {
		t.Errorf("engine cancels = %v, want the persisted handle", eng.cancelled)
	}

	// Already terminal: nothing is cancelled, the current state comes back.
	got, cancelled, err = s.Cancel(ctx, ws, e.ID)
	if err != nil || cancelled || got.Status != "cancelled" {
		t.Errorf("second Cancel = %q, %v, %v", got.Status, cancelled, err)
	}
	if _, _, err := s.Cancel(ctx, newID(), e.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("foreign workspace = %v, want ErrNotFound", err)
	}
}

func TestStatements_ForeignExecutionIsNotFound(t *testing.T) {
	t.Parallel()
	s, _, _, _ := setup()
	if _, err := s.Statements(context.Background(), newID(), newID()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Statements = %v, want ErrNotFound", err)
	}
	if _, err := s.Statement(context.Background(), newID(), newID(), 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("Statement = %v, want ErrNotFound", err)
	}
}

func TestHistory_Visibility(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, st, _, _ := setup()
	me, other := newID(), newID()
	st.history = make([]db.ListExecutionHistoryRow, 3)

	// A member sees only their own, whatever user they ask for.
	page, err := s.History(ctx, Viewer{UserID: me}, db.ListExecutionHistoryParams{UserID: other}, 2)
	if err != nil || st.lastHistory.UserID != me {
		t.Fatalf("member filter = %v, %v; want forced to self", st.lastHistory.UserID, err)
	}
	if len(page.Rows) != 2 || !page.More || st.lastHistory.Lim != 3 {
		t.Errorf("page = %d rows, more %v, asked %d; want limit+1 to detect more", len(page.Rows), page.More, st.lastHistory.Lim)
	}

	// The owner sees everyone and may filter.
	st.owner = true
	if _, _ = s.History(ctx, Viewer{UserID: me}, db.ListExecutionHistoryParams{UserID: other}, 5); st.lastHistory.UserID != other {
		t.Error("the owner may filter by another user")
	}
	st.owner = false
	if _, _ = s.History(ctx, Viewer{UserID: me, Admin: true}, db.ListExecutionHistoryParams{}, 5); st.lastHistory.UserID.Valid {
		t.Error("an admin sees every execution")
	}
}

// TestStart_WithoutDialects: with no registry every script splits as Trino.
func TestStart_WithoutDialects(t *testing.T) {
	t.Parallel()
	st, wf := newStore(), &fakeWorkflows{}
	s := New(st, wf, nil, nil, Config{})
	if _, err := s.Start(context.Background(), Run{WorkspaceID: newID(), Target: queryengine.Target{EngineKind: "postgresql"}}); err != nil {
		t.Fatal(err)
	}
	if wf.started[0].Dialect != dialect.Trino {
		t.Errorf("dialect = %q, want trino", wf.started[0].Dialect)
	}
}

func TestCapacitiesForUsesEngineOverrides(t *testing.T) {
	t.Parallel()
	st := newStore()
	st.capacities = []db.EngineQueueCapacity{
		{Class: "interactive", MaxRunning: 1, MaxQueued: 10, QueueTimeoutMs: 300000},
	}
	s := New(st, &fakeWorkflows{}, fakeEngines{&fakeEngine{}}, dialect.NewRegistry(), Config{})

	_, resolved := s.capacitiesFor(context.Background(), db.Engine{ID: newID(), Class: "federated"})
	interactive := resolved[queryengine.ClassInteractive]
	if interactive.MaxRunning != 1 || interactive.MaxQueued != 10 || interactive.QueueTimeout != 300*time.Second {
		t.Errorf("interactive capacity = %+v, want the engine override", interactive)
	}
	// A row that leaves the runtime bound unset falls back to the class default.
	if interactive.RuntimeTimeout != 5*time.Minute {
		t.Errorf("interactive runtime = %s, want the 5m default", interactive.RuntimeTimeout)
	}
}

// TestStart_AdmissionFollowsTheEngineClass: the queues start with the defaults
// of the class stored on the engine, whatever its kind, as the API shows them
// (#1526).
func TestStart_AdmissionFollowsTheEngineClass(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ kind, class string }{
		{"trino", "federated"}, {"sqe", "federated"}, {"postgresql", "direct"},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			t.Parallel()
			st, wf := newStore(), &fakeWorkflows{}
			st.engineClass = tt.class
			s := New(st, wf, fakeEngines{&fakeEngine{}}, dialect.NewRegistry(), Config{WorkloadEnabled: true})
			if _, err := s.Start(context.Background(), Run{
				WorkspaceID: newID(), SQL: "select 1", Target: queryengine.Target{EngineKind: tt.kind, EngineID: newID()},
			}); err != nil {
				t.Fatal(err)
			}
			want := workflows.DefaultAdmissionCapacitiesFor(tt.class)
			if len(wf.admissions) != 1 || !reflect.DeepEqual(wf.admissions[0].Capacities, want) {
				t.Errorf("admission = %+v, want %+v", wf.admissions, want)
			}
		})
	}
}

func TestStart_AgentMaxConcurrentReachesWorkflow(t *testing.T) {
	t.Parallel()
	st, wf := newStore(), &fakeWorkflows{}
	s := New(st, wf, fakeEngines{&fakeEngine{}}, dialect.NewRegistry(), Config{WorkloadEnabled: true})
	if _, err := s.Start(context.Background(), Run{
		WorkspaceID:        newID(),
		SQL:                "select 1",
		Target:             queryengine.Target{EngineKind: "trino", EngineID: newID()},
		AgentMaxConcurrent: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if wf.started[0].AgentMaxConcurrent != 2 {
		t.Fatalf("workflow AgentMaxConcurrent = %d, want 2", wf.started[0].AgentMaxConcurrent)
	}
}
