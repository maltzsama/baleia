package api

import (
	"context"
	"slices"
	"testing"

	"github.com/maltzsama/baleia/internal/authz"
)

// TestGlobalActions_AdminGetsEveryAction: the actions an administrator
// carries, including the ones the UI reads in place of the role: configuring
// the assistant (#1237) and seeing everyone's queries (#1230).
func TestGlobalActions_AdminGetsEveryAction(t *testing.T) {
	t.Parallel()
	h := &core{}
	got := h.globalActions(context.Background(), authz.Principal{Role: authz.RoleAdmin})

	for _, want := range []GlobalAction{ManageAssistant, ManageWorkload, ViewAllQueries, ViewSystem} {
		if !slices.Contains(got, want) {
			t.Errorf("admin global actions = %v, missing %q", got, want)
		}
	}
}
