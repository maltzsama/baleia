package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/bindings"
	catalogs "github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/catalogs/conns"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/db"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// ListCatalogConnections — GET /catalog-connections (#385). The caller's own
// connections; an admin sees every one, including the ownerless bootstrap
// connection, as authz.Connection allows.
func (h *CatalogHandlers) ListCatalogConnections(ctx context.Context, request ListCatalogConnectionsRequestObject) (ListCatalogConnectionsResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return ListCatalogConnections401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}

	visible, err := h.conns.List(ctx, p.UserID, p.IsAdmin())
	if err != nil {
		return nil, err
	}

	result := make([]CatalogConnection, 0, len(visible))
	for _, c := range visible {
		result = append(result, h.withConnectionActions(ctx, c))
	}
	return ListCatalogConnections200JSONResponse(result), nil
}

func (h *CatalogHandlers) CreateCatalogConnection(ctx context.Context, request CreateCatalogConnectionRequestObject) (CreateCatalogConnectionResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return CreateCatalogConnection401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	// The connection id is generated here, not by the database default: the
	// credentials are sealed with it as additional authenticated data.
	connID := db.UUID{Bytes: uuid.New(), Valid: true}
	ev := audit.Event{Action: audit.ConnectionCreate, ResourceType: "connection", ResourceID: idString(connID)}
	if !h.mayManageConnections(p) {
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
		return CreateCatalogConnection403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only admins may create connections"}}, nil
	}
	reg, resp, err := h.prepareRegistration(ctx, p, connID, ev, request.Body)
	if resp != nil || err != nil {
		return resp, err
	}
	switch {
	case reg.params.AccessMode == nil:
		return h.registerOnly(ctx, reg)
	case connections.AccessMode(*reg.params.AccessMode) == connections.AccessModeDirect:
		return h.registerDirect(ctx, reg)
	default:
		return h.registerFederated(ctx, reg)
	}
}

// prepareRegistration validates a create request and builds what is stored: the
// provider, its validated config, the resolved access mode and the connection
// columns with the credentials sealed under the new id. A refused request comes
// back as the response to send, and nothing has been written.
func (h *CatalogHandlers) prepareRegistration(ctx context.Context, p authz.Principal, connID db.UUID, ev audit.Event, body *CreateCatalogConnectionRequest) (registration, CreateCatalogConnectionResponseObject, error) {
	refuse := func(resp CreateCatalogConnectionResponseObject) (registration, CreateCatalogConnectionResponseObject, error) {
		return registration{}, resp, nil
	}
	if body == nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return refuse(CreateCatalogConnection422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "missing body")})
	}
	if !requiredName(body.Name) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return refuse(CreateCatalogConnection422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
			"name is required",
			FieldError{Field: "name", Code: FieldCodeRequired},
		)})
	}
	cfg, err := h.createConfig(connID, body)
	var ce *configError
	if errors.As(err, &ce) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return refuse(CreateCatalogConnection422JSONResponse{UnprocessableEntityJSONResponse: ce.response()})
	}
	if err != nil {
		return registration{}, nil, err
	}
	prov, err := h.provider(string(cfg.Kind))
	if errors.As(err, &ce) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return refuse(CreateCatalogConnection422JSONResponse{UnprocessableEntityJSONResponse: ce.response()})
	}
	if err != nil {
		return registration{}, nil, err
	}
	requestedMode := ""
	if body.AccessMode != nil {
		requestedMode = string(*body.AccessMode)
	}
	mode, err := accessMode(prov, requestedMode)
	if errors.As(err, &ce) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return refuse(CreateCatalogConnection422JSONResponse{UnprocessableEntityJSONResponse: ce.response()})
	}
	if err != nil {
		return registration{}, nil, err
	}
	config, connURL, credsEnc, err := storedColumns(h.core, cfg)
	if err != nil {
		h.logger.ErrorContext(ctx, "encrypt connection credentials", "err", err)
		return refuse(catalogConnectionEncryptionFailedJSONResponse{Code: ErrorCodeEncryptionFailed, Message: "could not encrypt the connection credentials"})
	}
	credentialsReadOnly := false
	if body.CredentialsReadOnly != nil {
		credentialsReadOnly = *body.CredentialsReadOnly
	}
	return registration{
		principal: p,
		event:     ev,
		body:      body,
		config:    cfg,
		provider:  prov,
		params: db.CreateCatalogConnectionParams{
			ID:                  connID,
			Name:                body.Name,
			Type:                string(cfg.Kind),
			AccessMode:          mode,
			Url:                 connURL,
			Config:              config,
			CredentialsEnc:      credsEnc,
			CredentialsReadOnly: credentialsReadOnly,
			CreatedBy:           p.UserID,
		},
	}, nil, nil
}

