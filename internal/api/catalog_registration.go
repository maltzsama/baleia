package api

import (
	"context"
	"errors"
	"fmt"

	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// A catalog belongs to its connection (ADR 0032): registering one writes the
// catalog and its grant. Binding it to an engine is a separate step.

// catalogRegistration is a validated request to register catalogs.
type catalogRegistration struct {
	outputs     []catalogOutput
	description *string
	warehouse   string
	config      []byte
	shareWith   db.UUID
	grantedBy   db.UUID
}

// checkCatalogRegistration refuses what a catalog alone cannot be or carry.
func checkCatalogRegistration(p connections.Provider, body CreateCatalogRequest) *UnprocessableEntityJSONResponse {
	var r UnprocessableEntityJSONResponse
	switch {
	case p.Family() != connections.FamilyIceberg:
		r = trinoNameRequired("trino_catalog_name is required for this connection type")
	case body.Warehouse == nil || *body.Warehouse == "":
		r = unprocessableFields("warehouse is required without a trino_catalog_name",
			FieldError{Field: "warehouse", Code: FieldCodeRequired})
	case body.ExtraProps != nil && len(*body.ExtraProps) > 0:
		r = unprocessableFields("extra_props are Trino properties and need a trino_catalog_name",
			FieldError{Field: "extra_props", Code: FieldCodeNotAllowed})
	default:
		return nil
	}
	return &r
}

// sharedWorkspace resolves a request's "share with" workspace, the zero value
// when it names none.
func (h *CatalogHandlers) sharedWorkspace(ctx context.Context, id *openapi_types.UUID) (db.UUID, error) {
	if id == nil {
		return db.UUID{}, nil
	}
	if err := requireWorkspaceAccess(ctx, h.access, *id); err != nil {
		return db.UUID{}, err
	}
	return db.UUID{Bytes: *id, Valid: true}, nil
}

// insertCatalogs writes the catalogs of connID and their grants in q's
// transaction.
func insertCatalogs(ctx context.Context, q catalogWriteStore, connID db.UUID, u catalogRegistration) ([]db.Catalog, error) {
	made := make([]db.Catalog, 0, len(u.outputs))
	for _, out := range u.outputs {
		cat, err := q.CreateCatalog(ctx, db.CreateCatalogParams{
			ConnectionID: connID,
			Name:         out.name,
			Description:  u.description,
			Warehouse:    &u.warehouse,
			Connector:    &out.connector,
			Config:       u.config,
		})
		if err != nil {
			return nil, err
		}
		if u.shareWith.Valid {
			if _, err := q.UpsertWorkspaceCatalogGrant(ctx, db.UpsertWorkspaceCatalogGrantParams{
				WorkspaceID: u.shareWith, CatalogID: cat.ID, GrantedBy: u.grantedBy,
			}); err != nil {
				return nil, err
			}
		}
		made = append(made, cat)
	}
	return made, nil
}

// publishCatalogs refreshes what depends on committed catalogs and returns
// them. Their metadata is read from the catalog itself, so it needs no engine.
func (h *CatalogHandlers) publishCatalogs(ctx context.Context, made []db.Catalog) []Catalog {
	h.catalogCache.Clear()
	cats := make([]Catalog, 0, len(made))
	for _, cat := range made {
		h.startMetadataSync(ctx, cat.ID)
		cats = append(cats, h.catalogWithStatus(ctx, cat))
	}
	return cats
}

// registerCatalogs is CreateCatalog when the request asks for no engine binding.
func (h *CatalogHandlers) registerCatalogs(ctx context.Context, p authz.Principal, conn db.CatalogConnection, body CreateCatalogRequest, outputs []catalogOutput, config []byte, ev audit.Event) (CreateCatalogResponseObject, error) {
	provider, err := h.connections.Get(connections.Kind(conn.Type))
	if err != nil {
		return nil, fmt.Errorf("provider of connection %s: %w", conn.Type, err)
	}
	if invalid := checkCatalogRegistration(provider, body); invalid != nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateCatalog422JSONResponse{UnprocessableEntityJSONResponse: *invalid}, nil
	}
	shareWith, err := h.sharedWorkspace(ctx, body.ShareWithWorkspaceId)
	if errors.Is(err, ErrWorkspaceNotFound) {
		return CreateCatalog404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "workspace not found"}}, nil
	}
	if err != nil {
		return nil, err
	}
	u := catalogRegistration{
		outputs: outputs, description: body.Description, warehouse: *body.Warehouse,
		config: config, shareWith: shareWith, grantedBy: p.UserID,
	}
	var made []db.Catalog
	err = h.inCatalogTx(ctx, func(q catalogWriteStore) error {
		var err error
		made, err = insertCatalogs(ctx, q, conn.ID, u)
		return err
	})
	if c, ok := warehouseConflict(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return CreateCatalog409JSONResponse{ConflictJSONResponse: c}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("create catalog: %w", err)
	}
	cats := h.publishCatalogs(ctx, made)
	ev.Changes = map[string]audit.Change{"catalogs": {To: fmt.Sprint(len(cats))}}
	h.audited(ctx, ev.Allowed())
	return CreateCatalog201JSONResponse(cats), nil
}

