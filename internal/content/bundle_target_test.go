package content

import (
	"testing"

	"github.com/maltzsama/baleia/internal/db"
)

// TestResolveTarget_PassesOverWithheldCatalogs: an import never binds content
// to a catalog its engine must not reach.
func TestResolveTarget_PassesOverWithheldCatalogs(t *testing.T) {
	t.Parallel()
	row := db.ListWorkspaceTargetsRow{
		BindingID: db.UUID{Bytes: [16]byte{1}, Valid: true}, CatalogName: "lake",
		BindingEnabled: true, EngineEnabled: true, CatalogEnabled: true, PolicyWithheld: true,
	}
	im := &importer{targets: []db.ListWorkspaceTargetsRow{row}}
	if binding, _, warning, ok := im.resolveTarget(&BundleTarget{Catalog: "lake"}); ok {
		t.Errorf("resolved to %v, %q", binding, warning)
	}
}
