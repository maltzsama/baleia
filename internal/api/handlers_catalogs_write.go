package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/bindings"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/catalogs/admin"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// ─────────────────────────────────────────────────────────────────────────
// Catalog handlers (CR-017 §I7): write-through flow to catalogs +
// trino_catalog_registry + Trino DDL (with @baleia-secret[...] placeholder).
//
// Source of truth for "which catalogs exist" is the catalogs table in
// PostgreSQL. The baleia-trino-catalog-store plugin loads them into Trino
// at boot. No more Polaris-REST dynamic discovery (L1).
// ─────────────────────────────────────────────────────────────────────────

// catalogDDLTimeout bounds every catalog DDL sent to Trino, so a stuck
// CREATE/DROP CATALOG surfaces as a sync error instead of blocking the request.
const catalogDDLTimeout = 30 * time.Second

func (h *core) authz() *authz.Checker {
	var q authz.Store = h.queries
	if h.store != nil {
		q = repo.New(h.store)
	}
	c := authz.New(q)
	if h.metrics.authz != nil {
		c.WithDenials(h.metrics.authz.Denied)
	}
	// A refused write is audited once, here, under the handler's action
	// (audit.WithAction); refused reads are not (#43).
	c.OnDeny(func(ctx context.Context, resource, id, reason string) {
		if action, ok := audit.ActionFrom(ctx); ok {
			h.audited(ctx, audit.Event{Action: action, ResourceType: resource, ResourceID: id, Outcome: audit.Denied, Reason: reason})
		}
	})
	return c
}

// ListCatalogs — GET /connections/{connection_id}/catalogs
func (h *CatalogHandlers) ListCatalogs(ctx context.Context, request ListCatalogsRequestObject) (ListCatalogsResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ListCatalogs401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	connID := db.UUID{Bytes: request.ConnectionId, Valid: true}
	if _, err := h.authz().Connection(ctx, p, connID, authz.ActRead); err != nil {
		if errors.Is(err, authz.ErrNotFound) {
			return ListCatalogs404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog connection not found"}}, nil
		}
		return nil, err
	}
	rows, err := h.topology.CatalogsOfConnection(ctx, connID)
	if err != nil {
		return nil, err
	}
	out := make([]Catalog, 0, len(rows))
	for _, r := range rows {
		out = append(out, h.catalogWithStatus(ctx, r))
	}
	return ListCatalogs200JSONResponse(out), nil
}

