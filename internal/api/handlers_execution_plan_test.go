package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/fake"
)

// planEngine reports stages (or err) for any query, and remembers which one it was asked about.
type planEngine struct {
	queryengine.Engine
	stages queryengine.QueryStages
	err    error
	asked  *string
}

func (e planEngine) QueryStages(_ context.Context, queryID string) (queryengine.QueryStages, error) {
	if e.asked != nil {
		*e.asked = queryID
	}
	return e.stages, e.err
}

func i64(v int64) *int64 { return &v }

func planRequest(f *historyFixture, execution [16]byte, position int) GetStatementPlanRequestObject {
	return GetStatementPlanRequestObject{Id: f.ws, ExecutionId: execution, Position: position}
}

func TestStatementPlan_Available(t *testing.T) {
	t.Parallel()
	f := newHistoryFixture(t)
	execution := f.addExecution(t, f.owner, "finished", "SELECT 1", time.Now())
	setTarget(t, f, execution, "trino")
	addStatement(t, f, execution, "20261204_q1")
	var asked string
	f.h.engines = fixedEngines{planEngine{Engine: fake.New(fake.Options{}), asked: &asked, stages: queryengine.QueryStages{
		Truncated: true,
		Stages: []queryengine.QueryStage{
			{ID: "q.0", State: "FINISHED", Tasks: 1, CPUMs: i64(120)},
			{ID: "q.1", ParentID: "q.0", State: "FINISHED", Tasks: 3, CPUMs: i64(9000), SpilledBytes: i64(2 << 30),
				TaskCPUMsMin: i64(1000), TaskCPUMsMax: i64(7000), OperatorsTruncated: true,
				Operators: []queryengine.QueryOperator{{Type: "TableScanOperator", PlanNodeID: "1", CPUMs: i64(3000), InputRows: i64(3_000_000)}}},
		},
	}}}

	resp, err := f.h.GetStatementPlan(ctxAs(f.owner.String(), "member"), planRequest(f, execution, 1))
	if err != nil {
		t.Fatal(err)
	}
	got, ok := resp.(GetStatementPlan200JSONResponse)
	if !ok {
		t.Fatalf("response = %T", resp)
	}
	if asked != "20261204_q1" {
		t.Errorf("the engine was asked about %q, want the stored engine query id", asked)
	}
	if got.Availability != Available || got.Basis != Measured || got.Reason != nil || !got.StagesTruncated {
		t.Fatalf("plan = %+v", got)
	}
	if len(got.Stages) != 2 || got.Stages[0].ParentId != nil || got.Stages[1].ParentId == nil || *got.Stages[1].ParentId != "q.0" {
		t.Fatalf("stages = %+v", got.Stages)
	}
	scan := got.Stages[1]
	if scan.Measured.CpuMs == nil || *scan.Measured.CpuMs != 9000 || scan.Measured.SpilledBytes == nil || *scan.Measured.SpilledBytes != 2<<30 {
		t.Errorf("measures = %+v", scan.Measured)
	}
	if scan.Measured.TaskCpuMsMin == nil || *scan.Measured.TaskCpuMsMin != 1000 ||
		scan.Measured.TaskCpuMsMax == nil || *scan.Measured.TaskCpuMsMax != 7000 || !scan.OperatorsTruncated {
		t.Errorf("skew inputs = %+v", scan)
	}
	// What the engine did not report stays null: it is not zero.
	if got.Stages[0].Measured.PeakMemoryBytes != nil {
		t.Errorf("an unreported value must be null: %+v", got.Stages[0].Measured)
	}
	if len(scan.Operators) != 1 || scan.Operators[0].PlanNodeId == nil || scan.Operators[0].InputRows == nil || *scan.Operators[0].InputRows != 3_000_000 {
		t.Errorf("operators = %+v", scan.Operators)
	}
}

func TestStatementPlan_Unavailable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		engine  queryengine.Engine
		queryID string
		want    StatementPlanReason
	}{
		{"the engine reports no stages", fake.New(fake.Options{}), "q1", EngineUnsupported},
		{"the statement never reached the engine", planEngine{Engine: fake.New(fake.Options{})}, "", NoEngineQuery},
		{"the engine no longer keeps the run", planEngine{Engine: fake.New(fake.Options{}), err: queryengine.ErrQueryUnknown}, "q1", NotRetained},
		{"the engine keeps the run but reports no stages", planEngine{Engine: fake.New(fake.Options{})}, "q1", NoStages},
		{"the engine cannot be read", planEngine{Engine: fake.New(fake.Options{}), err: errors.New("down")}, "q1", EngineError},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newHistoryFixture(t)
			execution := f.addExecution(t, f.owner, "finished", "SELECT 1", time.Now())
			addStatement(t, f, execution, tt.queryID)
			f.h.engines = fixedEngines{tt.engine}
			resp, err := f.h.GetStatementPlan(ctxAs(f.owner.String(), "member"), planRequest(f, execution, 1))
			if err != nil {
				t.Fatal(err)
			}
			got, ok := resp.(GetStatementPlan200JSONResponse)
			if !ok {
				t.Fatalf("an engine without stages is an answer, not an error: %T", resp)
			}
			if got.Availability != Unavailable || got.Reason == nil || *got.Reason != tt.want || len(got.Stages) != 0 || got.Basis != Measured {
				t.Errorf("plan = %+v, want unavailable (%s)", got, tt.want)
			}
		})
	}
}

func TestStatementPlan_NotFound(t *testing.T) {
	t.Parallel()
	f := newHistoryFixture(t)
	execution := f.addExecution(t, f.owner, "finished", "SELECT 1", time.Now())
	addStatement(t, f, execution, "q1")
	asked := ""
	f.h.engines = fixedEngines{planEngine{Engine: fake.New(fake.Options{}), asked: &asked}}

	// A statement that does not exist.
	resp, err := f.h.GetStatementPlan(ctxAs(f.owner.String(), "member"), planRequest(f, execution, 9))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.(GetStatementPlan404JSONResponse); !ok {
		t.Errorf("unknown position = %T, want 404", resp)
	}
	// Somebody else's execution is as invisible here as it is in its details, and
	// the engine is never asked.
	resp, err = f.h.GetStatementPlan(ctxAs(f.stranger.String(), "member"), planRequest(f, execution, 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.(GetStatementPlan404JSONResponse); !ok {
		t.Errorf("another member's execution = %T, want 404", resp)
	}
	if asked != "" {
		t.Errorf("the engine was asked about %q for an execution the caller cannot see", asked)
	}
}