// registerWithCatalogs creates a federated connection and its catalogs without
// engines, in one transaction.
func (h *CatalogHandlers) registerWithCatalogs(ctx context.Context, r registration, reg CreateCatalogRequest) (CreateCatalogConnectionResponseObject, error) {
	fail := func(resp CreateCatalogConnectionResponseObject) (CreateCatalogConnectionResponseObject, error) {
		h.audited(ctx, r.event.Failed(audit.ReasonValidation))
		return resp, nil
	}
	refuse := func(invalid UnprocessableEntityJSONResponse) (CreateCatalogConnectionResponseObject, error) {
		return fail(CreateCatalogConnection422JSONResponse{UnprocessableEntityJSONResponse: invalid})
	}
	outputs, invalid := planCatalogOutputs(h.connections.CatalogTypes(r.config.Kind), reg)
	if invalid != nil {
		return refuse(*invalid)
	}
	if invalid := checkCatalogRegistration(r.provider, reg); invalid != nil {
		return refuse(*invalid)
	}
	_, config, invalid, err := h.requestCatalogConfig(db.CatalogConnection{Type: r.params.Type}, reg.Config)
	if err != nil {
		return nil, err
	}
	if invalid != nil {
		return refuse(*invalid)
	}
	shareWith, err := h.sharedWorkspace(ctx, reg.ShareWithWorkspaceId)
	if errors.Is(err, ErrWorkspaceNotFound) {
		return fail(CreateCatalogConnection404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "workspace not found"}})
	}
	if err != nil {
		return nil, err
	}
	u := catalogRegistration{
		outputs: outputs, description: reg.Description, warehouse: *reg.Warehouse,
		config: config, shareWith: shareWith, grantedBy: r.principal.UserID,
	}

	var (
		conn  db.CatalogConnection
		made  []db.Catalog
		stage = "connection"
	)
	txErr := h.inRegistrationTx(ctx, func(q registrationStore) error {
		if err := q.LockPublishedPolicies(ctx); err != nil {
			return err
		}
		var err error
		if conn, err = q.CreateCatalogConnection(ctx, r.params); err != nil {
			return err
		}
		stage = "catalog"
		made, err = insertCatalogs(ctx, q, conn.ID, u)
		return err
	})
	if resp, ok := registrationConflict(stage, txErr); ok {
		h.audited(ctx, r.event.Failed(audit.ReasonConflict))
		return resp, nil
	}
	if txErr != nil {
		h.logger.ErrorContext(ctx, "register federated connection failed", "stage", stage, "err", txErr)
		return nil, fmt.Errorf("register federated connection: %w", txErr)
	}
	return h.registered(ctx, r, conn, nil, h.publishCatalogs(ctx, made)), nil
}
