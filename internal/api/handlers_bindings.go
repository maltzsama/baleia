package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"

	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/bindings"
	"github.com/maltzsama/baleia/internal/db"
)

// The binding API (#80). Managed bindings are written here and by the catalog
// handlers; the binding a catalog was created with on its Trino cluster's
// engine (its "primary" binding) also keeps the catalog's Trino columns in
// step, which the explorer, Lens and retrievers still read.

func bindingNotFound() NotFoundJSONResponse {
	return NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "binding not found"}
}

func unprocessable(code ErrorCode, msg string) UnprocessableEntityJSONResponse {
	return UnprocessableEntityJSONResponse{Code: code, Message: msg, Errors: []struct {
		Field   *string `json:"field,omitempty"`
		Message *string `json:"message,omitempty"`
	}{{Message: &msg}}}
}

// unprocessableFields is the code-keyed variant of unprocessable (#67): the UI
// translates each FieldError code next to its input instead of showing msg.
func unprocessableFields(msg string, fields ...FieldError) UnprocessableEntityJSONResponse {
	out := unprocessable(ErrorCodeValidationError, msg)
	out.Fields = &fields
	return out
}

func extraPropsOf(logger *slog.Logger, raw []byte) map[string]string {
	out := map[string]string{}
	decodeStored(logger, raw, &out, "extra_props")
	return out
}

// bindingTarget is everything a write on one binding needs.
type bindingTarget struct {
	catalog db.Catalog
	conn    db.CatalogConnection // the catalog's source connection
	engine  db.Engine
	cluster db.TrinoCluster
}

// follows reports whether the engine takes its bindings from a connection
// (ADR 0032). Such a binding is checked, taken off or put back, never applied.
func (t bindingTarget) follows() bool { return t.engine.CatalogConnectionID.Valid }

// primary reports whether b is the binding the catalog's Trino columns
// describe.
func (t bindingTarget) primary() bool { return t.catalog.ClusterID == t.cluster.ID }

// bindingAccess resolves a catalog and an engine for a binding write: write
// access to both, a source catalog and an engine with a binder.
func (h *CatalogHandlers) bindingAccess(ctx context.Context, p authz.Principal, catalogID, engineID db.UUID) (bindingTarget, *notFoundOrForbidden, *UnprocessableEntityJSONResponse, error) {
	t, denied, invalid, err := h.bindingEnds(ctx, p, catalogID, engineID)
	if err != nil || denied != nil || invalid != nil {
		return bindingTarget{}, denied, invalid, err
	}
	t, invalid, err = h.withCluster(ctx, t)
	return t, nil, invalid, err
}

// bindingEnds is the catalog and engine of a binding write: write access to
// both and a source catalog.
func (h *CatalogHandlers) bindingEnds(ctx context.Context, p authz.Principal, catalogID, engineID db.UUID) (bindingTarget, *notFoundOrForbidden, *UnprocessableEntityJSONResponse, error) {
	cat, conn, err := h.authz().Catalog(ctx, p, catalogID, authz.ActWrite)
	if nf, fb := catalogAccessError(err); nf || fb {
		return bindingTarget{}, &notFoundOrForbidden{notFound: nf, what: "catalog"}, nil, nil
	} else if err != nil {
		return bindingTarget{}, nil, nil, err
	}
	eng, _, err := h.authz().Engine(ctx, p, engineID, authz.ActWrite)
	if nf, fb := catalogAccessError(err); nf || fb {
		return bindingTarget{}, &notFoundOrForbidden{notFound: nf, what: "engine"}, nil, nil
	} else if err != nil {
		return bindingTarget{}, nil, nil, err
	}
	if cat.Origin != "source" {
		u := unprocessable(ErrorCodeBindingUnsupported, "native catalogs belong to their engine and are not bound")
		return bindingTarget{}, nil, &u, nil
	}
	return bindingTarget{catalog: cat, conn: conn, engine: eng}, nil, nil, nil
}

// withCluster adds what applying a binding to its engine needs.
func (h *CatalogHandlers) withCluster(ctx context.Context, t bindingTarget) (bindingTarget, *UnprocessableEntityJSONResponse, error) {
	if t.engine.Kind != h.binder.EngineKind() {
		u := unprocessable(ErrorCodeBindingUnsupported, "engine kind "+t.engine.Kind+" has no binder")
		return bindingTarget{}, &u, nil
	}
	cluster, err := h.topology.ClusterOfEngine(ctx, t.engine.ID)
	if errors.Is(err, db.ErrNoRows) {
		u := unprocessable(ErrorCodeBindingUnsupported, "the engine has no Trino cluster")
		return bindingTarget{}, &u, nil
	}
	if err != nil {
		return bindingTarget{}, nil, err
	}
	t.cluster = cluster
	return t, nil, nil
}

