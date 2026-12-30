package api

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/agentpolicy"
	agentmanage "github.com/maltzsama/baleia/internal/agents/manage"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/results"
	"github.com/maltzsama/baleia/internal/storage"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// AgentWorkspaces returns the workspaces the current agent principal is bound
// to (#58). The MCP list_workspaces tool uses it instead of the owner's full
// list.
func (h *AgentHandlers) AgentWorkspaces(ctx context.Context) ([]Workspace, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if !p.IsAgent() {
		return nil, authz.ErrUnauthenticated
	}
	rows, err := h.agents.Workspaces(ctx, p.AgentID)
	if err != nil {
		return nil, err
	}
	out := make([]Workspace, 0, len(rows))
	for _, ws := range rows {
		out = append(out, dbWorkspaceToPublic(ws))
	}
	return out, nil
}

// ErrResultsPolicyChanged refuses stored rows the data policies of today would
// not produce; the agent runs the query again.
var ErrResultsPolicyChanged = fmt.Errorf("%w: "+resultsPolicyChangedMessage, resultaccess.ErrPolicyChanged)

// ErrResultsExpired is a stored result that is no longer kept; the agent runs
// the query again.
var ErrResultsExpired = fmt.Errorf("%w: "+resultsExpiredMessage, storage.ErrNotFound)

// MCPResults reads a bounded page of a stored Arrow result for an agent tool
func (h *AgentHandlers) MCPResults(ctx context.Context, workspaceID, executionID openapi_types.UUID, offset, limit, maxRows, maxBytes int) (results.Result, error) {
	if err := requireWorkspaceAccess(ctx, h.access, workspaceID); err != nil {
		return results.Result{}, err
	}
	ev := audit.Event{Action: audit.ResultsDownload, ResourceType: "execution", ResourceID: uuid.UUID(executionID).String(), WorkspaceID: workspaceID.String()}
	var id db.UUID
	id.Bytes = executionID
	id.Valid = true
	exec, err := h.agents.Execution(ctx, workspaceIDFromRequest(workspaceID), id)
	if errors.Is(err, agentmanage.ErrExecutionNotFound) {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return results.Result{}, ErrWorkspaceNotFound
	}
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return results.Result{}, err
	}
	// A foreign execution is a plain not found: an agent learns nothing of it.
	if !agentOwnsExecution(ctx, exec) || !h.canReadResults(ctx, exec) {
		h.audited(ctx, ev.Denied(audit.ReasonNotRunner))
		return results.Result{}, ErrWorkspaceNotFound
	}
	if exec.Status != "finished" || exec.ResultKey == nil || *exec.ResultKey == "" {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return results.Result{}, ErrWorkspaceNotFound
	}
	if h.results == nil {
		return results.Result{}, errors.New("results storage is not configured")
	}
	if err := h.executionResultsCurrent(ctx, exec); errors.Is(err, resultaccess.ErrPolicyChanged) {
		h.audited(ctx, ev.Denied(audit.ReasonPolicyChanged))
		return results.Result{}, ErrResultsPolicyChanged
	} else if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return results.Result{}, err
	}
	res, err := results.Read(ctx, h.results, *exec.ResultKey, offset, limit, maxRows, maxBytes)
	if errors.Is(err, storage.ErrNotFound) {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return results.Result{}, ErrResultsExpired
	}
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return results.Result{}, err
	}
	h.audited(ctx, ev.Allowed())
	return res, nil
}

// AgentCeilings exposes the server-side policy ceilings to the MCP wiring.
func (h *AgentHandlers) AgentCeilings() agentpolicy.Ceilings { return h.agentCeilings() }

// EngineReadOnly reports whether an engine can enforce a read-only session;
// the agent gate needs it.
func (h *AgentHandlers) EngineReadOnly(ctx context.Context, engineID db.UUID) (queryengine.ReadOnlySupport, error) {
	eng, err := h.engines.Get(ctx, engineID)
	if err != nil {
		return "", err
	}
	return eng.Capabilities().ReadOnly, nil
}