// CreateCatalog — POST /connections/{connection_id}/catalogs
// Write-through flow (CR-017 §I7b) through the Trino binder (#80): the
// catalog row and the registry row are written in one transaction, then
// CREATE CATALOG is sent.
func (h *CatalogHandlers) CreateCatalog(ctx context.Context, request CreateCatalogRequestObject) (CreateCatalogResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return CreateCatalog401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	connID := db.UUID{Bytes: request.ConnectionId, Valid: true}
	ev := audit.Event{Action: audit.CatalogCreate, ResourceType: "catalog"}
	ctx = audit.WithAction(ctx, ev.Action)
	conn, err := h.authz().Connection(ctx, p, connID, authz.ActWrite)
	if err != nil {
		switch {
		case errors.Is(err, authz.ErrNotFound):
			return CreateCatalog404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog connection not found"}}, nil
		case errors.Is(err, authz.ErrForbidden):
			return CreateCatalog403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "not allowed to create catalogs on this connection"}}, nil
		}
		return nil, err
	}
	if request.Body == nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalog422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{Code: ErrorCodeValidationError, Message: "missing body"}}, nil
	}
	body := *request.Body
	if len(body.Catalogs) == 0 {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalog422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{Code: ErrorCodeValidationError, Message: "catalogs are required"}}, nil
	}
	// The connection type drives the connectors, in the order the registry
	// declares them (ADR 0021 D.3, CR-08): one request output per catalog type.
	connectors := h.connections.CatalogTypes(connections.Kind(conn.Type))
	ordered, invalid := planCatalogOutputs(connectors, body)
	if invalid != nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalog422JSONResponse{UnprocessableEntityJSONResponse: *invalid}, nil
	}
	// The warehouse is optional: the binder requires it only for the catalog
	// types that address a warehouse (ADR 0021 D.7, CR-10).
	warehouse := ""
	if body.Warehouse != nil {
		warehouse = *body.Warehouse
	}
	extra := map[string]string{}
	if body.ExtraProps != nil {
		extra = *body.ExtraProps
	}
	catalogValues, rawConfig, invalid422, err := h.requestCatalogConfig(conn, body.Config)
	if err != nil {
		return nil, err
	}
	if invalid422 != nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalog422JSONResponse{UnprocessableEntityJSONResponse: *invalid422}, nil
	}

	if ordered[0].engineName == "" {
		return h.registerCatalogs(ctx, p, conn, body, ordered, rawConfig, ev)
	}

	cluster, err := h.topology.DefaultCluster(ctx)
	if err != nil {
		return nil, fmt.Errorf("get default cluster: %w", err)
	}
	if !cluster.EngineID.Valid {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalog422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeEngineUnsupported, "this deployment has no Trino engine to create the catalog on")}, nil
	}
	eng, err := h.topology.Engine(ctx, cluster.EngineID)
	if err != nil {
		return nil, err
	}
	// A partial multi-create must not leave cached catalog lists stale.
	defer func() {
		if h.catalogCache != nil {
			h.catalogCache.Clear()
		}
	}()

	// Share with: an active grant to the chosen workspace (ADR 0018 §3).
	shareWith, err := h.sharedWorkspace(ctx, body.ShareWithWorkspaceId)
	if errors.Is(err, ErrWorkspaceNotFound) {
		return CreateCatalog404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "workspace not found"}}, nil
	}
	if err != nil {
		return nil, err
	}

	l := h.lifecycleOn(cluster, eng)

	// Project every output up front so a validation failure surfaces before any
	// catalog row is written. The hive projection is re-done after its siblings
	// are provisioned, when table redirection can name them.
	type plan struct {
		out  catalogOutput
		proj bindings.Projection
	}
	plans := make([]plan, 0, len(ordered))
	for _, out := range ordered {
		spec := bindings.BindingSpec{EngineCatalog: out.engineName, Connector: out.connector, SourceRef: warehouse, Config: catalogValues, ExtraProps: extra}
		proj, err := h.projectBinding(ctx, conn, cluster.EngineID, db.UUID{}, spec)
		if bindingInvalid(err) {
			h.audited(ctx, ev.Failed(audit.ReasonValidation))
			return CreateCatalog422JSONResponse{UnprocessableEntityJSONResponse: bindingUnprocessable(err)}, nil
		}
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan{out, proj})
	}

	created := make([]Catalog, 0, len(plans))
	for _, pl := range plans {
		proj := pl.proj
		if pl.out.connector == "hive" {
			spec := bindings.BindingSpec{EngineCatalog: pl.out.engineName, Connector: pl.out.connector, SourceRef: warehouse, Config: catalogValues, ExtraProps: extra}
			proj, err = h.projectBinding(ctx, conn, cluster.EngineID, db.UUID{}, spec)
			if bindingInvalid(err) {
				h.audited(ctx, ev.Failed(audit.ReasonValidation))
				return CreateCatalog422JSONResponse{UnprocessableEntityJSONResponse: bindingUnprocessable(err)}, nil
			}
			if err != nil {
				return nil, err
			}
		}
		extraProps, _ := json.Marshal(extra)

		var cat db.Catalog
		var binding db.CatalogBinding
		txErr := h.inCatalogTx(ctx, func(q catalogWriteStore) error {
			c, err := q.CreateCatalog(ctx, db.CreateCatalogParams{
				ConnectionID:     connID,
				Name:             pl.out.name,
				Description:      body.Description,
				TrinoCatalogName: &pl.out.engineName,
				ClusterID:        cluster.ID,
				Warehouse:        &warehouse,
				Connector:        &proj.Connector,
				ExtraProps:       extraProps,
				Config:           rawConfig,
			})
			if err != nil {
				return err
			}
			cat = c
			binding, err = upsertPrimaryBinding(ctx, q, cluster, c, bindings.StateProvisioning, proj.Version)
			if err != nil {
				return err
			}
			if shareWith.Valid {
				_, err = q.UpsertWorkspaceCatalogGrant(ctx, db.UpsertWorkspaceCatalogGrantParams{
					WorkspaceID: shareWith,
					CatalogID:   c.ID,
					GrantedBy:   p.UserID,
				})
			}
			return err
		})
		if c, ok := warehouseConflict(txErr); ok {
			h.audited(ctx, ev.Failed(audit.ReasonConflict))
			return CreateCatalog409JSONResponse{ConflictJSONResponse: c}, nil
		}
		if txErr != nil {
			return nil, fmt.Errorf("create catalog: %w", txErr)
		}

		binding, err = l.Provision(ctx, binding, proj)
		if errors.Is(err, bindings.ErrConcurrentChange) {
			h.audited(ctx, withID(ev, cat.ID).Failed(audit.ReasonConflict))
			return CreateCatalog409JSONResponse{ConflictJSONResponse: concurrentChange(binding)}, nil
		}
		if err != nil {
			return nil, err
		}
		h.observe(ctx, l)
		h.startMetadataSync(ctx, cat.ID)
		created = append(created, h.catalogResponse(ctx, cat, binding, proj.Version))
	}
	ev.Changes = map[string]audit.Change{"catalogs": {To: fmt.Sprint(len(created))}}
	h.audited(ctx, ev.Allowed())
	return CreateCatalog201JSONResponse(created), nil
}