type notFoundOrForbidden struct {
	notFound bool
	what     string
}

func (e *notFoundOrForbidden) notFoundResponse() NotFoundJSONResponse {
	return NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: e.what + " not found"}
}

func (e *notFoundOrForbidden) forbiddenResponse() ForbiddenJSONResponse {
	return ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "not allowed to bind this " + e.what}
}

// bindingConflict maps a unique violation of catalog_bindings to a 409.
func bindingConflict(err error) (ConflictJSONResponse, bool) {
	pg, ok := db.AsPGError(err)
	if !ok || pg.Code != "23505" {
		return ConflictJSONResponse{}, false
	}
	if pg.ConstraintName == "catalog_bindings_catalog_id_engine_id_key" {
		return ConflictJSONResponse{Code: ErrorCodeBindingExists, Message: "the catalog is already bound to this engine"}, true
	}
	return ConflictJSONResponse{Code: ErrorCodeNameInUse, Message: "the engine already has a catalog of that name"}, true
}

// syncPrimaryCatalog keeps the catalog's Trino columns in step with its
// primary binding.
func syncPrimaryCatalog(ctx context.Context, q primaryCatalogStore, t bindingTarget, b db.CatalogBinding) error {
	if !t.primary() {
		return nil
	}
	name := b.EngineCatalogName
	updated, err := q.UpdateCatalog(ctx, db.UpdateCatalogParams{
		ID: t.catalog.ID, Name: t.catalog.Name, Description: t.catalog.Description, Warehouse: t.catalog.Warehouse,
		Connector: b.Connector, ExtraProps: b.ExtraProps, TrinoCatalogName: &name,
	})
	if err != nil {
		return err
	}
	if updated.Enabled != b.Enabled {
		return q.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: t.catalog.ID, Enabled: b.Enabled})
	}
	return nil
}

// projectTarget projects the binding of t's catalog named name on t's engine.
func (h *CatalogHandlers) projectTarget(ctx context.Context, t bindingTarget, name, connector string, extra map[string]string) (bindings.Projection, error) {
	spec, err := h.bindingSpec(t, name, connector, extra)
	if err != nil {
		return bindings.Projection{}, err
	}
	return h.projectBinding(ctx, t.conn, t.engine.ID, t.catalog.ID, spec)
}

func (h *core) bindingSpec(t bindingTarget, name, connector string, extra map[string]string) (bindings.BindingSpec, error) {
	ref := ""
	if t.catalog.SourceRef != nil {
		ref = *t.catalog.SourceRef
	}
	config, err := t.catalog.ConfigValues()
	if err != nil {
		return bindings.BindingSpec{}, fmt.Errorf("%w: %w", bindings.ErrInvalid, err)
	}
	return bindings.BindingSpec{EngineCatalog: name, Connector: connector, SourceRef: ref, Config: config, ExtraProps: extra}, nil
}

// sameDefinition reports whether an engine would get the same catalog from a and
// b. The configs are compared by value: a backend may reformat stored JSON.
func sameDefinition(a, b db.Catalog) bool {
	x, errA := a.ConfigValues()
	y, errB := b.ConfigValues()
	return errA == nil && errB == nil && maps.Equal(x, y) && a.Enabled == b.Enabled &&
		a.WarehouseName() == b.WarehouseName()
}

