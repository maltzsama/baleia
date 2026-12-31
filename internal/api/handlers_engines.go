package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/engines/manage"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// enginePingTimeout bounds validation of an engine endpoint.
const enginePingTimeout = 15 * time.Second

// isFKViolation reports a delete blocked by a foreign key: 23503 for NO
// ACTION, 23001 for ON DELETE RESTRICT (engines use RESTRICT).
func isFKViolation(e *db.PGError) bool {
	return manage.IsFKViolation(e)
}

func engineToPublic(e db.Engine) Engine {
	out := Engine{
		Id:           openapi_types.UUID(e.ID.Bytes),
		Name:         e.Name,
		Kind:         e.Kind,
		Class:        EngineClass(e.Class),
		ConnectionId: openapi_types.UUID(e.ConnectionID.Bytes),
		IdentityMode: EngineIdentityMode(e.IdentityMode),
		Enabled:      e.Enabled,
		DataPolicies: e.DataPolicies,
		CreatedAt:    pgTimestampToTime(e.CreatedAt),
	}
	// Cost routing is opt-in per engine (#550).
	costRouting := e.CostRoutingEnabled
	out.CostRoutingEnabled = &costRouting
	out.CostThresholdBytes = e.CostThresholdBytes
	out.UpdatedAt = pgTimestampToTimePtr(e.UpdatedAt)
	if e.CatalogConnectionID.Valid {
		id := openapi_types.UUID(e.CatalogConnectionID.Bytes)
		out.CatalogConnectionId = &id
	}
	return out
}

func bindingToPublic(logger *slog.Logger, b db.CatalogBinding) CatalogBinding {
	return CatalogBinding{
		Id:                openapi_types.UUID(b.ID.Bytes),
		CatalogId:         openapi_types.UUID(b.CatalogID.Bytes),
		EngineId:          openapi_types.UUID(b.EngineID.Bytes),
		EngineCatalogName: b.EngineCatalogName,
		Connector:         b.Connector,
		Mode:              CatalogBindingMode(b.Mode),
		Enabled:           b.Enabled,
		ExtraProps:        ptrExtraProps(logger, b.ExtraProps),
		LifecycleState:    ptrLifecycle(b.LifecycleState),
		LastErrorCode:     b.LastErrorCode,
		LastErrorMessage:  b.LastErrorMessage,
	}
}

func ptrExtraProps(logger *slog.Logger, raw []byte) *map[string]string {
	m := extraPropsOf(logger, raw)
	return &m
}

func ptrLifecycle(s string) *CatalogBindingLifecycleState {
	if s == "" {
		return nil
	}
	v := CatalogBindingLifecycleState(s)
	return &v
}

func engineNotFound() NotFoundJSONResponse {
	return NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "engine not found"}
}

// ListEngines returns every engine to an admin, else only the engines on the
// caller's connections. Members see the engines of a workspace with
// ListWorkspaceEngines.
func (h *CatalogHandlers) ListEngines(ctx context.Context, _ ListEnginesRequestObject) (ListEnginesResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ListEngines401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	engines, err := h.engineAdmin.List(ctx, p.UserID, p.IsAdmin())
	if err != nil {
		return nil, err
	}
	return ListEngines200JSONResponse(h.describeEngines(ctx, engines)), nil
}