// upsertPrimaryBinding writes the managed binding a catalog's Trino columns
// describe, on its cluster's engine, entering state with the version it
// wants.
func upsertPrimaryBinding(ctx context.Context, q catalogWriteStore, cluster db.TrinoCluster, c db.Catalog, state, version string) (db.CatalogBinding, error) {
	return q.UpsertManagedBinding(ctx, db.UpsertManagedBindingParams{
		CatalogID: c.ID, EngineID: cluster.EngineID, EngineCatalogName: c.TrinoName(),
		Connector: c.Connector, ExtraProps: c.ExtraProps, Enabled: c.Enabled,
		LifecycleState: state, DesiredVersion: &version,
	})
}

// projectBinding projects a binding of conn through the Trino binder. A
// Hive-connector catalog of a metastore whose connection also exposes Iceberg
// or Delta catalogs on engineID gets Trino table redirection (#86).
func (h *CatalogHandlers) projectBinding(ctx context.Context, conn db.CatalogConnection, engineID, catalogID db.UUID, spec bindings.BindingSpec) (bindings.Projection, error) {
	_, cfg, err := h.connectionConfig(conn)
	if err != nil {
		return bindings.Projection{}, err
	}
	if spec.ExtraProps == nil {
		spec.ExtraProps = map[string]string{}
	}
	if err := bindings.HiveRedirection(ctx, h.stores.redirect, connections.Kind(conn.Type), conn.ID, engineID, catalogID, spec.Connector, spec.ExtraProps); err != nil {
		return bindings.Projection{}, err
	}
	return h.binder.Project(spec, cfg)
}

// catalogSpec is the binding a catalog row describes. Stored extra_props
// must be a flat string map; anything else is an invalid binding.
func catalogSpec(cat db.Catalog) (bindings.BindingSpec, error) {
	extra := map[string]string{}
	if len(cat.ExtraProps) > 0 && string(cat.ExtraProps) != "null" {
		if err := json.Unmarshal(cat.ExtraProps, &extra); err != nil {
			return bindings.BindingSpec{}, fmt.Errorf("%w: extra_props must be a flat string map", bindings.ErrInvalid)
		}
	}
	config, err := cat.ConfigValues()
	if err != nil {
		return bindings.BindingSpec{}, fmt.Errorf("%w: %w", bindings.ErrInvalid, err)
	}
	return bindings.BindingSpec{
		EngineCatalog: cat.TrinoName(), Connector: cat.ConnectorName(), SourceRef: cat.WarehouseName(),
		Config: config, ExtraProps: extra,
	}, nil
}

// requestCatalogConfig validates a request's catalog configuration against the
// catalog schema of conn's type. invalid is the 422 to send when it is refused.
func (h *core) requestCatalogConfig(conn db.CatalogConnection, values *map[string]string) (config map[string]string, raw []byte, invalid *UnprocessableEntityJSONResponse, err error) {
	p, err := h.connections.Get(connections.Kind(conn.Type))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("provider of connection %s: %w", conn.Type, err)
	}
	config, err = catalogConfig(p, values)
	var ce *configError
	if errors.As(err, &ce) {
		resp := ce.response()
		return nil, nil, &resp, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	raw, err = json.Marshal(config)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("encode catalog config: %w", err)
	}
	return config, raw, nil, nil
}

// projectCatalog projects a stored catalog.
func (h *CatalogHandlers) projectCatalog(ctx context.Context, conn db.CatalogConnection, engineID, catalogID db.UUID, cat db.Catalog) (bindings.Projection, error) {
	spec, err := catalogSpec(cat)
	if err != nil {
		return bindings.Projection{}, err
	}
	return h.projectBinding(ctx, conn, engineID, catalogID, spec)
}

