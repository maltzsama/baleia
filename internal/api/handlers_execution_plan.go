package api

import (
	"context"
	"errors"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/workbench/executions"
)

// statementPlanTimeout bounds the read from the engine: the page answers
// "unavailable" rather than wait on a slow coordinator.
const statementPlanTimeout = 10 * time.Second

// GetStatementPlan — GET /workspaces/{id}/executions/{execution_id}/statements/{position}/plan
// The stages and operators the engine measured for one executed statement
// (#1212). It reads statistics the engine keeps; it never runs the statement and
// never returns a plan, a predicate or a literal. The execution's own
// visibility rules apply: the engine query id comes from the stored statement,
// never from the request.
func (h *QueryHandlers) GetStatementPlan(ctx context.Context, request GetStatementPlanRequestObject) (GetStatementPlanResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return GetStatementPlan401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}
	notFound := GetStatementPlan404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "statement not found"}}
	wsID := workspaceIDFromRequest(request.Id)
	executionID := db.UUID{Bytes: request.ExecutionId, Valid: true}

	execution, err := h.executions.Get(ctx, wsID, executionID)
	if errors.Is(err, executions.ErrNotFound) {
		return notFound, nil
	}
	if err != nil {
		return nil, err
	}
	if !h.canSeeExecution(ctx, wsID, execution) {
		return notFound, nil
	}
	statements, err := h.executions.Statements(ctx, wsID, executionID)
	if err != nil {
		return nil, err
	}
	var queryID string
	found := false
	for _, s := range statements {
		if int(s.Position) != request.Position {
			continue
		}
		found = true
		if s.EngineQueryID != nil {
			queryID = *s.EngineQueryID
		}
	}
	if !found {
		return notFound, nil
	}

	reader, reason := h.planReader(ctx, execution.EngineID)
	if reader == nil {
		return GetStatementPlan200JSONResponse(unavailablePlan(reason)), nil
	}
	if queryID == "" {
		return GetStatementPlan200JSONResponse(unavailablePlan(NoEngineQuery)), nil
	}
	rctx, cancel := context.WithTimeout(ctx, statementPlanTimeout)
	defer cancel()
	stages, err := reader.QueryStages(rctx, queryID)
	if errors.Is(err, queryengine.ErrQueryUnknown) {
		return GetStatementPlan200JSONResponse(unavailablePlan(NotRetained)), nil
	}
	if err != nil {
		h.logger.WarnContext(ctx, "statement plan not read", "engine_id", execution.EngineID.String(), "err", err)
		return GetStatementPlan200JSONResponse(unavailablePlan(EngineError)), nil
	}
	if len(stages.Stages) == 0 {
		return GetStatementPlan200JSONResponse(unavailablePlan(NoStages)), nil
	}
	return GetStatementPlan200JSONResponse(statementPlan(stages)), nil
}

// planReader finds the engine's stage reader; reason says why there is none.
func (h *QueryHandlers) planReader(ctx context.Context, engineID db.UUID) (queryengine.QueryPlanReader, StatementPlanReason) {
	if !engineID.Valid {
		return nil, EngineUnsupported
	}
	eng, err := h.engines.Get(ctx, engineID)
	if err != nil {
		h.logger.WarnContext(ctx, "statement plan: engine unavailable", "engine_id", engineID.String(), "err", err)
		return nil, EngineError
	}
	reader, ok := queryengine.As[queryengine.QueryPlanReader](eng)
	if !ok {
		return nil, EngineUnsupported
	}
	return reader, ""
}

func unavailablePlan(reason StatementPlanReason) StatementPlan {
	return StatementPlan{
		Availability: Unavailable, Basis: Measured, Reason: &reason,
		Stages: []PlanStage{},
	}
}

// statementPlan maps the engine's stages to the API model.
func statementPlan(in queryengine.QueryStages) StatementPlan {
	out := StatementPlan{
		Availability: Available, Basis: Measured,
		Stages: make([]PlanStage, 0, len(in.Stages)), StagesTruncated: in.Truncated,
	}
	for _, s := range in.Stages {
		stage := PlanStage{
			Id: s.ID, State: s.State, Tasks: s.Tasks,
			OperatorsTruncated: s.OperatorsTruncated,
			Operators:          make([]PlanOperator, 0, len(s.Operators)),
			Measured: PlanStageMeasures{
				CpuMs: intFrom64(s.CPUMs), ScheduledMs: intFrom64(s.ScheduledMs), BlockedMs: intFrom64(s.BlockedMs),
				InputRows: intFrom64(s.InputRows), InputBytes: intFrom64(s.InputBytes),
				OutputRows: intFrom64(s.OutputRows), OutputBytes: intFrom64(s.OutputBytes),
				PeakMemoryBytes: intFrom64(s.PeakMemoryBytes), SpilledBytes: intFrom64(s.SpilledBytes),
				TaskCpuMsMin: intFrom64(s.TaskCPUMsMin), TaskCpuMsMax: intFrom64(s.TaskCPUMsMax),
			},
		}
		if s.ParentID != "" {
			parent := s.ParentID
			stage.ParentId = &parent
		}
		for _, o := range s.Operators {
			op := PlanOperator{
				Type:  o.Type,
				CpuMs: intFrom64(o.CPUMs), WallMs: intFrom64(o.WallMs), BlockedMs: intFrom64(o.BlockedMs),
				InputRows: intFrom64(o.InputRows), InputBytes: intFrom64(o.InputBytes),
				OutputRows: intFrom64(o.OutputRows), OutputBytes: intFrom64(o.OutputBytes),
				PeakMemoryBytes: intFrom64(o.PeakMemoryBytes), SpilledBytes: intFrom64(o.SpilledBytes),
			}
			if o.PlanNodeID != "" {
				id := o.PlanNodeID
				op.PlanNodeId = &id
			}
			stage.Operators = append(stage.Operators, op)
		}
		out.Stages = append(out.Stages, stage)
	}
	return out
}
