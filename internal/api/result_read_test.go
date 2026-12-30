package api

import (
	"errors"
	"testing"
)

// A result removed from storage (retention, a lifecycle rule) is not found on
// every read, never a server error.
func TestResultGoneFromStorage(t *testing.T) {
	t.Parallel()
	f := newResultFixture(t)
	id := f.run(t, runSpec{agentID: f.agentID, gone: true})
	if code, body := f.readResults(t, f.runnerCtx, id); code != 404 {
		t.Fatalf("read of a removed object: %d %s, want 404", code, body)
	}
	if _, err := f.h.MCPResults(f.agentCtx, f.ws, id, 0, 10, 10, 1<<20); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Fatalf("agent read of a removed object: %v, want not found", err)
	}
}