// bindingInvalid reports a binding the request got wrong (422), as opposed
// to a server failure.
func bindingInvalid(err error) bool {
	return errors.Is(err, bindings.ErrInvalid) || errors.Is(err, bindings.ErrPropertyNotOverridable) ||
		errors.Is(err, bindings.ErrReservedName) || errors.Is(err, bindings.ErrUnsupportedSource) ||
		errors.Is(err, catalogs.ErrCredentialsUnreadable)
}

func bindingUnprocessable(err error) UnprocessableEntityJSONResponse {
	code := ErrorCodeValidationError
	switch {
	case errors.Is(err, bindings.ErrPropertyNotOverridable):
		code = ErrorCodePropertyNotOverridable
	case errors.Is(err, bindings.ErrReservedName):
		code = ErrorCodeReservedName
	case errors.Is(err, bindings.ErrUnsupportedSource):
		code = ErrorCodeBindingUnsupported
	case errors.Is(err, catalogs.ErrCredentialsUnreadable):
		code = ErrorCodeCredentialsUnreadable
	}
	field, msg := "", err.Error()
	var pe *bindings.PropertyError
	if errors.As(err, &pe) {
		field, msg = "extra_props."+pe.Key, pe.Err.Error()
	}
	out := UnprocessableEntityJSONResponse{Code: code, Message: err.Error(), Errors: []struct {
		Field   *string `json:"field,omitempty"`
		Message *string `json:"message,omitempty"`
	}{{Message: &msg}}}
	if field != "" {
		out.Errors[0].Field = &field
	}
	return out
}

// catalogAccessError maps an authz error to the generic not-found/forbidden
// messages; ok is false for any other error.
func catalogAccessError(err error) (notFound, forbidden bool) {
	return errors.Is(err, authz.ErrNotFound), errors.Is(err, authz.ErrForbidden)
}

// GetCatalog — GET /connections/{connection_id}/catalogs/{catalog_id}
func (h *CatalogHandlers) GetCatalog(ctx context.Context, request GetCatalogRequestObject) (GetCatalogResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return GetCatalog401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	connID := db.UUID{Bytes: request.ConnectionId, Valid: true}
	id := db.UUID{Bytes: request.CatalogId, Valid: true}
	cat, _, err := h.authz().CatalogOfConnection(ctx, p, connID, id, authz.ActRead)
	if err != nil {
		if nf, _ := catalogAccessError(err); nf {
			return GetCatalog404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}}, nil
		}
		return nil, err
	}
	return GetCatalog200JSONResponse(h.catalogWithStatus(ctx, cat)), nil
}