func (h *CatalogHandlers) GetCatalogConnection(ctx context.Context, request GetCatalogConnectionRequestObject) (GetCatalogConnectionResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return GetCatalogConnection401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}

	// Owner or global admin only; anyone else gets 404 so existence is not
	// revealed.
	conn, err := h.authz().Connection(ctx, p, db.UUID{Bytes: request.Id, Valid: true}, authz.ActRead)
	if err != nil {
		if errors.Is(err, authz.ErrNotFound) {
			return GetCatalogConnection404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog connection not found"}}, nil
		}
		return nil, err
	}

	// Never return the stored secret. Callers see only has_credentials.
	return GetCatalogConnection200JSONResponse(h.withConnectionActions(ctx, conn)), nil
}

func (h *CatalogHandlers) UpdateCatalogConnection(ctx context.Context, request UpdateCatalogConnectionRequestObject) (UpdateCatalogConnectionResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return UpdateCatalogConnection401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}

	connID := db.UUID{Bytes: request.Id, Valid: true}
	ev := audit.Event{Action: audit.ConnectionUpdate, ResourceType: "connection", ResourceID: idString(connID)}
	ctx = audit.WithAction(ctx, ev.Action)
	if !h.mayManageConnections(p) {
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
		return UpdateCatalogConnection403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only admins may edit connections"}}, nil
	}
	stored, err := h.authz().Connection(ctx, p, connID, authz.ActWrite)
	if err != nil {
		if errors.Is(err, authz.ErrNotFound) {
			return UpdateCatalogConnection404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog connection not found"}}, nil
		}
		return nil, err
	}

	// Only fields present in the request are written; the SQL COALESCE leaves
	// the others untouched, so concurrent PATCHes to different fields do not
	// overwrite each other.
	body := *request.Body
	params := db.UpdateCatalogConnectionParams{ID: connID, Name: body.Name, CredentialsReadOnly: body.CredentialsReadOnly}
	if body.Url != nil || body.Config != nil || body.Credentials != nil {
		cfg, err := h.updateConfig(stored, body)
		var ce *configError
		switch {
		case errors.As(err, &ce):
			h.audited(ctx, ev.Failed(audit.ReasonValidation))
			return UpdateCatalogConnection422JSONResponse{UnprocessableEntityJSONResponse: ce.response()}, nil
		case errors.Is(err, catalogs.ErrCredentialsUnreadable):
			h.logger.ErrorContext(ctx, "open connection credentials", "err", err)
			return catalogConnectionEncryptionFailedJSONResponse{Code: ErrorCodeEncryptionFailed, Message: "could not open the stored connection credentials"}, nil
		case err != nil:
			return nil, err
		}
		config, connURL, credsEnc, err := storedColumns(h.core, cfg)
		if err != nil {
			h.logger.ErrorContext(ctx, "encrypt connection credentials", "err", err)
			return catalogConnectionEncryptionFailedJSONResponse{Code: ErrorCodeEncryptionFailed, Message: "could not encrypt the connection credentials"}, nil
		}
		params.Config, params.Url, params.CredentialsEnc = config, &connURL, credsEnc
	}

	conn, err := h.conns.Update(ctx, params)
	if errors.Is(err, conns.ErrNameTaken) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalogConnection409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeConflict, Message: err.Error()}}, nil
	}
	if c, ok := warehouseConflict(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalogConnection409JSONResponse{ConflictJSONResponse: c}, nil
	}
	if err != nil {
		return nil, err
	}

	h.catalogCache.Clear()
	ev.Changes = connectionChanges(h.logger, stored, conn, body.Credentials)
	h.audited(ctx, ev.Allowed())
	if body.Url != nil || body.Config != nil || body.Credentials != nil {
		h.resyncConnectionBindings(ctx, p, connID)
	}
	return UpdateCatalogConnection200JSONResponse(h.withConnectionActions(ctx, conn)), nil
}

// resyncTimeout bounds one connection's re-apply, which outlives the request.
const resyncTimeout = 5 * time.Minute

