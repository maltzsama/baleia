package api

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
)

// dataPolicyGuard says where data policies tie a catalog to the engines that
// serve it (ADR 0028): a catalog that carries policies may be bound only to
// engines that enforce them.
type dataPolicyGuard interface {
	CatalogHasPolicies(ctx context.Context, catalogID uuid.UUID) (bool, error)
	EngineServesPoliciedCatalogs(ctx context.Context, engineID uuid.UUID) (bool, error)
	PolicyWithheld(ctx context.Context) func(catalogID uuid.UUID) bool
	PoliciedWithheld(ctx context.Context) func(catalogID uuid.UUID) bool
}

// enforcesDataPolicies reports whether an engine applies data policies.
func enforcesDataPolicies(e db.Engine) bool { return datapolicy.Enforced(e) }

// errPoliciesUnenforced aborts a write that would leave a catalog's data
// policies on an engine that does not enforce them.
// It is the store's error too, which refuses a publish that lands while an
// engine stops enforcing.
var errPoliciesUnenforced = datapolicy.ErrPoliciesUnenforced

// noDataPolicies is the guard of an API built without a store: only tests
// build one, and they have no policies.
type noDataPolicies struct{}

func (noDataPolicies) CatalogHasPolicies(context.Context, uuid.UUID) (bool, error) {
	return false, nil
}

func (noDataPolicies) EngineServesPoliciedCatalogs(context.Context, uuid.UUID) (bool, error) {
	return false, nil
}

func (noDataPolicies) PolicyWithheld(context.Context) func(uuid.UUID) bool {
	return func(uuid.UUID) bool { return false }
}

func (noDataPolicies) PoliciedWithheld(context.Context) func(uuid.UUID) bool {
	return func(uuid.UUID) bool { return false }
}

// policiesUnenforced reports whether binding catalog to engine would leave
// the catalog's data policies unenforced. With an external OPA the binding is
// allowed and the catalog is withheld from the engine instead (ADR 0033).
func (h *CatalogHandlers) policiesUnenforced(ctx context.Context, catalog db.Catalog, engine db.Engine) (bool, error) {
	if engine.DataPolicies || h.settings.DataPolicy.External {
		return false, nil
	}
	return h.dataPolicies.CatalogHasPolicies(ctx, uuid.UUID(catalog.ID.Bytes))
}

// warehouseConflict maps a write refused for the catalog that has the
// warehouse already to a 409: a Polaris catalog registered a second time, or a
// second catalog on the warehouse of one with published policies.
func warehouseConflict(err error) (ConflictJSONResponse, bool) {
	var again *catalogs.AlreadyRegisteredError
	if errors.As(err, &again) {
		return catalogConflict(ErrorCodeCatalogAlreadyRegistered, again, again.Existing), true
	}
	var shared *datapolicy.SharedWarehouseError
	if errors.As(err, &shared) {
		return catalogConflict(ErrorCodeWarehouseShared, shared, shared.Other), true
	}
	return ConflictJSONResponse{}, false
}

// catalogConflict is a 409 that names the other catalog.
func catalogConflict(code ErrorCode, refusal error, other string) ConflictJSONResponse {
	return ConflictJSONResponse{Code: code, Message: refusal.Error(), Params: &map[string]any{"catalog": other}}
}

func dataPoliciesUnenforced(msg string) UnprocessableEntityJSONResponse {
	return unprocessable(ErrorCodeDataPoliciesUnenforced, msg)
}
