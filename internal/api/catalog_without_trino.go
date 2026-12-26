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

// Catalogs registered without Trino (ADR 0032): the catalog row and its grant,
// with no cluster, binding or DDL. Binding one to an engine is a separate step.

// unboundCatalogs is a validated request for catalogs without Trino.
type unboundCatalogs struct {
	outputs     []catalogOutput
	description *string
	warehouse   string
	config      []byte
	shareWith   db.UUID
	grantedBy   db.UUID
}

// checkWithoutTrino refuses what a catalog without Trino cannot be or carry.
func checkWithoutTrino(p connections.Provider, body CreateCatalogRequest) *UnprocessableEntityJSONResponse {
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

// insertWithoutTrino writes the catalogs of connID and their grants in q's
// transaction.
func insertWithoutTrino(ctx context.Context, q catalogWriteStore, connID db.UUID, u unboundCatalogs) ([]db.Catalog, error) {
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

// publishWithoutTrino refreshes what depends on committed catalogs and returns
// them. Their metadata is read from the catalog itself, so it needs no engine.
func (h *CatalogHandlers) publishWithoutTrino(ctx context.Context, made []db.Catalog) []Catalog {
	h.catalogCache.Clear()
	cats := make([]Catalog, 0, len(made))
	for _, cat := range made {
		h.startMetadataSync(ctx, cat.ID)
		cats = append(cats, h.catalogWithStatus(ctx, cat))
	}
	return cats
}

// createWithoutTrino is CreateCatalog for entries without a Trino name.
func (h *CatalogHandlers) createWithoutTrino(ctx context.Context, p authz.Principal, conn db.CatalogConnection, body CreateCatalogRequest, outputs []catalogOutput, config []byte, ev audit.Event) (CreateCatalogResponseObject, error) {
	provider, err := h.connections.Get(connections.Kind(conn.Type))
	if err != nil {
		return nil, fmt.Errorf("provider of connection %s: %w", conn.Type, err)
	}
	if invalid := checkWithoutTrino(provider, body); invalid != nil {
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
	u := unboundCatalogs{
		outputs: outputs, description: body.Description, warehouse: *body.Warehouse,
		config: config, shareWith: shareWith, grantedBy: p.UserID,
	}
	var made []db.Catalog
	if err := h.inCatalogTx(ctx, func(q catalogWriteStore) error {
		var err error
		made, err = insertWithoutTrino(ctx, q, conn.ID, u)
		return err
	}); err != nil {
		return nil, fmt.Errorf("create catalog: %w", err)
	}
	cats := h.publishWithoutTrino(ctx, made)
	ev.Changes = map[string]audit.Change{"catalogs": {To: fmt.Sprint(len(cats))}}
	h.audited(ctx, ev.Allowed())
	return CreateCatalog201JSONResponse(cats), nil
}

// registerWithoutTrino creates a federated connection and its catalogs without
// engines, in one transaction.
func (h *CatalogHandlers) registerWithoutTrino(ctx context.Context, r registration, reg CreateCatalogRequest) (CreateCatalogConnectionResponseObject, error) {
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
	if invalid := checkWithoutTrino(r.provider, reg); invalid != nil {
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
	u := unboundCatalogs{
		outputs: outputs, description: reg.Description, warehouse: *reg.Warehouse,
		config: config, shareWith: shareWith, grantedBy: r.principal.UserID,
	}

	var (
		conn  db.CatalogConnection
		made  []db.Catalog
		stage = "connection"
	)
	txErr := h.inRegistrationTx(ctx, func(q registrationStore) error {
		var err error
		if conn, err = q.CreateCatalogConnection(ctx, r.params); err != nil {
			return err
		}
		stage = "catalog"
		made, err = insertWithoutTrino(ctx, q, conn.ID, u)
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
	return h.registered(ctx, r, conn, nil, h.publishWithoutTrino(ctx, made)), nil
}