// resyncLocks serializes the re-apply per connection, so two quick edits
// apply in order and each projection reads the latest stored connection. It
// covers one API replica; across replicas the reconciler and a manual sync
// repair a binding left on older settings.
var resyncLocks sync.Map // [16]byte -> *sync.Mutex

// resyncConnectionBindings applies the managed bindings of a connection to
// their engines again after its settings changed (#664). A binding's
// projection is built from the stored connection, so without this the engine
// keeps the catalog it was given before the edit until someone syncs the
// binding by hand. The edit has already succeeded: a binding that cannot be
// applied is left in error with the reason (it shows in Attention), and one
// whose projection cannot be built, or that the editor may not apply, is
// logged and audited. It runs detached from the request, so a client that
// disconnects does not leave bindings half applied.
func (h *CatalogHandlers) resyncConnectionBindings(ctx context.Context, p authz.Principal, connID db.UUID) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resyncTimeout)
	defer cancel()
	mu, _ := resyncLocks.LoadOrStore(connID.Bytes, &sync.Mutex{})
	if lock, ok := mu.(*sync.Mutex); ok {
		lock.Lock()
		defer lock.Unlock()
	}

	cats, err := h.topology.CatalogsOfConnection(ctx, connID)
	if err != nil {
		h.logger.ErrorContext(ctx, "list catalogs to re-apply bindings; sync them by hand", "connection_id", idString(connID), "err", err)
		return
	}
	ctx = audit.WithAction(ctx, audit.BindingSync)
	for _, c := range cats {
		bs, err := h.topology.BindingsOfCatalog(ctx, c.ID)
		if err != nil {
			h.logger.ErrorContext(ctx, "list bindings to re-apply; sync them by hand", "catalog_id", idString(c.ID), "err", err)
			continue
		}
		for _, b := range bs {
			if b.Mode == "managed" && b.Enabled {
				h.resyncBinding(ctx, p, b.ID)
			}
		}
	}
}

func (h *CatalogHandlers) resyncBinding(ctx context.Context, p authz.Principal, id db.UUID) {
	ev := audit.Event{Action: audit.BindingSync, ResourceType: "binding", ResourceID: idString(id)}
	cur, t, denied, invalid, err := h.managedBinding(ctx, p, id)
	switch {
	case denied != nil:
		// The editor may change the connection but not apply to this engine
		// (connections open to everyone): record it, an engine admin syncs.
		h.logger.WarnContext(ctx, "binding not re-applied: the editor may not apply it to the engine", "binding_id", idString(id))
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
		return
	case err != nil || invalid != nil:
		h.logger.WarnContext(ctx, "re-apply binding after a connection edit", "binding_id", idString(id), "err", err)
		return
	case !cur.Enabled: // disabled since it was listed (its catalog is being deleted)
		return
	}
	connector := ""
	if cur.Connector != nil {
		connector = *cur.Connector
	}
	proj, err := h.projectTarget(ctx, t, cur.EngineCatalogName, connector, extraPropsOf(h.logger, cur.ExtraProps))
	if err != nil {
		h.logger.WarnContext(ctx, "project binding after a connection edit", "binding_id", idString(id), "err", err)
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return
	}
	l := h.lifecycleOn(t.cluster, t.engine)
	synced, err := l.Sync(ctx, cur, proj)
	if err != nil {
		h.logger.WarnContext(ctx, "re-apply binding after a connection edit", "binding_id", idString(id), "err", err)
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return
	}
	h.observe(ctx, l)
	if synced.LifecycleState != bindings.StateActive {
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return
	}
	h.audited(ctx, ev.Allowed())
}

func (h *CatalogHandlers) DeleteCatalogConnection(ctx context.Context, request DeleteCatalogConnectionRequestObject) (DeleteCatalogConnectionResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return DeleteCatalogConnection401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}

	connID := db.UUID{Bytes: request.Id, Valid: true}
	ev := audit.Event{Action: audit.ConnectionDelete, ResourceType: "connection", ResourceID: idString(connID)}
	ctx = audit.WithAction(ctx, ev.Action)
	if _, err := h.authz().Connection(ctx, p, connID, authz.ActAdmin); err != nil {
		if errors.Is(err, authz.ErrNotFound) {
			return DeleteCatalogConnection404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog connection not found"}}, nil
		}
		return nil, err
	}

	err = h.conns.Delete(ctx, connID)
	if errors.Is(err, conns.ErrBacksEngine) || errors.Is(err, conns.ErrFeedsEngine) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return DeleteCatalogConnection409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeConnectionInUse, Message: err.Error()}}, nil
	}
	if err != nil {
		return nil, err
	}

	h.catalogCache.Clear()
	h.audited(ctx, ev.Allowed())
	return DeleteCatalogConnection204Response{}, nil
}

