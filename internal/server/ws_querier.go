package server

import (
	"context"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/ws"
)

// wsStore is the workbench persistence the WebSocket handler reads.
// *repo.Repo implements it (#770).
type wsStore interface {
	CheckWorkspaceAccess(ctx context.Context, arg db.CheckWorkspaceAccessParams) (bool, error)
	GetQueryExecutionByIDAndWorkspace(ctx context.Context, arg db.GetQueryExecutionByIDAndWorkspaceParams) (db.QueryExecution, error)
	ListQueryStatementsByWorkspace(ctx context.Context, arg db.ListQueryStatementsByWorkspaceParams) ([]db.QueryStatement, error)
}

// wsQuerier adapts the workbench store to the WebSocket handler's narrow
// interfaces. It lives here, not in internal/db, because the handler needs the
// workflow package and the workflow package reaches internal/db: keeping the
// adapter in db would close an import cycle.
type wsQuerier struct {
	q wsStore
}

func (a wsQuerier) CheckWorkspaceAccess(ctx context.Context, arg ws.QuerierCheckWorkspaceAccessParams) (bool, error) {
	return a.q.CheckWorkspaceAccess(ctx, db.CheckWorkspaceAccessParams{
		ID:     arg.ID,
		UserID: arg.UserID,
	})
}

func (a wsQuerier) GetQueryExecutionByIDAndWorkspace(ctx context.Context, id db.UUID, workspaceID db.UUID) (ws.QuerierQueryExecution, error) {
	e, err := a.q.GetQueryExecutionByIDAndWorkspace(ctx, db.GetQueryExecutionByIDAndWorkspaceParams{ID: id, WorkspaceID: workspaceID})
	if err != nil {
		return ws.QuerierQueryExecution{}, err
	}
	return ws.QuerierQueryExecution{
		ID:             e.ID,
		WorkspaceID:    e.WorkspaceID,
		Status:         e.Status,
		Sql:            e.Sql,
		RowsReturned:   e.RowsReturned,
		DurationMs:     e.DurationMs,
		ErrorCode:      e.ErrorCode,
		StartedAt:      e.StartedAt,
		TargetSnapshot: e.TargetSnapshot,
		EngineID:       e.EngineID,
		QueueClass:     e.QueueClass,
		QueueReason:    e.QueueReason,
		QueuedAt:       e.QueuedAt,
		AdmittedAt:     e.AdmittedAt,
		QueueWaitMs:    e.QueueWaitMs,
	}, nil
}

func (a wsQuerier) ListQueryStatementsByWorkspace(ctx context.Context, executionID db.UUID, workspaceID db.UUID) ([]ws.QuerierQueryStatement, error) {
	stmts, err := a.q.ListQueryStatementsByWorkspace(ctx, db.ListQueryStatementsByWorkspaceParams{ExecutionID: executionID, WorkspaceID: workspaceID})
	if err != nil {
		return nil, err
	}
	result := make([]ws.QuerierQueryStatement, len(stmts))
	for i, s := range stmts {
		result[i] = ws.QuerierQueryStatement{
			ID:           s.ID,
			ExecutionID:  s.ExecutionID,
			Position:     s.Position,
			Sql:          s.Sql,
			Status:       s.Status,
			RowsReturned: s.RowsReturned,
			DurationMs:   s.DurationMs,
			ErrorMessage: s.ErrorMessage,
			ErrorCode:    s.ErrorCode,
			ResultSets:   s.ResultSets,
			Truncated:    s.Truncated,
			StartedAt:    s.StartedAt,
			FinishedAt:   s.FinishedAt,
			UpdateCount:  s.UpdateCount,
			ErrorLine:    s.ErrorLine,
			ErrorColumn:  s.ErrorColumn,
		}
	}
	return result, nil
}