func (h *CatalogHandlers) CreateCatalogBinding(ctx context.Context, request CreateCatalogBindingRequestObject) (CreateCatalogBindingResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return CreateCatalogBinding401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	ev := audit.Event{Action: audit.BindingCreate, ResourceType: "binding"}
	ctx = audit.WithAction(ctx, ev.Action)
	if request.Body == nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "missing body")}, nil
	}
	body := *request.Body
	t, denied, invalid, err := h.bindingAccess(ctx, p, db.UUID{Bytes: request.Id, Valid: true}, db.UUID{Bytes: body.EngineId, Valid: true})
	switch {
	case err != nil:
		return nil, err
	case denied != nil && denied.notFound:
		return CreateCatalogBinding404JSONResponse{NotFoundJSONResponse: denied.notFoundResponse()}, nil
	case denied != nil:
		return CreateCatalogBinding403JSONResponse{ForbiddenJSONResponse: denied.forbiddenResponse()}, nil
	case invalid != nil:
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: *invalid}, nil
	}
	connector, extra := "", map[string]string{}
	if body.Connector != nil {
		connector = *body.Connector
	}
	if body.ExtraProps != nil {
		extra = *body.ExtraProps
	}
	if !validEngineCatalogName(body.EngineCatalogName) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
			"engine_catalog_name must match ^[a-z][a-z0-9_]{0,62}$",
			FieldError{Field: "engine_catalog_name", Code: FieldCodeInvalidFormat},
		)}, nil
	}
	proj, err := h.projectTarget(ctx, t, body.EngineCatalogName, connector, extra)
	if bindingInvalid(err) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: bindingUnprocessable(err)}, nil
	}
	if err != nil {
		return nil, err
	}
	rawExtra, _ := json.Marshal(extra)

	var created db.CatalogBinding
	txErr := h.inTx(ctx, func(qtx db.Querier) error {
		// The catalog and engine rows stay locked until the binding commits,
		// so neither a publish or rollback of the catalog's policies nor
		// turning the engine's data_policies flag off can slip in between the
		// check and the insert (ADR 0028). A publish locks catalogs before
		// engines too. The published pointer comes first: keeping the catalog's
		// Trino columns in step locks it.
		if err := qtx.LockPublishedPolicies(ctx); err != nil {
			return err
		}
		if err := qtx.LockCatalogConnection(ctx, t.catalog.ConnectionID); err != nil {
			return err
		}
		if err := qtx.LockCatalogForUpdate(ctx, t.catalog.ID); err != nil {
			return err
		}
		// proj was built before the lock: an edit may have replaced what it holds.
		stored, err := qtx.GetCatalogByID(ctx, t.catalog.ID)
		if err != nil {
			return err
		}
		if !sameDefinition(t.catalog, stored) {
			return bindings.ErrConcurrentChange
		}
		t.catalog = stored
		eng, err := qtx.LockEngineForUpdate(ctx, t.engine.ID)
		if err != nil {
			return err
		}
		unenforced, err := h.policiesUnenforced(ctx, t.catalog, eng)
		if err != nil {
			return err
		}
		if unenforced {
			return errPoliciesUnenforced
		}
		b, err := qtx.CreateManagedBinding(ctx, db.CreateManagedBindingParams{
			CatalogID: t.catalog.ID, EngineID: t.engine.ID, EngineCatalogName: proj.EngineCatalog,
			Connector: &proj.Connector, ExtraProps: rawExtra, DesiredVersion: &proj.Version,
		})
		if err != nil {
			return err
		}
		created = b
		return syncPrimaryCatalog(ctx, qtx, t, b)
	})
	if errors.Is(txErr, errPoliciesUnenforced) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: dataPoliciesUnenforced(
			"the catalog has data policies and the engine does not enforce them",
		)}, nil
	}
	if errors.Is(txErr, bindings.ErrConcurrentChange) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return CreateCatalogBinding409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeConcurrentChange, Message: "the catalog changed while this request ran; retry"}}, nil
	}
	if c, ok := bindingConflict(txErr); ok {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return CreateCatalogBinding409JSONResponse{ConflictJSONResponse: c}, nil
	}
	if c, ok := warehouseConflict(txErr); ok {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return CreateCatalogBinding409JSONResponse{ConflictJSONResponse: c}, nil
	}
	if txErr != nil {
		return nil, fmt.Errorf("create binding: %w", txErr)
	}
	l := h.lifecycleOn(t.cluster, t.engine)
	created, err = l.Provision(ctx, created, proj)
	if errors.Is(err, bindings.ErrConcurrentChange) {
		h.audited(ctx, withID(ev, created.ID).Failed(audit.ReasonConflict))
		return CreateCatalogBinding409JSONResponse{ConflictJSONResponse: concurrentChange(created)}, nil
	}
	if err != nil {
		return nil, err
	}
	h.observe(ctx, l)
	h.catalogCache.Clear()
	h.audited(ctx, withID(ev, created.ID).Allowed())
	return CreateCatalogBinding201JSONResponse(h.bindingResponse(ctx, created, proj.Version)), nil
}