func (h *CatalogHandlers) TestCatalogConnection(ctx context.Context, request TestCatalogConnectionRequestObject) (TestCatalogConnectionResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return TestCatalogConnection401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}

	// Only the owner (or a global admin) may trigger a probe with the stored
	// credentials; checked before any outbound call.
	ev := audit.Event{Action: audit.ConnectionTest, ResourceType: "connection", ResourceID: idString(db.UUID{Bytes: request.Id, Valid: true})}
	ctx = audit.WithAction(ctx, ev.Action)
	conn, err := h.authz().Connection(ctx, p, db.UUID{Bytes: request.Id, Valid: true}, authz.ActWrite)
	if err != nil {
		if errors.Is(err, authz.ErrNotFound) {
			return TestCatalogConnection404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog connection not found"}}, nil
		}
		return nil, err
	}

	provider, cfg, err := h.connectionConfig(conn)
	if err != nil {
		code := classifyTestError(err)
		msg := codeMessages[code]
		ec := TestCatalogConnectionResultErrorCode(code)
		h.audited(ctx, testOutcome(ev, false))
		return TestCatalogConnection200JSONResponse{Success: false, Error: ptr(code + ": " + msg), ErrorCode: &ec, ErrorMessage: &msg}, nil
	}
	t, _, err := h.planTest(ctx, p, provider, cfg, conn.Name, nil)
	if err != nil {
		return nil, err
	}
	if t.catalogConfig, err = h.firstCatalogConfig(ctx, provider, conn.ID); err != nil {
		return nil, err
	}
	res := t.run(ctx)
	if res.Success {
		res.Version = &conn.Type
	}
	h.audited(ctx, testOutcome(ev, res.Success))
	return TestCatalogConnection200JSONResponse(res), nil
}

// TestCatalogConnectionChanges — POST /catalog-connections/{id}/test-changes
// (#1259): the checks on a stored connection with an edit applied, before the
// edit is saved. Nothing is persisted and no secret is returned.
func (h *CatalogHandlers) TestCatalogConnectionChanges(ctx context.Context, request TestCatalogConnectionChangesRequestObject) (TestCatalogConnectionChangesResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return TestCatalogConnectionChanges401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	connID := db.UUID{Bytes: request.Id, Valid: true}
	ev := audit.Event{Action: audit.ConnectionTest, ResourceType: "connection", ResourceID: idString(connID)}
	ctx = audit.WithAction(ctx, ev.Action)
	// The draft dials a host the editor chose with the stored credentials, so
	// it needs the same gate as saving the edit.
	if !h.mayManageConnections(p) {
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
		return TestCatalogConnectionChanges403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only admins may test connection changes"}}, nil
	}
	conn, err := h.authz().Connection(ctx, p, connID, authz.ActWrite)
	if err != nil {
		if errors.Is(err, authz.ErrNotFound) {
			return TestCatalogConnectionChanges404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog connection not found"}}, nil
		}
		return nil, err
	}
	if !h.connectionTests.allow(p.UserID.String(), time.Now()) {
		return TestCatalogConnectionChanges429JSONResponse{Code: ErrorCodeRateLimited, Message: "too many connection tests; try again in a minute"}, nil
	}
	if request.Body == nil {
		return TestCatalogConnectionChanges422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "missing body")}, nil
	}
	provider, cfg, err := h.draftConfig(conn, *request.Body)
	var ce *configError
	var cr *credentialsRequiredError
	switch {
	case errors.As(err, &cr):
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return TestCatalogConnectionChanges422JSONResponse{UnprocessableEntityJSONResponse: cr.response()}, nil
	case errors.As(err, &ce):
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return TestCatalogConnectionChanges422JSONResponse{UnprocessableEntityJSONResponse: ce.response()}, nil
	case errors.Is(err, catalogs.ErrCredentialsUnreadable):
		h.logger.ErrorContext(ctx, "open connection credentials", "err", err)
		return catalogConnectionEncryptionFailedJSONResponse{Code: ErrorCodeEncryptionFailed, Message: "could not open the stored connection credentials"}, nil
	case err != nil:
		return nil, err
	}
	name := conn.Name
	if request.Body.Name != nil && strings.TrimSpace(*request.Body.Name) != "" {
		name = strings.TrimSpace(*request.Body.Name)
	}
	t, _, err := h.planTest(ctx, p, provider, cfg, name, nil)
	if err != nil {
		return nil, err
	}
	if t.catalogConfig, err = h.firstCatalogConfig(ctx, provider, conn.ID); err != nil {
		return nil, err
	}
	res := t.run(ctx)
	if res.Success {
		res.Version = &conn.Type
	}
	h.audited(ctx, testOutcome(ev, res.Success))
	return TestCatalogConnectionChanges200JSONResponse(res), nil
}