// UpdateCatalog — PATCH /connections/{connection_id}/catalogs/{catalog_id}
// Rename (trino_catalog_name change) → DROP old + soft-delete the old registry
// row + UPDATE the domain row (including the new name) + re-create under the
// new name. Other changes: UPDATE + DROP + registry upsert + CREATE.
func (h *CatalogHandlers) UpdateCatalog(ctx context.Context, request UpdateCatalogRequestObject) (UpdateCatalogResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return UpdateCatalog401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	connID := db.UUID{Bytes: request.ConnectionId, Valid: true}
	id := db.UUID{Bytes: request.CatalogId, Valid: true}
	ev := audit.Event{Action: audit.CatalogUpdate, ResourceType: "catalog", ResourceID: idString(id)}
	ctx = audit.WithAction(ctx, ev.Action)
	existing, conn, err := h.authz().CatalogOfConnection(ctx, p, connID, id, authz.ActWrite)
	if err != nil {
		nf, fb := catalogAccessError(err)
		switch {
		case nf:
			return UpdateCatalog404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}}, nil
		case fb:
			return UpdateCatalog403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "not allowed to modify this catalog"}}, nil
		}
		return nil, err
	}
	if request.Body == nil {
		return UpdateCatalog404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "missing body"}}, nil
	}
	if existing.Origin != "source" {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateCatalog422JSONResponse{UnprocessableEntityJSONResponse: notManaged()}, nil
	}
	body := *request.Body
	if !existing.ClusterID.Valid {
		return h.updateStoredCatalog(ctx, conn, existing, body, ev)
	}
	if body.TrinoCatalogName != nil && *body.TrinoCatalogName != "" && !validEngineCatalogName(*body.TrinoCatalogName) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateCatalog422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
			"trino_catalog_name must match ^[a-z][a-z0-9_]{0,62}$",
			FieldError{Field: "trino_catalog_name", Code: FieldCodeInvalidFormat},
		)}, nil
	}
	if body.Connector != nil && *body.Connector != "" && !validEngineCatalogName(*body.Connector) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateCatalog422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
			"connector must match ^[a-z][a-z0-9_]{0,62}$",
			FieldError{Field: "connector", Code: FieldCodeInvalidFormat},
		)}, nil
	}

	newTrinoName := existing.TrinoName()
	if body.TrinoCatalogName != nil && *body.TrinoCatalogName != "" {
		newTrinoName = *body.TrinoCatalogName
	}
	newWarehouse := existing.WarehouseName()
	if body.Warehouse != nil && *body.Warehouse != "" {
		newWarehouse = *body.Warehouse
	}
	newConnector := existing.ConnectorName()
	if body.Connector != nil && *body.Connector != "" {
		newConnector = *body.Connector
	}
	newName := existing.Name
	if body.Name != nil && *body.Name != "" {
		newName = *body.Name
	}
	extraProps := existing.ExtraProps
	if body.ExtraProps != nil && len(*body.ExtraProps) > 0 {
		extraProps, _ = json.Marshal(*body.ExtraProps)
	}
	// A new catalog configuration replaces the stored one; nil keeps it.
	var newConfig []byte
	if body.Config != nil {
		_, raw, invalid422, err := h.requestCatalogConfig(conn, body.Config)
		if err != nil {
			return nil, err
		}
		if invalid422 != nil {
			h.audited(ctx, ev.Failed(audit.ReasonValidation))
			return UpdateCatalog422JSONResponse{UnprocessableEntityJSONResponse: *invalid422}, nil
		}
		newConfig = raw
	}
	if newTrinoName != existing.TrinoName() {
		ev.Action = audit.CatalogRename
	}
	ev.Changes = catalogChanges(h.logger, existing, catalogEdit{
		name: newName, trinoName: newTrinoName, warehouse: newWarehouse, connector: newConnector,
		extraProps: extraProps, config: newConfig,
	})

	// The new binding must project before anything changes.
	cluster, eng, err := h.catalogEngine(ctx, existing)
	if err != nil {
		return nil, err
	}
	next := existing
	next.TrinoCatalogName, next.Warehouse, next.Connector, next.ExtraProps = &newTrinoName, &newWarehouse, &newConnector, extraProps
	if newConfig != nil {
		next.Config = newConfig
	}
	proj, err := h.projectCatalog(ctx, conn, eng.ID, existing.ID, next)
	if bindingInvalid(err) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateCatalog422JSONResponse{UnprocessableEntityJSONResponse: bindingUnprocessable(err)}, nil
	}
	if err != nil {
		return nil, err
	}

	cur, err := h.topology.ManagedBinding(ctx, existing.ID, eng.ID)
	if err != nil {
		return nil, fmt.Errorf("catalog binding: %w", err)
	}
	var updated db.Catalog
	var binding db.CatalogBinding
	err = h.inCatalogTx(ctx, func(q catalogWriteStore) error {
		u, err := q.UpdateCatalog(ctx, db.UpdateCatalogParams{
			ID:               id,
			Name:             newName,
			Description:      body.Description,
			Warehouse:        &newWarehouse,
			Connector:        &proj.Connector,
			ExtraProps:       extraProps,
			TrinoCatalogName: &newTrinoName,
			Config:           newConfig,
		})
		if err != nil {
			return err
		}
		updated = u
		// Guarded: only an active or failed binding may start a change; a
		// deleted catalog (disabled binding) is never re-created here.
		binding, err = q.UpdateBinding(ctx, db.UpdateBindingParams{
			ID: cur.ID, EngineCatalogName: u.TrinoName(), Connector: u.Connector, ExtraProps: u.ExtraProps, Enabled: cur.Enabled,
			LifecycleState: bindings.StateUpdating, DesiredVersion: &proj.Version, FromStates: []string{bindings.StateActive, bindings.StateError},
		})
		return err
	})
	if errors.Is(err, db.ErrNoRows) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalog409JSONResponse{ConflictJSONResponse: concurrentChange(cur)}, nil
	}
	if c, ok := warehouseConflict(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalog409JSONResponse{ConflictJSONResponse: c}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("update catalog: %w", err)
	}

	l := h.lifecycleOn(cluster, eng)
	if newTrinoName != existing.TrinoName() {
		binding, err = l.Rename(ctx, binding, existing.TrinoName(), cur.DesiredVersion, proj)
		if err == nil && binding.EngineCatalogName == existing.TrinoName() {
			// The new name could not be created: the catalog keeps its old one.
			old := existing.TrinoName()
			updated, err = h.topology.UpdateCatalog(ctx, db.UpdateCatalogParams{
				ID: id, Name: updated.Name, Description: updated.Description, Warehouse: updated.Warehouse,
				Connector: updated.Connector, ExtraProps: updated.ExtraProps, TrinoCatalogName: &old,
			})
		}
	} else {
		binding, err = l.Update(ctx, binding, proj)
	}
	if errors.Is(err, bindings.ErrConcurrentChange) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalog409JSONResponse{ConflictJSONResponse: concurrentChange(cur)}, nil
	}
	if err != nil {
		return nil, err
	}
	h.observe(ctx, l)
	h.catalogCache.Clear()
	h.startMetadataSync(ctx, updated.ID)
	h.audited(ctx, ev.Allowed())
	return UpdateCatalog200JSONResponse(h.catalogResponse(ctx, updated, binding, proj.Version)), nil
}

