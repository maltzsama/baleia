package resultaccess_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
)

func TestRunner(t *testing.T) {
	t.Parallel()
	id := func() db.UUID { return db.UUID{Bytes: uuid.New(), Valid: true} }
	owner, other, agent, otherAgent := id(), id(), id(), id()
	own := db.QueryExecution{UserID: owner}
	byAgent := db.QueryExecution{UserID: owner, AgentID: agent}
	for _, tc := range []struct {
		name string
		p    authz.Principal
		exec db.QueryExecution
		want bool
	}{
		{"who ran it", authz.Principal{UserID: owner}, own, true},
		{"someone else", authz.Principal{UserID: other}, own, false},
		{"a global admin", authz.Principal{UserID: other, Role: authz.RoleAdmin}, own, false},
		{"the person whose agent ran it", authz.Principal{UserID: owner}, byAgent, true},
		{"the agent that ran it", authz.Principal{UserID: owner, Kind: authz.KindAgent, AgentID: agent}, byAgent, true},
		{"another agent of the same person", authz.Principal{UserID: owner, Kind: authz.KindAgent, AgentID: otherAgent}, byAgent, false},
		{"an agent on its owner's own run", authz.Principal{UserID: owner, Kind: authz.KindAgent, AgentID: agent}, own, false},
		{"an agent without an id", authz.Principal{UserID: owner, Kind: authz.KindAgent}, own, false},
		{"a run without a user", authz.Principal{}, db.QueryExecution{}, false},
	} {
		if got := resultaccess.Runner(tc.p, tc.exec); got != tc.want {
			t.Errorf("%s: Runner = %v, want %v", tc.name, got, tc.want)
		}
	}
}
