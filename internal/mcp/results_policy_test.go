package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/maltzsama/baleia/internal/agentpolicy"
	"github.com/maltzsama/baleia/internal/api"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/results"
)

// openStore is one active agent bound to any workspace of its owner.
type openStore struct{ gateStore }

func (openStore) AgentWorkspaceBound(context.Context, db.AgentWorkspaceBoundParams) (bool, error) {
	return true, nil
}

func (openStore) CheckWorkspaceAccess(context.Context, db.CheckWorkspaceAccessParams) (bool, error) {
	return true, nil
}

// TestDispatch_ResultsPolicyChanged: the agent is told the code, so it runs
// the query again instead of seeing an internal error.
func TestDispatch_ResultsPolicyChanged(t *testing.T) {
	t.Parallel()
	owner, agent := uid(2), uid(1)
	store := openStore{gateStore{agent: db.Agent{
		ID: agent, OwnerID: owner, Kind: "external", Status: "active",
		Policy: []byte(`{"tools":["` + agentpolicy.ToolGetResults + `"]}`),
	}}}
	rec := &fakeRecorder{}
	gate := agentpolicy.NewGate(store, nil, agentpolicy.DefaultCeilings(), dialect.NewRegistry())
	s := New(slog.New(slog.DiscardHandler), nil, gate, nil, NewAuditHooks(rec), nil)
	ctx := auth.WithAgentPrincipal(context.Background(), owner.String(), agent.String())

	res, _, err := s.dispatch(ctx, agentpolicy.Call{Tool: agentpolicy.ToolGetResults, WorkspaceID: uid(9)},
		func(context.Context, agentpolicy.Effective) (any, error) {
			return nil, fmt.Errorf("read: %w", api.ErrResultsPolicyChanged)
		})
	if err != nil || res == nil || !res.IsError {
		t.Fatalf("dispatch = %+v, %v, want a tool error", res, err)
	}
	content, _ := res.StructuredContent.(map[string]any)
	errObj, _ := content["error"].(map[string]any)
	if errObj["code"] != "results_policy_changed" {
		t.Errorf("error = %#v, want code results_policy_changed", content)
	}
	if len(rec.events) != 1 || rec.events[0].Outcome != audit.Denied || rec.events[0].Reason != audit.ReasonPolicyChanged {
		t.Errorf("audit = %+v, want one denial for the policy change", rec.events)
	}
}

func TestRunQueryInlineResults(t *testing.T) {
	t.Parallel()
	rows := results.Result{RowCount: 1}
	for name, tc := range map[string]struct {
		err       error
		wantRows  bool
		wantError any
	}{
		"read":             {nil, true, nil},
		"policies changed": {fmt.Errorf("read: %w", api.ErrResultsPolicyChanged), false, api.ErrorCodeResultsPolicyChanged},
		"expired":          {fmt.Errorf("read: %w", api.ErrResultsExpired), false, api.ErrorCodeResultsExpired},
		"other failure":    {errors.New("storage down"), false, nil},
	} {
		out := map[string]any{"status": "finished"}
		inlineResults(out, rows, tc.err)
		_, hasRows := out["rows"]
		_, hasCount := out["row_count"]
		if hasRows != tc.wantRows || hasCount != tc.wantRows || out["results_error"] != tc.wantError {
			t.Errorf("%s: out = %v", name, out)
		}
	}
}

// TestDispatch_ResultsExpired: the agent is told the rows are no longer kept,
// and the call is not counted as an internal error.
func TestDispatch_ResultsExpired(t *testing.T) {
	t.Parallel()
	owner, agent := uid(2), uid(1)
	store := openStore{gateStore{agent: db.Agent{
		ID: agent, OwnerID: owner, Kind: "external", Status: "active",
		Policy: []byte(`{"tools":["` + agentpolicy.ToolGetResults + `"]}`),
	}}}
	rec := &fakeRecorder{}
	gate := agentpolicy.NewGate(store, nil, agentpolicy.DefaultCeilings(), dialect.NewRegistry())
	s := New(slog.New(slog.DiscardHandler), nil, gate, nil, NewAuditHooks(rec), nil)
	ctx := auth.WithAgentPrincipal(context.Background(), owner.String(), agent.String())

	res, _, err := s.dispatch(ctx, agentpolicy.Call{Tool: agentpolicy.ToolGetResults, WorkspaceID: uid(9)},
		func(context.Context, agentpolicy.Effective) (any, error) { return nil, api.ErrResultsExpired })
	if err != nil || res == nil || !res.IsError {
		t.Fatalf("dispatch = %+v, %v, want a tool error", res, err)
	}
	content, _ := res.StructuredContent.(map[string]any)
	errObj, _ := content["error"].(map[string]any)
	if errObj["code"] != "results_expired" {
		t.Errorf("error = %#v, want code results_expired", content)
	}
	if len(rec.events) != 1 || rec.events[0].Outcome != audit.Denied || rec.events[0].Reason != audit.ReasonNotFound {
		t.Errorf("audit = %+v, want one not-found denial", rec.events)
	}
}