// firstCatalogConfig is the configuration of the connection's first enabled
// catalog, which a stored connection's bind check binds with when its type
// declares a catalog schema; nil when it declares none or has no catalog.
func (h *core) firstCatalogConfig(ctx context.Context, provider connections.Provider, connID db.UUID) (map[string]string, error) {
	if len(connections.CatalogSchemaOf(provider)) == 0 {
		return nil, nil
	}
	cats, err := h.topology.CatalogsOfConnection(ctx, connID)
	if err != nil {
		return nil, fmt.Errorf("catalogs of connection: %w", err)
	}
	for _, c := range cats {
		if !c.Enabled {
			continue
		}
		values, err := c.ConfigValues()
		if err != nil {
			return nil, err
		}
		return values, nil
	}
	return nil, nil
}

// connectionConfig returns the provider of a stored connection and its
// decrypted config.
func (h *core) connectionConfig(conn db.CatalogConnection) (connections.Provider, connections.Config, error) {
	plain, err := catalogs.OpenCredentials(conn, h.keyring)
	if err != nil {
		return nil, connections.Config{}, err
	}
	kind := connections.Kind(conn.Type)
	provider, err := h.connections.Get(kind)
	if err != nil {
		return nil, connections.Config{}, err
	}
	cfg, err := providers.FromStored(h.connections, kind, conn.ID, conn.Url, conn.Config, plain)
	if err != nil {
		return nil, connections.Config{}, err
	}
	return provider, cfg, nil
}

// connectionTestError is the message a failed connection test returns. A
// dialer refusal gets a fixed message so the resolved address is never echoed.
func connectionTestError(err error) string {
	switch {
	case errors.Is(err, connections.ErrDeniedNetwork):
		return "connection_denied_network: the destination is not an allowed network address"
	case errors.Is(err, connections.ErrUnknownKind):
		return "provider_unsupported: this connection type cannot be tested yet"
	}
	return err.Error()
}

// ── helpers ───────────────────────────────────────────────────────────────────

func (h *core) ensurePersonalWorkspace(ctx context.Context, userID db.UUID) *db.Workspace {
	ws, err := h.access.PersonalWorkspace(ctx, userID)
	if err != nil {
		h.logger.WarnContext(ctx, "auto-create personal workspace failed", "err", err)
		return nil
	}
	return &ws
}

func dbCatalogConnectionToPublic(logger *slog.Logger, c db.CatalogConnection) CatalogConnection {
	id := openapi_types.UUID(c.ID.Bytes)
	var accessMode *CatalogConnectionAccessMode
	if c.AccessMode != nil {
		value := *c.AccessMode
		if value == "trino" {
			value = "federated"
		}
		mode := CatalogConnectionAccessMode(value)
		accessMode = &mode
	}
	return CatalogConnection{
		Id:                  id,
		Name:                c.Name,
		Type:                c.Type,
		AccessMode:          accessMode,
		Url:                 redactURLSecrets(c.Url),
		Config:              publicConfig(logger, c.Config),
		HasCredentials:      c.CredentialsEnc != nil && *c.CredentialsEnc != "",
		CredentialsReadOnly: c.CredentialsReadOnly,
		CreatedAt:           pgTimestampToTime(c.CreatedAt),
		UpdatedAt:           func() *time.Time { t := pgTimestampToTime(c.UpdatedAt); return &t }(),
	}
}

// Catalog handlers (ListCatalogs, CreateCatalog, GetCatalog, UpdateCatalog,
// DeleteCatalog, SyncCatalog, ReconcileTrino) and the write-through flow
// (Project + UpsertRegistry + DDL) live in handlers_catalogs_write.go.