// managedBinding loads a binding for a write: it must exist and the caller
// must be allowed to write its catalog and engine. It must also be managed,
// unless its engine follows a connection: the callers handle that case.
func (h *CatalogHandlers) managedBinding(ctx context.Context, p authz.Principal, id db.UUID) (db.CatalogBinding, bindingTarget, *notFoundOrForbidden, *UnprocessableEntityJSONResponse, error) {
	b, err := h.topology.Binding(ctx, id)
	if errors.Is(err, db.ErrNoRows) {
		return db.CatalogBinding{}, bindingTarget{}, &notFoundOrForbidden{notFound: true, what: "binding"}, nil, nil
	}
	if err != nil {
		return db.CatalogBinding{}, bindingTarget{}, nil, nil, err
	}
	t, denied, invalid, err := h.bindingEnds(ctx, p, b.CatalogID, b.EngineID)
	if denied != nil && denied.notFound {
		denied.what = "binding" // never reveal which half was hidden
	}
	if err != nil || denied != nil || invalid != nil || t.follows() {
		return b, t, denied, invalid, err
	}
	if t, invalid, err = h.withCluster(ctx, t); err != nil || invalid != nil {
		return b, t, nil, invalid, err
	}
	if b.Mode != "managed" {
		u := unprocessable(ErrorCodeBindingNotManaged, "only managed bindings are changed through Baleia; this one is "+b.Mode)
		return b, t, nil, &u, nil
	}
	return b, t, nil, nil, nil
}

func (h *CatalogHandlers) UpdateCatalogBinding(ctx context.Context, request UpdateCatalogBindingRequestObject) (UpdateCatalogBindingResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return UpdateCatalogBinding401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	ev := audit.Event{Action: audit.BindingUpdate, ResourceType: "binding", ResourceID: idString(db.UUID{Bytes: request.Id, Valid: true})}
	ctx = audit.WithAction(ctx, ev.Action)
	cur, t, denied, invalid, err := h.managedBinding(ctx, p, db.UUID{Bytes: request.Id, Valid: true})
	switch {
	case err != nil:
		return nil, err
	case denied != nil && denied.notFound:
		return UpdateCatalogBinding404JSONResponse{NotFoundJSONResponse: bindingNotFound()}, nil
	case denied != nil:
		return UpdateCatalogBinding403JSONResponse{ForbiddenJSONResponse: denied.forbiddenResponse()}, nil
	case invalid != nil:
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: *invalid}, nil
	}
	if request.Body == nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "missing body")}, nil
	}
	body := *request.Body
	if t.follows() {
		return h.setFollowingBinding(ctx, ev, cur, t, body)
	}
	name, extra, enabled := cur.EngineCatalogName, extraPropsOf(h.logger, cur.ExtraProps), cur.Enabled
	if body.EngineCatalogName != nil {
		if !validEngineCatalogName(*body.EngineCatalogName) {
			h.audited(ctx, ev.Failed(audit.ReasonValidation))
			return UpdateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
				"engine_catalog_name must match ^[a-z][a-z0-9_]{0,62}$",
				FieldError{Field: "engine_catalog_name", Code: FieldCodeInvalidFormat},
			)}, nil
		}
		name = *body.EngineCatalogName
	}
	if body.ExtraProps != nil {
		extra = *body.ExtraProps
	}
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	connector := ""
	if cur.Connector != nil {
		connector = *cur.Connector
	}
	proj, err := h.projectTarget(ctx, t, name, connector, extra)
	if bindingInvalid(err) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: bindingUnprocessable(err)}, nil
	}
	if err != nil {
		return nil, err
	}
	rawExtra, _ := json.Marshal(extra)

	// The state the change enters, and the states it may start from.
	state, from := bindings.StateUpdating, []string{bindings.StateActive, bindings.StateError}
	switch {
	case !enabled && cur.Enabled:
		state, from = bindings.StateDeprovisioning, []string{bindings.StateActive, bindings.StateError, bindings.StateProvisioning, bindings.StateUpdating}
	case !enabled:
		state, from = cur.LifecycleState, []string{bindings.StateDisabled, bindings.StateDeprovisioning}
	case !cur.Enabled:
		state, from = bindings.StateProvisioning, []string{bindings.StateDisabled, bindings.StateDeprovisioning}
	}
	var updated db.CatalogBinding
	txErr := h.inTx(ctx, func(qtx db.Querier) error {
		if err := qtx.LockPublishedPolicies(ctx); err != nil {
			return err
		}
		b, err := qtx.UpdateBinding(ctx, db.UpdateBindingParams{
			ID: cur.ID, EngineCatalogName: name, Connector: &proj.Connector, ExtraProps: rawExtra, Enabled: enabled,
			LifecycleState: state, DesiredVersion: &proj.Version, FromStates: from,
		})
		if err != nil {
			return err
		}
		updated = b
		return syncPrimaryCatalog(ctx, qtx, t, b)
	})
	if errors.Is(txErr, db.ErrNoRows) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalogBinding409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{
			Code: ErrorCodeConcurrentChange, Message: "the binding is " + cur.LifecycleState + "; retry when it settles",
		}}, nil
	}
	if c, ok := bindingConflict(txErr); ok {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalogBinding409JSONResponse{ConflictJSONResponse: c}, nil
	}
	if c, ok := warehouseConflict(txErr); ok {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalogBinding409JSONResponse{ConflictJSONResponse: c}, nil
	}
	if txErr != nil {
		return nil, fmt.Errorf("update binding: %w", txErr)
	}

	l := h.lifecycleOn(t.cluster, t.engine)
	switch {
	case !enabled && cur.Enabled:
		updated, err = l.Deprovision(ctx, updated)
	case !enabled:
		// stays disabled: nothing on the engine
	case !cur.Enabled:
		updated, err = l.Provision(ctx, updated, proj)
	case name != cur.EngineCatalogName:
		updated, err = l.Rename(ctx, updated, cur.EngineCatalogName, cur.DesiredVersion, proj)
		if err == nil && updated.EngineCatalogName == cur.EngineCatalogName && t.primary() {
			err = syncPrimaryCatalog(ctx, h.stores.primary, t, updated) // the rename was reverted
		}
	default:
		updated, err = l.Update(ctx, updated, proj)
	}
	if errors.Is(err, bindings.ErrConcurrentChange) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalogBinding409JSONResponse{ConflictJSONResponse: concurrentChange(cur)}, nil
	}
	if err != nil {
		return nil, err
	}
	h.observe(ctx, l)
	h.catalogCache.Clear()
	h.audited(ctx, ev.Allowed())
	return UpdateCatalogBinding200JSONResponse(h.bindingResponse(ctx, updated, proj.Version)), nil
}

