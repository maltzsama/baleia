// Package execscope computes the workspace catalog scope a user-identity
// session may reach (ADR 0018 §5). It is the only place outside queryengine
// that builds a session's AllowedCatalogsSource; call sites pass its result
// into SessionSpec instead of setting Identity.UserID without a scope.
package execscope

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/maltzsama/baleia/internal/db"
)

// Store lists the workspace's targets; *repo.Repo implements it.
type Store interface {
	ListWorkspaceTargets(ctx context.Context, workspaceID db.UUID) ([]db.ListWorkspaceTargetsRow, error)
}

// For returns engine_scope(workspace, engine): the engine-side catalog names
// of every enabled, active binding the workspace may use on that engine,
// without the catalogs withheld from it for their data policies. The
// source re-reads the scope before each statement, so a revocation stops the
// next statement instead of the next run.
//
// A catalog name containing "," or "=" is refused: the guard splits
// baleia.catalogs on "," (and Trino the header on "="), so such a name would
// be read as two grants. Names are validated at creation, so this is
// fail-closed defense in depth.
func For(store Store, workspaceID, engineID db.UUID) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		rows, err := store.ListWorkspaceTargets(ctx, workspaceID)
		if err != nil {
			return nil, err
		}
		var scope []string
		for _, r := range rows {
			if r.EngineID.Bytes != engineID.Bytes || !r.BindingEnabled || !r.EngineEnabled || !r.CatalogEnabled || r.PolicyWithheld {
				continue
			}
			if strings.ContainsAny(r.EngineCatalogName, ",=") {
				return nil, fmt.Errorf("catalog scope has an ambiguous catalog name %q", r.EngineCatalogName)
			}
			scope = append(scope, r.EngineCatalogName)
		}
		return scope, nil
	}
}

// ErrWithheld reports a catalog that its engine must not reach.
var ErrWithheld = errors.New("the catalog is withheld from the engine")

// ForCatalog returns the scope of a question about one catalog, for a caller
// who may write its binding. It asks withheld before each statement, so a
// policy published meanwhile ends the question with ErrWithheld.
func ForCatalog(name string, withheld func(context.Context) bool) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		if withheld(ctx) {
			return nil, ErrWithheld
		}
		return []string{name}, nil
	}
}