// workspaceCatalogEntry describes one catalog-row in the per-workspace
// listing exposed to the UI. Fields mirror what the frontend DataSourceTree
// expects.
type workspaceCatalogEntry struct {
	ConnectionID   string `json:"connection_id"`
	ConnectionName string `json:"connection_name"`
	ConnectionType string `json:"connection_type"`
	CatalogName    string `json:"catalog_name"`
}

// ListWorkspaceCatalogs lists catalogs visible to a workspace. Source of
// truth is the catalogs table in PostgreSQL; the plugin loads them into
// Trino at boot. No more dynamic discovery via Polaris REST, no more
// ensureTrinoCatalogs — that was the path L1 of CR-017 removed.
func (h *CatalogHandlers) ListWorkspaceCatalogs(w http.ResponseWriter, r *http.Request) {
	wsID := chiURLParam(r, "id")
	userID := auth.UserIDFromContext(r.Context())

	cacheKey := wsID + ":" + userID
	if cached, ok := h.catalogCache.Get(cacheKey); ok {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(cached)
		return
	}

	p, err := authz.PrincipalFromContext(r.Context())
	if err != nil {
		h.writeAPIError(w, r, http.StatusUnauthorized, "unauthorized", "invalid user", nil)
		return
	}
	var wsUUID db.UUID
	if err := wsUUID.Scan(wsID); err != nil || !wsUUID.Valid {
		h.writeAPIError(w, r, http.StatusNotFound, "not_found", "workspace not found", nil)
		return
	}
	// Any member (or a global admin) may list; anyone else is told it does not exist.
	if _, err := h.authz().Workspace(r.Context(), p, wsUUID, authz.ActRead); err != nil {
		if errors.Is(err, authz.ErrNotFound) {
			h.writeAPIError(w, r, http.StatusNotFound, "not_found", "workspace not found", nil)
		} else {
			h.writeAPIError(w, r, http.StatusInternalServerError, "internal_error", "internal error", err)
		}
		return
	}

	// The scope is the catalogs granted to the workspace, and nothing else:
	// a personal workspace does not reach its owner's connections (ADR 0018).
	var entries []workspaceCatalogEntry
	seen := map[string]bool{}
	granted, err := h.topology.GrantedToWorkspace(r.Context(), wsUUID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list granted catalogs for workspace", "err", err)
		writeJSON(w, http.StatusOK, []workspaceCatalogEntry{})
		return
	}
	for _, row := range granted {
		// Only a name on Trino is unique; other names are unique per connection.
		name, key := row.Name, "id:"+uuidStr(row.ID)
		if row.TrinoCatalogName != nil {
			name = *row.TrinoCatalogName
			key = "trino:" + name
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		entries = append(entries, workspaceCatalogEntry{
			ConnectionID:   uuidStr(row.ConnectionID),
			ConnectionName: row.ConnectionName,
			ConnectionType: row.ConnectionType,
			CatalogName:    name,
		})
	}

	if entries == nil {
		entries = []workspaceCatalogEntry{}
	}
	h.catalogCache.Set(cacheKey, entries)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(entries)
}

// writeAPIError answers with a JSON error built by json.Marshal. The cause is
// logged, never returned: Trino and database error text can carry identifiers,
// paths and credentials.
func (h *core) writeAPIError(w http.ResponseWriter, r *http.Request, status int, code, message string, cause error) {
	rid := middleware.GetReqID(r.Context())
	if cause != nil {
		h.logger.ErrorContext(r.Context(), "explorer request failed", "code", code, "request_id", rid, "err", cause)
	}
	writeJSON(w, status, map[string]string{"code": code, "message": message, "request_id": rid})
}

func chiURLParam(r *http.Request, key string) string {
	return chi.URLParam(r, key)
}

func uuidStr(u db.UUID) string {
	return openapi_types.UUID(u.Bytes).String()
}

// catalogConnectionEncryptionFailedJSONResponse is the 500 returned when the
// credentials of a connection cannot be sealed on create or update (no key
// configured, or a crypto failure). Nothing is stored.
type catalogConnectionEncryptionFailedJSONResponse struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func (r catalogConnectionEncryptionFailedJSONResponse) VisitCreateCatalogConnectionResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	return json.NewEncoder(w).Encode(r)
}

func (r catalogConnectionEncryptionFailedJSONResponse) VisitUpdateCatalogConnectionResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	return json.NewEncoder(w).Encode(r)
}

func (r catalogConnectionEncryptionFailedJSONResponse) VisitTestCatalogConnectionChangesResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	return json.NewEncoder(w).Encode(r)
}