// errCatalogBound keeps an engine's definition of a bound catalog in step.
var errCatalogBound = errors.New("unbind the catalog from its engines before changing its warehouse or config")

// bindingOnlyField names the field of body that belongs to a binding when the
// catalog has no Trino cluster, or "". The stored connector may be sent back.
func bindingOnlyField(cat db.Catalog, body UpdateCatalogRequest) string {
	switch {
	case body.TrinoCatalogName != nil && *body.TrinoCatalogName != "":
		return "trino_catalog_name"
	case body.Connector != nil && *body.Connector != "" && *body.Connector != cat.ConnectorName():
		return "connector"
	case body.ExtraProps != nil && len(*body.ExtraProps) > 0:
		return "extra_props"
	}
	return ""
}

// updateStoredCatalog is UpdateCatalog for a catalog with no Trino cluster:
// only the store changes, no engine is called.
func (h *CatalogHandlers) updateStoredCatalog(ctx context.Context, conn db.CatalogConnection, cat db.Catalog, body UpdateCatalogRequest, ev audit.Event) (UpdateCatalogResponseObject, error) {
	refuse := func(invalid UnprocessableEntityJSONResponse) (UpdateCatalogResponseObject, error) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateCatalog422JSONResponse{UnprocessableEntityJSONResponse: invalid}, nil
	}
	if field := bindingOnlyField(cat, body); field != "" {
		return refuse(unprocessableFields(field+" is a Trino setting; bind the catalog to an engine instead",
			FieldError{Field: field, Code: FieldCodeNotAllowed}))
	}
	var config map[string]string
	var rawConfig []byte
	if body.Config != nil {
		values, raw, invalid, err := h.requestCatalogConfig(conn, body.Config)
		if err != nil {
			return nil, err
		}
		if invalid != nil {
			return refuse(*invalid)
		}
		config, rawConfig = values, raw
	}

	var updated db.Catalog
	var edit catalogEdit
	err := h.inTx(ctx, func(q db.Querier) error {
		if err := q.LockPublishedPolicies(ctx); err != nil {
			return err
		}
		if err := q.LockCatalogConnection(ctx, cat.ConnectionID); err != nil {
			return err
		}
		// A new binding takes the same lock before it is written.
		if err := q.LockCatalogForUpdate(ctx, cat.ID); err != nil {
			return err
		}
		// Read again under the lock: what the request leaves out keeps the
		// value of an edit that has just committed.
		var err error
		if cat, err = q.GetCatalogByID(ctx, cat.ID); err != nil {
			return err
		}
		edit = catalogEdit{name: cat.Name, warehouse: cat.WarehouseName(), connector: cat.ConnectorName(), extraProps: cat.ExtraProps, config: rawConfig}
		if body.Name != nil && *body.Name != "" {
			edit.name = *body.Name
		}
		if body.Warehouse != nil && *body.Warehouse != "" {
			edit.warehouse = *body.Warehouse
		}
		description := cat.Description
		if body.Description != nil {
			description = body.Description
		}
		redefines := edit.warehouse != cat.WarehouseName()
		if body.Config != nil {
			stored, err := cat.ConfigValues()
			if err != nil {
				return err
			}
			redefines = redefines || !maps.Equal(config, stored)
		}
		if redefines {
			all, err := q.ListBindingsByCatalog(ctx, cat.ID)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(all, func(b db.CatalogBinding) bool { return b.Mode == "managed" }) {
				return errCatalogBound
			}
		}
		updated, err = q.UpdateCatalog(ctx, db.UpdateCatalogParams{
			ID: cat.ID, Name: edit.name, Description: description, Warehouse: &edit.warehouse,
			Connector: cat.Connector, ExtraProps: cat.ExtraProps, Config: edit.config,
		})
		return err
	})
	if errors.Is(err, errCatalogBound) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalog409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeCatalogInUse, Message: err.Error()}}, nil
	}
	if c, ok := warehouseConflict(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalog409JSONResponse{ConflictJSONResponse: c}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("update catalog: %w", err)
	}
	h.catalogCache.Clear()
	h.startMetadataSync(ctx, updated.ID)
	ev.Changes = catalogChanges(h.logger, cat, edit)
	h.audited(ctx, ev.Allowed())
	return UpdateCatalog200JSONResponse(h.catalogWithStatus(ctx, updated)), nil
}