func (h *CatalogHandlers) GetEngine(ctx context.Context, request GetEngineRequestObject) (GetEngineResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return GetEngine401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	eng, _, err := h.authz().Engine(ctx, p, db.UUID{Bytes: request.Id, Valid: true}, authz.ActRead)
	if errors.Is(err, authz.ErrNotFound) {
		return GetEngine404JSONResponse{NotFoundJSONResponse: engineNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetEngine200JSONResponse(h.describeEngine(ctx, eng)), nil
}

// CreateEngine atomically registers an engine-family connection and its
// federated engine. The engine starts without user-defined catalog bindings.
func (h *CatalogHandlers) CreateEngine(ctx context.Context, request CreateEngineRequestObject) (CreateEngineResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return CreateEngine401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	body := request.Body
	invalid := func(code ErrorCode, field, msg string) CreateEngineResponseObject {
		return CreateEngine422JSONResponse{UnprocessableEntityJSONResponse: (&configError{code: code, fields: []connections.FieldError{{Key: field, Message: msg}}}).response()}
	}
	if body == nil {
		return invalid(ErrorCodeValidationError, "body", "a body is required"), nil
	}
	if err := manage.CheckName(body.Name); err != nil {
		return invalid("validation_error", "name", err.Error()), nil
	}
	if !h.mayManageConnections(p) {
		return CreateEngine403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only admins may register engines"}}, nil
	}
	connID := db.UUID{Bytes: uuid.New(), Valid: true}
	ev := audit.Event{Action: audit.ConnectionCreate, ResourceType: "connection", ResourceID: idString(connID)}
	reg, resp, err := h.prepareRegistration(ctx, p, connID, ev, &body.Connection)
	if resp != nil {
		switch r := resp.(type) {
		case CreateCatalogConnection409JSONResponse:
			return CreateEngine409JSONResponse(r), nil
		case CreateCatalogConnection422JSONResponse:
			return CreateEngine422JSONResponse(r), nil
		default:
			return invalid("validation_error", "connection", "invalid engine connection"), nil
		}
	}
	if err != nil {
		return nil, err
	}
	if reg.params.AccessMode != nil || !connections.HasRole(reg.provider, connections.RoleFederated) || reg.provider.Family() != connections.FamilyEngine {
		return invalid("engine_unsupported", "connection.type", fmt.Sprintf("connections of type %q are not federated engine endpoints", reg.params.Type)), nil
	}
	if body.Connection.EngineIds != nil || body.Connection.CatalogRegistration != nil {
		return invalid("validation_error", "connection", "engine-family connections take no engine_ids or catalog_registration"), nil
	}

	source, refusal, err := h.engineCatalogSource(ctx, p, reg.provider, body.CatalogConnectionId)
	if err != nil {
		return nil, err
	}
	if refusal != "" {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return invalid(ErrorCodeValidationError, "catalog_connection_id", refusal), nil
	}

	pingCtx, cancel := context.WithTimeout(ctx, enginePingTimeout)
	defer cancel()
	if err := reg.provider.Ping(pingCtx, reg.config); err != nil {
		return invalid("engine_unreachable", "connection.config", connectionTestError(err)), nil
	}

	var created db.Engine
	stage := "connection"
	err = h.inRegistrationTx(ctx, func(q registrationStore) error {
		if _, err := q.CreateCatalogConnection(ctx, reg.params); err != nil {
			return err
		}
		stage = "engine"
		var err error
		created, err = manage.CreateFederatedIn(ctx, q, manage.NewFederatedEngine{
			Name: body.Name, Kind: reg.provider.EngineKind(), ConnectionID: connID, CreatedBy: p.UserID,
			CatalogConnectionID: source,
		})
		return err
	})
	if resp, ok := registrationConflict(stage, err); ok {
		if conflict, ok := resp.(CreateCatalogConnection409JSONResponse); ok {
			return CreateEngine409JSONResponse(conflict), nil
		}
		return nil, fmt.Errorf("map federated engine conflict: unexpected response %T", resp)
	}
	if err != nil {
		return nil, fmt.Errorf("register federated engine: %w", err)
	}
	h.catalogCache.Clear()
	h.audited(ctx, ev.Allowed())
	return CreateEngine201JSONResponse(h.withEngineActions(ctx, created)), nil
}

// engineCatalogSource checks the connection a new engine of provider takes its
// catalogs from (ADR 0032). It returns a zero id for an engine that takes none,
// and a refusal to send as a 422. It makes no outbound call, and answers an
// unknown connection and one the caller may not write alike.
func (h *CatalogHandlers) engineCatalogSource(ctx context.Context, p authz.Principal, provider connections.Provider, id *openapi_types.UUID) (source db.UUID, refusal string, err error) {
	kinds := connections.CatalogSourceKindsOf(provider)
	switch {
	case len(kinds) == 0 && id == nil:
		return db.UUID{}, "", nil
	case len(kinds) == 0:
		return db.UUID{}, fmt.Sprintf("engines of type %q take no catalog connection", provider.Kind()), nil
	case id == nil:
		return db.UUID{}, fmt.Sprintf("engines of type %q need a catalog connection", provider.Kind()), nil
	}
	refusal = fmt.Sprintf("must be a connection you manage, of a type engines of type %q take catalogs from: %v", provider.Kind(), kinds)
	source = db.UUID{Bytes: *id, Valid: true}
	conn, err := h.authz().Connection(ctx, p, source, authz.ActWrite)
	switch {
	case errors.Is(err, authz.ErrNotFound), errors.Is(err, authz.ErrForbidden):
		return db.UUID{}, refusal, nil
	case err != nil:
		return db.UUID{}, "", fmt.Errorf("check the catalog connection: %w", err)
	case !slices.Contains(kinds, connections.Kind(conn.Type)):
		return db.UUID{}, refusal, nil
	}
	return source, "", nil
}

func (h *CatalogHandlers) UpdateEngine(ctx context.Context, request UpdateEngineRequestObject) (UpdateEngineResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return UpdateEngine401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	id := db.UUID{Bytes: request.Id, Valid: true}
	current, _, err := h.authz().Engine(ctx, p, id, authz.ActWrite)
	switch {
	case errors.Is(err, authz.ErrNotFound):
		return UpdateEngine404JSONResponse{NotFoundJSONResponse: engineNotFound()}, nil
	case errors.Is(err, authz.ErrForbidden):
		return UpdateEngine403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only the connection owner or an admin may change this engine"}}, nil
	case err != nil:
		return nil, err
	}
	body := request.Body
	if body == nil {
		return UpdateEngine422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "a body is required")}, nil
	}
	// Validate before the write: a refused request must change nothing (#591).
	if body.CostThresholdBytes != nil {
		if *body.CostThresholdBytes < 1 {
			return UpdateEngine422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "cost_threshold_bytes must be at least 1")}, nil
		}
		if body.ClearCostThreshold != nil && *body.ClearCostThreshold {
			return UpdateEngine422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "cost_threshold_bytes and clear_cost_threshold are mutually exclusive")}, nil
		}
	}
	follows := current.CatalogConnectionID.Valid
	if follows && body.DataPolicies != nil && *body.DataPolicies {
		return UpdateEngine422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
			"the engine does not apply data policies", FieldError{Field: "data_policies", Code: FieldCodeNotAllowed},
		)}, nil
	}
	params := db.UpdateEngineParams{
		ID:                 id,
		Enabled:            body.Enabled,
		DataPolicies:       body.DataPolicies,
		CostRoutingEnabled: body.CostRoutingEnabled,
		CostThresholdBytes: body.CostThresholdBytes,
		ClearCostThreshold: body.ClearCostThreshold,
	}
	var eng db.Engine
	if body.DataPolicies != nil && !*body.DataPolicies && !follows && !h.settings.DataPolicy.External {
		// Turning data policies off checks the engine's bindings and writes
		// under the engine's row lock, which a new binding also takes, so a
		// catalog with policies cannot be bound in between (ADR 0028). With an
		// external OPA the engine's catalogs are withheld instead (ADR 0033).
		err = h.inTx(ctx, func(qtx db.Querier) error {
			if _, err := qtx.LockEngineForUpdate(ctx, id); err != nil {
				return err
			}
			serves, err := h.dataPolicies.EngineServesPoliciedCatalogs(ctx, uuid.UUID(request.Id))
			if err != nil {
				return err
			}
			if serves {
				return errPoliciesUnenforced
			}
			eng, err = qtx.UpdateEngine(ctx, params)
			return err
		})
	} else {
		// One UPDATE applies enabled and the settings together (#591).
		eng, err = h.engineAdmin.Update(ctx, params)
	}
	if errors.Is(err, errPoliciesUnenforced) {
		return UpdateEngine422JSONResponse{UnprocessableEntityJSONResponse: dataPoliciesUnenforced(
			"the engine has a binding of a catalog that has data policies",
		)}, nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateEngine200JSONResponse(h.withEngineActions(ctx, eng)), nil
}

