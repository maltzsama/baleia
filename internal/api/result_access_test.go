package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/audit"
)

func TestResultsAreTheRunnersOnly(t *testing.T) {
	t.Parallel()
	f := newResultFixture(t)
	id := f.run(t, runSpec{})

	for _, tc := range []struct {
		name    string
		ctx     context.Context
		code    int
		outcome audit.Outcome
		reason  string
	}{
		{"runner", f.runnerCtx, 200, audit.Allowed, ""},
		{"workspace owner", f.ownerCtx, 403, audit.Denied, audit.ReasonNotRunner},
		{"global admin", f.adminCtx, 403, audit.Denied, audit.ReasonNotRunner},
		{"another member", f.otherCtx, 404, audit.Error, audit.ReasonNotFound},
		{"agent on its owner's own run", f.agentCtx, 404, audit.Error, audit.ReasonNotFound},
	} {
		before := f.objects.count()
		code, body := f.readResults(t, tc.ctx, id)
		if code != tc.code {
			t.Errorf("%s: %d %s, want %d", tc.name, code, body, tc.code)
		}
		if code == 403 && !strings.Contains(body, "results_runner_only") {
			t.Errorf("%s: body %s, want results_runner_only", tc.name, body)
		}
		if tc.code != 200 && f.objects.count() != before {
			t.Errorf("%s: storage was read", tc.name)
		}
		f.wantDownloads(t, tc.name, 2, tc.outcome, tc.reason)
	}

	// The owner and an admin still see the execution, its SQL and its status,
	// and are told they cannot read the rows.
	for name, ctx := range map[string]context.Context{"owner": f.ownerCtx, "admin": f.adminCtx, "runner": f.runnerCtx} {
		resp, err := f.h.GetExecution(ctx, GetExecutionRequestObject{Id: f.ws, ExecutionId: id})
		if err != nil {
			t.Fatal(err)
		}
		got, ok := resp.(GetExecution200JSONResponse)
		if !ok || got.Sql == "" || got.Status != ExecutionStatusFinished || got.AllowedActions == nil {
			t.Fatalf("%s: execution = %+v", name, resp)
		}
		if can := len(*got.AllowedActions) == 1; can != (name == "runner") {
			t.Errorf("%s: allowed_actions = %v", name, *got.AllowedActions)
		}
		list, err := f.h.ListExecutions(ctx, ListExecutionsRequestObject{Id: f.ws})
		if err != nil {
			t.Fatal(err)
		}
		page, ok := list.(ListExecutions200JSONResponse)
		if !ok || len(page.Data) != 1 || page.Data[0].AllowedActions == nil {
			t.Fatalf("%s: history = %+v", name, list)
		}
		if can := len(*page.Data[0].AllowedActions) == 1; can != (name == "runner") {
			t.Errorf("%s: history allowed_actions = %v", name, *page.Data[0].AllowedActions)
		}
	}
}

func TestResultsOfAnAgentRun(t *testing.T) {
	t.Parallel()
	f := newResultFixture(t)
	id := f.run(t, runSpec{agentID: f.agentID})
	mcp := func(ctx context.Context) error {
		_, err := f.h.MCPResults(ctx, f.ws, id, 0, 10, 10, 1<<20)
		return err
	}

	if err := mcp(f.agentCtx); err != nil {
		t.Fatalf("the agent that ran it: %v", err)
	}
	f.wantDownloads(t, "the agent", 1, audit.Allowed, "")
	if err := mcp(f.otherAgentCtx); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Fatalf("a foreign agent: %v, want not found", err)
	}
	f.wantDownloads(t, "a foreign agent", 1, audit.Denied, audit.ReasonNotRunner)
	// The agent ran it under its owner's identity, so the owner of the agent
	// is who ran it.
	if code, body := f.readResults(t, f.runnerCtx, id); code != 200 {
		t.Errorf("the person whose agent ran it: %d %s", code, body)
	}
}