// DeleteCatalog — DELETE /connections/{connection_id}/catalogs/{catalog_id}
// Soft delete (enabled=false) + soft-delete registry row + DROP at Trino.
func (h *CatalogHandlers) DeleteCatalog(ctx context.Context, request DeleteCatalogRequestObject) (DeleteCatalogResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return DeleteCatalog401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	connID := db.UUID{Bytes: request.ConnectionId, Valid: true}
	id := db.UUID{Bytes: request.CatalogId, Valid: true}
	ev := audit.Event{Action: audit.CatalogDelete, ResourceType: "catalog", ResourceID: idString(id)}
	ctx = audit.WithAction(ctx, ev.Action)
	cat, _, err := h.authz().CatalogOfConnection(ctx, p, connID, id, authz.ActWrite)
	if err != nil {
		nf, fb := catalogAccessError(err)
		switch {
		case nf:
			return DeleteCatalog404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}}, nil
		case fb:
			return DeleteCatalog403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "not allowed to delete this catalog"}}, nil
		}
		return nil, err
	}

	if cat.Origin != "source" {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return DeleteCatalog422JSONResponse{UnprocessableEntityJSONResponse: notManaged()}, nil
	}
	if !cat.ClusterID.Valid {
		err := h.retireCatalog(ctx, cat)
		if errors.Is(err, admin.ErrBindingBusy) {
			h.audited(ctx, ev.Failed(audit.ReasonConflict))
			return DeleteCatalog409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeBindingBusy, Message: err.Error()}}, nil
		}
		if err != nil {
			return nil, err
		}
		h.catalogCache.Clear()
		h.audited(ctx, ev.Allowed())
		return DeleteCatalog204Response{}, nil
	}
	cluster, eng, err := h.catalogEngine(ctx, cat)
	if err != nil {
		return nil, err
	}
	binding, err := h.topology.ManagedBinding(ctx, cat.ID, eng.ID)
	if err != nil {
		return nil, fmt.Errorf("catalog binding: %w", err)
	}
	if err := h.inCatalogTx(ctx, func(q catalogWriteStore) error {
		if err := q.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: id, Enabled: false}); err != nil {
			return err
		}
		return q.DisableManagedBindingsOfCatalog(ctx, id)
	}); err != nil {
		return nil, err
	}
	// A failed drop leaves the binding deprovisioning with the error; the
	// reconciler (#37) retries. The catalog is gone for users either way.
	l := h.lifecycleOn(cluster, eng)
	if _, err := l.Deprovision(ctx, binding); err != nil && !errors.Is(err, bindings.ErrConcurrentChange) {
		return nil, err
	}
	h.observe(ctx, l)
	h.catalogCache.Clear()
	h.audited(ctx, ev.Allowed())
	return DeleteCatalog204Response{}, nil
}