// DeleteEngine removes an engine with its native catalogs and bindings. It is
// refused while managed bindings or running executions exist.
func (h *CatalogHandlers) DeleteEngine(ctx context.Context, request DeleteEngineRequestObject) (DeleteEngineResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return DeleteEngine401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	id := db.UUID{Bytes: request.Id, Valid: true}
	_, _, err = h.authz().Engine(ctx, p, id, authz.ActAdmin)
	switch {
	case errors.Is(err, authz.ErrNotFound):
		return DeleteEngine404JSONResponse{NotFoundJSONResponse: engineNotFound()}, nil
	case errors.Is(err, authz.ErrForbidden):
		return DeleteEngine403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only the connection owner or an admin may delete this engine"}}, nil
	case err != nil:
		return nil, err
	}

	var inUse *manage.InUseError
	err = h.engineAdmin.Delete(ctx, id)
	if errors.As(err, &inUse) {
		return DeleteEngine409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeEngineInUse, Message: inUse.Msg}}, nil
	}
	if err != nil {
		return nil, err
	}
	h.catalogCache.Clear()
	return DeleteEngine204Response{}, nil
}

func (h *CatalogHandlers) ListEngineBindings(ctx context.Context, request ListEngineBindingsRequestObject) (ListEngineBindingsResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ListEngineBindings401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	id := db.UUID{Bytes: request.Id, Valid: true}
	_, conn, err := h.authz().Engine(ctx, p, id, authz.ActRead)
	if errors.Is(err, authz.ErrNotFound) {
		return ListEngineBindings404JSONResponse{NotFoundJSONResponse: engineNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	bindings, err := h.engineAdmin.Bindings(ctx, id)
	if err != nil {
		return nil, err
	}
	visible := make([]db.CatalogBinding, 0, len(bindings))
	full := p.IsAdmin() || (conn.CreatedBy.Valid && conn.CreatedBy.Bytes == p.UserID.Bytes)
	for _, b := range bindings {
		// A grantee sees only the bindings of catalogs granted to them.
		if !full {
			if _, _, err := h.authz().Catalog(ctx, p, b.CatalogID, authz.ActRead); err != nil {
				if errors.Is(err, authz.ErrNotFound) {
					continue
				}
				return nil, err
			}
		}
		visible = append(visible, b)
	}
	return ListEngineBindings200JSONResponse(h.bindingResponses(ctx, visible)), nil
}

func (h *CatalogHandlers) ListCatalogBindings(ctx context.Context, request ListCatalogBindingsRequestObject) (ListCatalogBindingsResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ListCatalogBindings401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	id := db.UUID{Bytes: request.Id, Valid: true}
	if _, _, err := h.authz().Catalog(ctx, p, id, authz.ActRead); err != nil {
		if errors.Is(err, authz.ErrNotFound) {
			return ListCatalogBindings404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}}, nil
		}
		return nil, err
	}
	bindings, err := h.engineAdmin.CatalogBindings(ctx, id)
	if err != nil {
		return nil, err
	}
	return ListCatalogBindings200JSONResponse(h.bindingResponses(ctx, bindings)), nil
}
