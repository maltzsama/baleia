package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// A result removed from storage (retention, a lifecycle rule) is not found on
// every read, never a server error.
func TestResultGoneFromStorage(t *testing.T) {
	t.Parallel()
	f := newResultFixture(t)
	id := f.run(t, runSpec{agentID: f.agentID, gone: true})
	// Both routes say the rows expired, not that there is no such execution.
	if code, body := f.readResults(t, f.runnerCtx, id); code != 404 || strings.Count(body, `"results_expired"`) != 2 {
		t.Fatalf("read of a removed object: %d %s, want 404 results_expired", code, body)
	}
	f.wantDownloads(t, "gone", 2, audit.Error, audit.ReasonNotFound)
	if _, err := f.h.MCPResults(f.agentCtx, f.ws, id, 0, 10, 10, 1<<20); !errors.Is(err, ErrResultsExpired) {
		t.Fatalf("agent read of a removed object: %v, want expired", err)
	}
	f.wantDownloads(t, "gone over the agent tools", 1, audit.Error, audit.ReasonNotFound)
}

// Every read of stored rows is recorded, over HTTP and over the agent tools.
func TestResultReadsAreAudited(t *testing.T) {
	t.Parallel()
	f := newResultFixture(t)
	id := f.run(t, runSpec{agentID: f.agentID})
	if code, body := f.readResults(t, f.runnerCtx, id); code != 200 {
		t.Fatalf("read: %d %s", code, body)
	}
	f.wantDownloads(t, "read", 2, audit.Allowed, "")
	if code, body := f.readResults(t, f.otherCtx, id); code != 404 {
		t.Fatalf("read by another member: %d %s", code, body)
	}
	f.wantDownloads(t, "another member", 2, audit.Error, audit.ReasonNotFound)

	if _, err := f.h.MCPResults(f.agentCtx, f.ws, id, 0, 10, 10, 1<<20); err != nil {
		t.Fatal(err)
	}
	f.wantDownloads(t, "the agent", 1, audit.Allowed, "")
	if _, err := f.h.MCPResults(f.otherAgentCtx, f.ws, id, 0, 10, 10, 1<<20); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Fatalf("a foreign agent: %v, want not found", err)
	}
	f.wantDownloads(t, "a foreign agent", 1, audit.Denied, audit.ReasonNotRunner)
	if _, err := f.h.MCPResults(f.agentCtx, f.ws, openapi_types.UUID(uuid.New()), 0, 10, 10, 1<<20); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Fatalf("an unknown execution: %v, want not found", err)
	}
	f.wantDownloads(t, "an unknown execution", 1, audit.Error, audit.ReasonNotFound)
}