// SyncCatalog — POST /catalogs/{catalog_id}/sync
func (h *CatalogHandlers) SyncCatalog(ctx context.Context, request SyncCatalogRequestObject) (SyncCatalogResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return SyncCatalog401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	id := db.UUID{Bytes: request.CatalogId, Valid: true}
	ev := audit.Event{Action: audit.CatalogSync, ResourceType: "catalog", ResourceID: idString(id)}
	ctx = audit.WithAction(ctx, ev.Action)
	cat, conn, err := h.authz().Catalog(ctx, p, id, authz.ActWrite)
	if err != nil {
		nf, fb := catalogAccessError(err)
		switch {
		case nf:
			return SyncCatalog404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}}, nil
		case fb:
			return SyncCatalog403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "not allowed to sync this catalog"}}, nil
		}
		return nil, err
	}
	if cat.Origin != "source" {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return SyncCatalog422JSONResponse{UnprocessableEntityJSONResponse: notManaged()}, nil
	}
	if !cat.ClusterID.Valid {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return SyncCatalog422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeNotSupported,
			"this catalog has no Trino cluster of its own; sync its bindings one by one")}, nil
	}
	cluster, eng, err := h.catalogEngine(ctx, cat)
	if err != nil {
		return nil, err
	}
	binding, err := h.topology.ManagedBinding(ctx, cat.ID, eng.ID)
	if err != nil {
		return nil, fmt.Errorf("catalog binding: %w", err)
	}
	// A projection failure (e.g. unreadable credentials) fails closed before
	// touching Trino.
	proj, err := h.projectCatalog(ctx, conn, eng.ID, cat.ID, cat)
	if err != nil {
		c := h.catalogResponse(ctx, cat, binding, "")
		msg, status := err.Error(), CatalogSyncStatusError
		c.SyncError, c.SyncStatus = &msg, &status
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return SyncCatalog409JSONResponse(c), nil
	}
	l := h.lifecycleOn(cluster, eng)
	synced, err := l.Sync(ctx, binding, proj)
	if errors.Is(err, bindings.ErrConcurrentChange) {
		c := h.catalogResponse(ctx, cat, binding, "")
		msg := "the catalog's binding is " + binding.LifecycleState + "; it cannot be synced now"
		c.SyncError = &msg
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return SyncCatalog409JSONResponse(c), nil
	}
	if err != nil {
		return nil, err
	}
	binding = synced
	h.observe(ctx, l)
	c := h.catalogResponse(ctx, cat, binding, proj.Version)
	if binding.LifecycleState != bindings.StateActive {
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return SyncCatalog409JSONResponse(c), nil
	}
	h.audited(ctx, ev.Allowed())
	return SyncCatalog200JSONResponse(c), nil
}

// ReconcileTrino — POST /trino/reconcile
// Read-only comparison of the registry vs live Trino catalog list. It exposes
// every catalog in the cluster, so it is for global administrators only.
func (h *CatalogHandlers) ReconcileTrino(ctx context.Context, request ReconcileTrinoRequestObject) (ReconcileTrinoResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ReconcileTrino401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	if err := p.RequireAdmin(); err != nil {
		return ReconcileTrino403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "administrator role required"}}, nil
	}
	cluster, err := h.topology.DefaultCluster(ctx)
	if err != nil {
		return nil, fmt.Errorf("default trino cluster: %w", err)
	}
	if !cluster.EngineID.Valid {
		return ReconcileTrino422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeEngineUnsupported, "the default Trino cluster has no engine")}, nil
	}
	run, unsupported, err := h.reconcile(ctx, cluster.EngineID, request.Params.DryRun == nil || *request.Params.DryRun)
	if err != nil {
		return nil, err
	}
	if unsupported != nil {
		return ReconcileTrino422JSONResponse{UnprocessableEntityJSONResponse: *unsupported}, nil
	}
	return ReconcileTrino200JSONResponse(run), nil
}

// ─────────────────────────────────────────────────────────────────────────
// helpers
// ─────────────────────────────────────────────────────────────────────────

func dbCatalogToPublic(c db.Catalog) Catalog {
	id := openapi_types.UUID(c.ID.Bytes)
	connID := openapi_types.UUID(c.ConnectionID.Bytes)
	out := Catalog{
		Id:               &id,
		ConnectionId:     &connID,
		Name:             &c.Name,
		TrinoCatalogName: c.TrinoCatalogName,
		Warehouse:        c.Warehouse,
		Connector:        c.Connector,
		Config:           publicCatalogConfig(c),
		Enabled:          &c.Enabled,
		CreatedAt:        pgTimestampToTimePtr(c.CreatedAt),
		UpdatedAt:        pgTimestampToTimePtr(c.UpdatedAt),
		Description:      c.Description,
	}
	return out
}

// publicCatalogConfig is a catalog's configuration for responses. Catalog
// values are never secret (connections.CatalogConfigurer); a stored value that
// does not decode is answered as empty.
func publicCatalogConfig(c db.Catalog) *map[string]string {
	config, err := c.ConfigValues()
	if err != nil {
		config = map[string]string{}
	}
	return &config
}

func pgTimestampToTimePtr(ts db.Timestamptz) *time.Time {
	t := pgTimestampToTime(ts)
	if t.IsZero() {
		return nil
	}
	return &t
}