func (h *CatalogHandlers) DeleteCatalogBinding(ctx context.Context, request DeleteCatalogBindingRequestObject) (DeleteCatalogBindingResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return DeleteCatalogBinding401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	ev := audit.Event{Action: audit.BindingDelete, ResourceType: "binding", ResourceID: idString(db.UUID{Bytes: request.Id, Valid: true})}
	ctx = audit.WithAction(ctx, ev.Action)
	cur, t, denied, invalid, err := h.managedBinding(ctx, p, db.UUID{Bytes: request.Id, Valid: true})
	switch {
	case err != nil:
		return nil, err
	case denied != nil && denied.notFound:
		return DeleteCatalogBinding404JSONResponse{NotFoundJSONResponse: bindingNotFound()}, nil
	case denied != nil:
		return DeleteCatalogBinding403JSONResponse{ForbiddenJSONResponse: denied.forbiddenResponse()}, nil
	case invalid != nil:
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return DeleteCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: *invalid}, nil
	}
	if t.follows() {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return DeleteCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeBindingNotManaged,
			"the engine keeps a binding for each catalog of its connection; disable this one to take the catalog off the engine")}, nil
	}
	if t.primary() {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return DeleteCatalogBinding409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{
			Code: ErrorCodeBindingIsPrimary, Message: "this is the catalog's own binding on its Trino cluster; delete the catalog instead",
		}}, nil
	}
	l := h.lifecycleOn(t.cluster, t.engine)
	gone := cur
	if cur.LifecycleState != bindings.StateDisabled {
		gone, err = l.Deprovision(ctx, cur)
	}
	if errors.Is(err, bindings.ErrConcurrentChange) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return DeleteCatalogBinding409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeConcurrentChange, Message: "the binding changed; retry"}}, nil
	}
	if err != nil {
		return nil, err
	}
	h.observe(ctx, l)
	if gone.LifecycleState != bindings.StateDisabled {
		msg := "the engine did not drop the catalog; the binding stays deprovisioning and is retried"
		if gone.LastErrorMessage != nil {
			msg += ": " + *gone.LastErrorMessage
		}
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return DeleteCatalogBinding409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeDropFailed, Message: msg}}, nil
	}
	if err := h.topology.DeleteBinding(ctx, cur.ID); err != nil {
		return nil, err
	}
	h.catalogCache.Clear()
	h.audited(ctx, ev.Allowed())
	return DeleteCatalogBinding204Response{}, nil
}

