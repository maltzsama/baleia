package api

import (
	"cmp"
	"context"

	"github.com/maltzsama/baleia/internal/db"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// sessionEnd is where the session of an ended run was left, read from the
// statements that finished, when that differs from the target it started on;
// nil otherwise. A binding is named only when the caller can run on it.
func (h *QueryHandlers) sessionEnd(ctx context.Context, exec db.QueryExecution) (*ExecutionSessionEnd, error) {
	switch ExecutionStatus(exec.Status) {
	case ExecutionStatusFinished, ExecutionStatusFailed, ExecutionStatusCancelled:
	default:
		return nil, nil
	}
	start := executionTarget(exec)
	if start == nil || start.EngineKind == nil || start.EngineCatalog == nil || h.kinds == nil {
		return nil, nil
	}
	move := h.kinds.SessionMove(*start.EngineKind)
	if move == nil {
		return nil, nil
	}
	statements, err := h.executions.Statements(ctx, exec.WorkspaceID, exec.ID)
	if err != nil {
		return nil, err
	}
	startSchema := ""
	if start.Schema != nil {
		startSchema = *start.Schema
	}
	end := ExecutionSessionEnd{EngineCatalog: *start.EngineCatalog, Schema: startSchema}
	for _, s := range statements {
		if s.Status != string(QueryStatementStatusFinished) {
			continue
		}
		catalog, schema := move(s.Sql)
		end.EngineCatalog, end.Schema = cmp.Or(catalog, end.EngineCatalog), cmp.Or(schema, end.Schema)
	}
	if end.EngineCatalog == *start.EngineCatalog && end.Schema == startSchema {
		return nil, nil
	}
	rows, err := h.access.Targets(ctx, exec.WorkspaceID)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.EngineID != exec.EngineID || r.EngineCatalogName != end.EngineCatalog || !usable(r) || r.PolicyWithheld ||
			!agentScopeAllows(ctx, idString(r.CatalogID), idString(r.EngineID)) {
			continue
		}
		// The run's own binding, when the catalog did not change.
		if end.BindingId == nil || r.BindingID == exec.TargetBindingID {
			id := openapi_types.UUID(r.BindingID.Bytes)
			end.BindingId = &id
		}
	}
	return &end, nil
}
