package agentpolicy

import (
	"strings"
	"testing"
)

// No agent runs on SQE, whatever its owner's role (ADR 0032).
func TestRunQuery_SQERefused(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"viewer", "editor", "admin"} {
		f := newFixture()
		f.store.engine.Kind = "sqe"
		f.store.role = role
		dec := f.check(t, f.call(ToolRunQuery, str("SELECT 1")))
		if dec.Allowed || dec.Reason != ReasonPolicy || !strings.Contains(dec.Detail, "SQE") {
			t.Errorf("%s: decision = %+v, want a policy refusal that names SQE", role, dec)
		}
	}
}