func (h *CatalogHandlers) SyncCatalogBinding(ctx context.Context, request SyncCatalogBindingRequestObject) (SyncCatalogBindingResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return SyncCatalogBinding401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	ev := audit.Event{Action: audit.BindingSync, ResourceType: "binding", ResourceID: idString(db.UUID{Bytes: request.Id, Valid: true})}
	ctx = audit.WithAction(ctx, ev.Action)
	cur, t, denied, invalid, err := h.managedBinding(ctx, p, db.UUID{Bytes: request.Id, Valid: true})
	switch {
	case err != nil:
		return nil, err
	case denied != nil && denied.notFound:
		return SyncCatalogBinding404JSONResponse{NotFoundJSONResponse: bindingNotFound()}, nil
	case denied != nil:
		return SyncCatalogBinding403JSONResponse{ForbiddenJSONResponse: denied.forbiddenResponse()}, nil
	case invalid != nil:
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return SyncCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: *invalid}, nil
	}
	if !cur.Enabled {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return SyncCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeBindingDisabled, "enable the binding to apply it")}, nil
	}
	if t.follows() {
		return h.checkFollowingBinding(ctx, ev, cur)
	}
	connector := ""
	if cur.Connector != nil {
		connector = *cur.Connector
	}
	proj, err := h.projectTarget(ctx, t, cur.EngineCatalogName, connector, extraPropsOf(h.logger, cur.ExtraProps))
	if bindingInvalid(err) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return SyncCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: bindingUnprocessable(err)}, nil
	}
	if err != nil {
		out := h.bindingResponse(ctx, cur, "")
		msg, status := err.Error(), CatalogBindingSyncStatusError
		out.LastErrorMessage, out.SyncStatus = &msg, &status
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return SyncCatalogBinding409JSONResponse(out), nil
	}
	l := h.lifecycleOn(t.cluster, t.engine)
	synced, err := l.Sync(ctx, cur, proj)
	if errors.Is(err, bindings.ErrConcurrentChange) {
		out := h.bindingResponse(ctx, cur, "")
		msg := "the binding is " + cur.LifecycleState + "; it cannot be synced now"
		out.LastErrorMessage = &msg
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return SyncCatalogBinding409JSONResponse(out), nil
	}
	if err != nil {
		return nil, err
	}
	h.observe(ctx, l)
	out := h.bindingResponse(ctx, synced, proj.Version)
	if synced.LifecycleState != bindings.StateActive {
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return SyncCatalogBinding409JSONResponse(out), nil
	}
	h.audited(ctx, ev.Allowed())
	return SyncCatalogBinding200JSONResponse(out), nil
}

func (h *CatalogHandlers) GetEngineBindingSupport(ctx context.Context, request GetEngineBindingSupportRequestObject) (GetEngineBindingSupportResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return GetEngineBindingSupport401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	eng, _, err := h.authz().Engine(ctx, p, db.UUID{Bytes: request.Id, Valid: true}, authz.ActRead)
	if errors.Is(err, authz.ErrNotFound) {
		return GetEngineBindingSupport404JSONResponse{NotFoundJSONResponse: engineNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	out := GetEngineBindingSupport200JSONResponse{}
	if h.binder == nil || eng.Kind != h.binder.EngineKind() {
		return out, nil
	}
	// Compatibility data comes from the connection type registry; the binder
	// only contributes engine-specific reserved names and protected keys
	// (ADR 0021 CR-05).
	protected, reserved := h.binder.ProtectedKeyPatterns(), h.binder.ReservedNames()
	for _, p := range h.connections.All() {
		connectors := h.connections.CatalogTypes(p.Kind())
		if len(connectors) == 0 {
			continue
		}
		out[string(p.Kind())] = BindingSupport{Connectors: connectors, ProtectedKeyPatterns: protected, ReservedNames: reserved}
	}
	return out, nil
}
