package server

import (
	"context"
	"errors"

	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/workbench/executions"
	"github.com/maltzsama/baleia/internal/ws"
)

// wsStore is the workbench persistence the WebSocket handler reads.
// *repo.Repo implements it (#770).
type wsStore interface {
	CheckWorkspaceAccess(ctx context.Context, arg db.CheckWorkspaceAccessParams) (bool, error)
	GetUserByID(ctx context.Context, id db.UUID) (db.User, error)
	IsWorkspaceStructuralOwner(ctx context.Context, arg db.IsWorkspaceStructuralOwnerParams) (bool, error)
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

// MayStream holds the stream to the rule of the execution's HTTP read. A
// ticket names only the user, so their role and status are read now.
func (a wsQuerier) MayStream(ctx context.Context, userID, workspaceID, executionID db.UUID) (bool, error) {
	user, err := a.q.GetUserByID(ctx, userID)
	if errors.Is(err, db.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if auth.RequireActive(user.Status) != nil {
		return false, nil
	}
	member, err := a.q.CheckWorkspaceAccess(ctx, db.CheckWorkspaceAccessParams{ID: workspaceID, UserID: userID})
	if err != nil || !member {
		return false, err
	}
	exec, err := a.q.GetQueryExecutionByIDAndWorkspace(ctx, db.GetQueryExecutionByIDAndWorkspaceParams{ID: executionID, WorkspaceID: workspaceID})
	if errors.Is(err, db.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return executions.CanSee(ctx, a.q, executions.Viewer{UserID: userID, Admin: user.Role == authz.RoleAdmin}, workspaceID, exec)
}

func (a wsQuerier) GetQueryExecutionByIDAndWorkspace(ctx context.Context, id db.UUID, workspaceID db.UUID) (ws.QuerierQueryExecution, error) {
	e, err := a.q.GetQueryExecutionByIDAndWorkspace(ctx, db.GetQueryExecutionByIDAndWorkspaceParams{ID: id, WorkspaceID: workspaceID})
	if err != nil {
		return ws.QuerierQueryExecution{}, err
	}
	return ws.QuerierQueryExecution{
		ID:             e.ID,
		WorkspaceID:    e.WorkspaceID,
		UserID:         e.UserID,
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
