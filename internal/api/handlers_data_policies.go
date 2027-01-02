package api

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/icebergrest"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/datapolicy/viewsql"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// DataPolicyHandlers serve row filters and column masks (ADR 0028, #1144):
// authoring on the admin plane of each catalog, publication into signed
// revisions, and the integration status of each engine.
type DataPolicyHandlers struct {
	*core
	policies  *repo.DataPolicies
	publisher *datapolicy.Publisher
	// views reads the views of the catalogs bound to enforcing engines;
	// inspectViews in production.
	views func(ctx context.Context) (datapolicy.ViewInspection, error)
}

// dataPolicyStatusStale is how long an engine's OPA status report stays
// current; OPA reports at every bundle download, a few times a minute.
const dataPolicyStatusStale = 10 * time.Minute

// viewConnectors are the Trino connectors that can hold Trino views: a
// catalog bound through one must have views Baleia can read before any
// policy is published (ADR 0028, fail closed).
var viewConnectors = map[string]bool{"iceberg": true, "hive": true, "delta_lake": true, "memory": true}

func newDataPolicyHandlers(c *core, key *rsa.PrivateKey) *DataPolicyHandlers {
	h := &DataPolicyHandlers{core: c}
	h.views = h.inspectViews
	if c.store == nil {
		return h
	}
	h.policies = c.dataPoliciesStore()
	if key != nil && c.s3 != nil {
		trusted := map[string]bool{}
		for _, name := range c.settings.DataPolicy.Trusted {
			if name != "" {
				trusted[name] = true
			}
		}
		var objects datapolicy.ObjectStore = c.s3
		if c.bundles != nil {
			objects = c.bundles
		}
		h.publisher = &datapolicy.Publisher{
			Store: h.policies, Objects: objects, Key: key, Lease: c.settings.DataPolicy.Lease,
			IdentityMode: c.settings.DataPolicy.IdentityMode, Trusted: trusted,
			EngineRefusal: h.regoEngineProblems,
		}
	}
	return h
}

// ── authoring ─────────────────────────────────────────────────────────────────

// dataPolicyCatalog checks the caller may manage the catalog's data policies:
// the owner of its connection or a global admin (manage_data_policies).
func (h *DataPolicyHandlers) dataPolicyCatalog(ctx context.Context, id uuid.UUID) (db.Catalog, db.CatalogConnection, authz.Principal, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return db.Catalog{}, db.CatalogConnection{}, p, authz.ErrUnauthenticated
	}
	cat, conn, err := h.authz().Catalog(ctx, p, db.UUID{Bytes: id, Valid: true}, authz.ActAdmin)
	return cat, conn, p, err
}

// errUnsupportedCatalog: the catalog cannot carry data policies.
var errUnsupportedCatalog = errors.New("the catalog's views cannot be read")

// catalogNames returns the catalog's names on the engines that serve it and
// its bindings, in creation order, to type-check on. Every binding must be on an engine that
// enforces data policies, and there must be one (errPoliciesUnenforced); the
// catalog's connection must serve Iceberg REST, whose views Baleia reads
// (errUnsupportedCatalog). Engines that follow a connection are left out, names
// included: the catalog is withheld from them.
func (h *DataPolicyHandlers) catalogNames(ctx context.Context, cat db.Catalog, conn db.CatalogConnection) ([]string, []db.CatalogBinding, error) {
	provider, err := h.connections.Get(connections.Kind(conn.Type))
	if err != nil || cat.Origin != "source" {
		return nil, nil, errUnsupportedCatalog
	}
	if _, rest := provider.(connections.IcebergRESTEndpoint); !rest {
		return nil, nil, errUnsupportedCatalog
	}
	bindings, err := h.queries.ListBindingsByCatalog(ctx, cat.ID)
	if err != nil {
		return nil, nil, err
	}
	names := make([]string, 0, len(bindings))
	enforced := make([]db.CatalogBinding, 0, len(bindings))
	for _, b := range bindings {
		eng, err := h.queries.GetEngineByID(ctx, b.EngineID)
		if err != nil {
			return nil, nil, err
		}
		if eng.CatalogConnectionID.Valid {
			continue
		}
		if !eng.DataPolicies {
			return nil, nil, errPoliciesUnenforced
		}
		names = append(names, b.EngineCatalogName)
		enforced = append(enforced, b)
	}
	if len(names) == 0 {
		return nil, nil, errPoliciesUnenforced
	}
	return slices.Compact(slices.Sorted(slices.Values(names))), enforced, nil
}

// expressionTypes is what an engine needs to type-check a policy; the
// manager's engines implement it.
type expressionTypes interface {
	ExpressionTypes(ctx context.Context, table []string, exprs []string) ([]string, error)
}

// checkPolicy runs the language check against the table's stored columns
// and the type check on the first binding whose engine can be asked; every
// binding is on an engine that enforces data policies. When none can be
// asked the policy stays pending: it is checked again at its next update.
func (h *DataPolicyHandlers) checkPolicy(ctx context.Context, p *datapolicy.Policy, cat db.Catalog, bindings []db.CatalogBinding) {
	if p.Kind == datapolicy.KindTagMask {
		// A mask by tag has no single column or type to check: its template
		// was validated when it was saved and is rendered per matching column
		// when a revision is built (ADR 0033).
		p.Validation, p.Compiled, p.InvalidReason, p.InvalidDetail = datapolicy.ValidationValid, "", "", ""
		return
	}
	columns := h.tableColumns(ctx, cat.ID, p.Target.Schema, p.Target.Table)
	p.Validation, p.Compiled, p.InvalidReason, p.InvalidDetail = datapolicy.ValidationPending, "", "", ""
	for _, binding := range bindings {
		eng, err := h.engines.Get(ctx, binding.EngineID)
		if err != nil {
			h.logger.WarnContext(ctx, "data policy type check: engine unavailable", "engine_id", binding.EngineID, "err", err)
			continue
		}
		// The manager's wrapper adds the catalog token; the Trino adapter
		// behind it types the expressions.
		typer, ok := queryengine.As[expressionTypes](eng)
		if !ok {
			h.logger.WarnContext(ctx, "data policy type check: the engine cannot type expressions", "engine_id", binding.EngineID)
			continue
		}
		table := []string{binding.EngineCatalogName, p.Target.Schema, p.Target.Table}
		if err := datapolicy.Check(ctx, p, columns, typer, table); err != nil {
			h.logger.WarnContext(ctx, "data policy type check failed to run", "engine_id", binding.EngineID, "err", err)
			continue
		}
		return
	}
}

// tableColumns returns a table's stored column names, or nil when its
// metadata was not synced (the engine's type check then finds a wrong one).
func (h *DataPolicyHandlers) tableColumns(ctx context.Context, catalogID db.UUID, schema, table string) []string {
	id, err := h.queries.GetMetadataTableByName(ctx, db.GetMetadataTableByNameParams{CatalogID: catalogID, Namespace: []string{schema}, Name: table})
	if err != nil {
		return nil
	}
	rows, err := h.queries.ListMetadataColumns(ctx, id)
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Name)
	}
	return out
}

func (h *DataPolicyHandlers) ListCatalogDataPolicies(ctx context.Context, request ListCatalogDataPoliciesRequestObject) (ListCatalogDataPoliciesResponseObject, error) {
	cat, conn, _, err := h.dataPolicyCatalog(ctx, request.Id)
	if resp, done := catalogAccessResponse[ListCatalogDataPoliciesResponseObject](err,
		ListCatalogDataPolicies401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		ListCatalogDataPolicies403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		ListCatalogDataPolicies404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	policies, err := h.policies.ListByCatalog(ctx, uuid.UUID(cat.ID.Bytes))
	if err != nil {
		return nil, err
	}
	mode := dataPolicyMode(h.settings.DataPolicy)
	out := CatalogDataPolicies{Enabled: h.settings.DataPolicy.Enabled, Mode: &mode, Names: []string{}, Policies: make([]DataPolicy, 0, len(policies))}
	for _, p := range policies {
		out.Policies = append(out.Policies, h.dataPolicyToPublic(p))
	}
	_, published, err := h.publishedContent(ctx)
	if err != nil {
		return nil, err
	}
	if out.SharedWarehouses, err = h.sharedWarehouses(ctx, published.Catalogs, uuid.UUID(cat.ID.Bytes)); err != nil {
		return nil, err
	}
	// A catalog that cannot carry policies has no names and no draft; a
	// failed lookup is an error, never a known draft state.
	names, _, err := h.catalogNames(ctx, cat, conn)
	if _, refused := catalogTargetRefusal(err); refused {
		return ListCatalogDataPolicies200JSONResponse(out), nil
	}
	if err != nil {
		return nil, err
	}
	out.Names = names
	if h.publisher != nil {
		if out.Draft, err = h.publisher.CatalogChanged(ctx, uuid.UUID(cat.ID.Bytes), names); err != nil {
			return nil, err
		}
	}
	return ListCatalogDataPolicies200JSONResponse(out), nil
}

func (h *DataPolicyHandlers) CreateDataPolicy(ctx context.Context, request CreateDataPolicyRequestObject) (CreateDataPolicyResponseObject, error) {
	ev := audit.Event{Action: audit.DataPolicyCreate, ResourceType: "data_policy"}
	ctx = audit.WithAction(ctx, ev.Action)
	cat, conn, principal, err := h.dataPolicyCatalog(ctx, request.Id)
	if resp, done := catalogAccessResponse[CreateDataPolicyResponseObject](err,
		CreateDataPolicy401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		CreateDataPolicy403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		CreateDataPolicy404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	if refusal, refused := h.dataPoliciesRefusal(); refused {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return CreateDataPolicy409JSONResponse{ConflictJSONResponse: refusal}, nil
	}
	if request.Body == nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateDataPolicy422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "a body is required")}, nil
	}
	_, bindings, err := h.catalogNames(ctx, cat, conn)
	if resp, ok := catalogTargetRefusal(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateDataPolicy422JSONResponse{UnprocessableEntityJSONResponse: resp}, nil
	}
	if err != nil {
		return nil, err
	}
	p := dataPolicyFromRequest(*request.Body, uuid.UUID(cat.ID.Bytes))
	p.CreatedBy = uuid.UUID(principal.UserID.Bytes)
	if resp, invalid := validateDataPolicy(&p); invalid {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return CreateDataPolicy422JSONResponse{UnprocessableEntityJSONResponse: resp}, nil
	}
	if taken, err := h.dataPolicyNameTaken(ctx, p); err != nil {
		return nil, err
	} else if taken {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return CreateDataPolicy409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeNameInUse, Message: "the catalog already has a data policy of that name"}}, nil
	}
	h.checkPolicy(ctx, &p, cat, bindings)
	created, err := h.policies.Create(ctx, p)
	if errors.Is(err, datapolicy.ErrNameTaken) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return CreateDataPolicy409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeNameInUse, Message: "the table already has a data policy of that name"}}, nil
	}
	if err != nil {
		return nil, err
	}
	h.audited(ctx, withID(ev, db.UUID{Bytes: created.ID, Valid: true}).Allowed())
	return CreateDataPolicy201JSONResponse(h.dataPolicyToPublic(created)), nil
}

// policyAccess loads a policy and checks the caller on its catalog.
func (h *DataPolicyHandlers) policyAccess(ctx context.Context, id uuid.UUID) (datapolicy.Policy, db.Catalog, db.CatalogConnection, error) {
	p, err := h.policies.Get(ctx, id)
	if errors.Is(err, datapolicy.ErrNotFound) {
		return datapolicy.Policy{}, db.Catalog{}, db.CatalogConnection{}, authz.ErrNotFound
	}
	if err != nil {
		return datapolicy.Policy{}, db.Catalog{}, db.CatalogConnection{}, err
	}
	cat, conn, _, err := h.dataPolicyCatalog(ctx, p.Target.CatalogID)
	return p, cat, conn, err
}

func (h *DataPolicyHandlers) GetDataPolicy(ctx context.Context, request GetDataPolicyRequestObject) (GetDataPolicyResponseObject, error) {
	p, _, _, err := h.policyAccess(ctx, request.Id)
	switch {
	case errors.Is(err, authz.ErrUnauthenticated):
		return GetDataPolicy401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()}, nil
	case errors.Is(err, authz.ErrNotFound), errors.Is(err, authz.ErrForbidden):
		return GetDataPolicy404JSONResponse{NotFoundJSONResponse: dataPolicyNotFound()}, nil
	case err != nil:
		return nil, err
	}
	return GetDataPolicy200JSONResponse(h.dataPolicyToPublic(p)), nil
}

func (h *DataPolicyHandlers) UpdateDataPolicy(ctx context.Context, request UpdateDataPolicyRequestObject) (UpdateDataPolicyResponseObject, error) {
	ev := audit.Event{Action: audit.DataPolicyUpdate, ResourceType: "data_policy", ResourceID: request.Id.String()}
	ctx = audit.WithAction(ctx, ev.Action)
	current, cat, conn, err := h.policyAccess(ctx, request.Id)
	switch {
	case errors.Is(err, authz.ErrUnauthenticated):
		return UpdateDataPolicy401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()}, nil
	case errors.Is(err, authz.ErrNotFound):
		return UpdateDataPolicy404JSONResponse{NotFoundJSONResponse: dataPolicyNotFound()}, nil
	case errors.Is(err, authz.ErrForbidden):
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
		return UpdateDataPolicy403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()}, nil
	case err != nil:
		return nil, err
	}
	if refusal, refused := h.dataPoliciesRefusal(); refused {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateDataPolicy409JSONResponse{ConflictJSONResponse: refusal}, nil
	}
	if request.Body == nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateDataPolicy422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "a body is required")}, nil
	}
	_, bindings, err := h.catalogNames(ctx, cat, conn)
	if resp, ok := catalogTargetRefusal(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateDataPolicy422JSONResponse{UnprocessableEntityJSONResponse: resp}, nil
	}
	if err != nil {
		return nil, err
	}
	body := *request.Body
	p := dataPolicyFromRequest(CreateDataPolicyRequest{
		Name: body.Name, Description: body.Description, Kind: body.Kind, Schema: body.Schema, Table: body.Table,
		Column: body.Column, Tag: body.Tag, Mode: body.Mode, Priority: body.Priority, Subjects: body.Subjects,
		Expression: body.Expression, Template: body.Template, ConstantValue: body.ConstantValue,
		KeepCharacters: body.KeepCharacters, KeepFrom: body.KeepFrom, State: body.State,
	}, current.Target.CatalogID)
	p.ID, p.CreatedBy, p.CreatedAt = current.ID, current.CreatedBy, current.CreatedAt
	if resp, invalid := validateDataPolicy(&p); invalid {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateDataPolicy422JSONResponse{UnprocessableEntityJSONResponse: resp}, nil
	}
	if taken, err := h.dataPolicyNameTaken(ctx, p); err != nil {
		return nil, err
	} else if taken {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateDataPolicy409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeNameInUse, Message: "the catalog already has a data policy of that name"}}, nil
	}
	h.checkPolicy(ctx, &p, cat, bindings)
	updated, err := h.policies.Update(ctx, p, body.Version)
	switch {
	case errors.Is(err, datapolicy.ErrVersionConflict):
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateDataPolicy409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeVersionConflict, Message: "the policy changed since it was read"}}, nil
	case errors.Is(err, datapolicy.ErrNameTaken):
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateDataPolicy409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeNameInUse, Message: "the table already has a data policy of that name"}}, nil
	case errors.Is(err, datapolicy.ErrNotFound):
		return UpdateDataPolicy404JSONResponse{NotFoundJSONResponse: dataPolicyNotFound()}, nil
	case err != nil:
		return nil, err
	}
	h.audited(ctx, ev.Allowed())
	return UpdateDataPolicy200JSONResponse(h.dataPolicyToPublic(updated)), nil
}

func (h *DataPolicyHandlers) DeleteDataPolicy(ctx context.Context, request DeleteDataPolicyRequestObject) (DeleteDataPolicyResponseObject, error) {
	ev := audit.Event{Action: audit.DataPolicyDelete, ResourceType: "data_policy", ResourceID: request.Id.String()}
	ctx = audit.WithAction(ctx, ev.Action)
	_, _, _, err := h.policyAccess(ctx, request.Id)
	switch {
	case errors.Is(err, authz.ErrUnauthenticated):
		return DeleteDataPolicy401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()}, nil
	case errors.Is(err, authz.ErrNotFound):
		return DeleteDataPolicy404JSONResponse{NotFoundJSONResponse: dataPolicyNotFound()}, nil
	case errors.Is(err, authz.ErrForbidden):
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
		return DeleteDataPolicy403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()}, nil
	case err != nil:
		return nil, err
	}
	// Deleting while data policies are off stays allowed; in external mode the
	// policies are read-only.
	if h.settings.DataPolicy.External {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return DeleteDataPolicy409JSONResponse{ConflictJSONResponse: dataPoliciesExternal()}, nil
	}
	if _, err := h.policies.Delete(ctx, request.Id); err != nil {
		return nil, err
	}
	h.audited(ctx, ev.Allowed())
	return DeleteDataPolicy204Response{}, nil
}

// maxTagWriteAttempts bounds the re-read and re-apply of a tag write that meets
// a concurrent change of the table (ADR 0033).
const maxTagWriteAttempts = 3

// UpdateTableColumnTags writes the tags of a table's columns through the
// catalog's Iceberg REST commit (ADR 0033). The tags live in the table's own
// properties, keyed by column id, so a rename keeps them. The commit asserts
// the schema id and table uuid Baleia read, so a concurrent change of the
// schema, or a table dropped and recreated, is refused and re-applied over the
// new state. The commit cannot assert a property value, so a concurrent edit
// to the same tag property in the read-to-commit window is not detected and
// the last write wins for that column; `based_on` narrows that window, but is
// best-effort.
func (h *DataPolicyHandlers) UpdateTableColumnTags(ctx context.Context, request UpdateTableColumnTagsRequestObject) (UpdateTableColumnTagsResponseObject, error) {
	ev := audit.Event{Action: audit.DataPolicyTagsUpdate, ResourceType: "catalog", ResourceID: request.Id.String()}
	ctx = audit.WithAction(ctx, ev.Action)
	cat, conn, _, err := h.dataPolicyCatalog(ctx, request.Id)
	if resp, done := catalogAccessResponse[UpdateTableColumnTagsResponseObject](err,
		UpdateTableColumnTags401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		UpdateTableColumnTags403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		UpdateTableColumnTags404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "a body is required")}, nil
	}

	provider, err := h.connections.Get(connections.Kind(conn.Type))
	if err != nil || cat.Origin != "source" {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeDataPoliciesUnsupported, "column tags need an Iceberg REST catalog")}, nil
	}
	updaterProvider, ok := provider.(connections.TableUpdaterProvider)
	if !ok {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeDataPoliciesUnsupported, "column tags need an Iceberg REST catalog")}, nil
	}
	if h.connections.CatalogReadOnly(connections.Kind(conn.Type), conn.CredentialsReadOnly) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateTableColumnTags409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeCatalogReadOnly, Message: "the catalog is read-only: Baleia only analyzes it"}}, nil
	}

	// Normalize the request once: each column's tags, sorted and deduplicated,
	// and the tags it was based on, when the caller names them.
	normalized := make([]ColumnTagUpdate, 0, len(request.Body.Columns))
	want := map[string][]string{}
	base := map[string][]string{}
	for _, col := range request.Body.Columns {
		if _, dup := want[col.Name]; dup {
			h.audited(ctx, ev.Failed(audit.ReasonValidation))
			return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, fmt.Sprintf("the column %q is listed twice", col.Name))}, nil
		}
		var in []string
		if col.Tags != nil {
			in = *col.Tags
		}
		tags, err := datapolicy.NormalizeTags(in)
		if err != nil {
			h.audited(ctx, ev.Failed(audit.ReasonValidation))
			return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, err.Error())}, nil
		}
		want[col.Name] = tags
		normalized = append(normalized, ColumnTagUpdate{Name: col.Name, Tags: &tags})
		if col.BasedOn != nil {
			b, err := datapolicy.NormalizeTags(*col.BasedOn)
			if err != nil {
				h.audited(ctx, ev.Failed(audit.ReasonValidation))
				return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, err.Error())}, nil
			}
			base[col.Name] = b
		}
	}

	plain, err := catalogs.OpenCredentials(conn, h.keyring)
	if err != nil {
		return nil, err
	}
	cfg, err := providers.FromStored(h.connections, provider.Kind(), conn.ID, conn.Url, conn.Config, plain)
	if err != nil {
		return nil, err
	}
	// A per-user connection authorizes each user with their own token; writing
	// with the connection's credential would let anyone bypass the catalog's
	// decision (ADR 0033). Writing as the signed-in user is a follow-up, so the
	// write is refused on such connections until then.
	if ui, ok := provider.(connections.UserIdentity); ok && ui.UserIdentity(cfg) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateTableColumnTags409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeDataPoliciesUnsupported, Message: "this connection authorizes each user; writing tags on it is not supported yet"}}, nil
	}
	reader, err := provider.OpenMetadata(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	updater, err := updaterProvider.OpenTableUpdater(ctx, cfg)
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}

	ref := connections.TableRef{Catalog: catalogSourceRef(cat), Namespace: []string{request.Schema}, Name: request.Table}
	for attempt := 0; attempt < maxTagWriteAttempts; attempt++ {
		meta, err := reader.LoadTable(ctx, ref)
		if errors.Is(err, connections.ErrNotFound) {
			h.audited(ctx, ev.Failed(audit.ReasonNotFound))
			return UpdateTableColumnTags404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "table not found"}}, nil
		}
		if resp, denied, ok := catalogRefusal(err); ok {
			if denied {
				h.audited(ctx, ev.Denied(audit.ReasonForbidden))
			} else {
				h.audited(ctx, ev.Failed(audit.ReasonValidation))
			}
			return resp, nil
		}
		if err != nil {
			h.audited(ctx, ev.Failed(audit.ReasonInternal))
			return nil, err
		}
		idByName := make(map[string]int64, len(meta.Columns))
		for _, c := range meta.Columns {
			idByName[c.Name] = c.ID
		}
		// The write is a compare-and-swap when the caller names the tags it read:
		// a column whose tags changed since then refuses the write, so the caller
		// re-reads instead of silently overwriting another tool's tags. A stored
		// value Baleia cannot read cannot match the baseline either, so it is a
		// conflict too: repair it with a write that names no based_on.
		baseIDs := make(map[string]int64, len(base))
		for name := range base {
			id, ok := idByName[name]
			if !ok {
				h.audited(ctx, ev.Failed(audit.ReasonValidation))
				return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, fmt.Sprintf("the table has no column %q", name))}, nil
			}
			baseIDs[name] = id
		}
		for name, b := range base {
			current, err := datapolicy.ColumnTags(meta.TableProperties, baseIDs[name])
			if err != nil || !slices.Equal(current, b) {
				// Refresh the stored copy for every column the caller based on,
				// so the read it is told to make returns the current tags in one
				// pass, whatever column conflicted.
				set := map[string]string{}
				var remove []string
				for _, id := range baseIDs {
					key := datapolicy.ColumnTagProperty(id)
					if live := meta.TableProperties[key]; live != "" {
						set[key] = live
					} else {
						remove = append(remove, key)
					}
				}
				if err := h.recordStoredTags(ctx, cat.ID, request.Schema, request.Table, set, remove); err != nil {
					h.logger.WarnContext(ctx, "column tags: the stored copy could not be refreshed", "catalog_id", cat.ID, "err", err)
				}
				h.audited(ctx, ev.Failed(audit.ReasonConflict))
				return UpdateTableColumnTags409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeConcurrentChange, Message: "the column's tags changed since they were read; read them again"}}, nil
			}
		}
		set := map[string]string{}
		var remove []string
		for name, tags := range want {
			id, ok := idByName[name]
			if !ok {
				h.audited(ctx, ev.Failed(audit.ReasonValidation))
				return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, fmt.Sprintf("the table has no column %q", name))}, nil
			}
			if id == 0 {
				h.audited(ctx, ev.Failed(audit.ReasonValidation))
				return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, fmt.Sprintf("the column %q has no id to key its tags", name))}, nil
			}
			key := datapolicy.ColumnTagProperty(id)
			value := datapolicy.FormatTags(tags)
			if current, exists := meta.TableProperties[key]; !exists || current != value {
				if value == "" {
					remove = append(remove, key)
				} else {
					set[key] = value
				}
			}
		}
		if len(set) == 0 && len(remove) == 0 {
			h.audited(ctx, ev.Allowed())
			return UpdateTableColumnTags200JSONResponse(ColumnTagsUpdate{Columns: normalized}), nil
		}
		err = updater.UpdateTable(ctx, connections.TableUpdate{
			Ref: ref, SetProperties: set, RemoveProperties: remove,
			CurrentSchemaID: meta.CurrentSchemaID, TableUUID: meta.Properties["table_uuid"],
		})
		var status *icebergrest.StatusError
		switch {
		case errors.As(err, &status) && status.Status == http.StatusConflict:
			continue // the table changed: re-read and re-apply the delta
		case errors.Is(err, connections.ErrNotFound):
			h.audited(ctx, ev.Failed(audit.ReasonNotFound))
			return UpdateTableColumnTags404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "table not found"}}, nil
		case err != nil:
			if resp, denied, ok := catalogRefusal(err); ok {
				if denied {
					h.audited(ctx, ev.Denied(audit.ReasonForbidden))
				} else {
					h.audited(ctx, ev.Failed(audit.ReasonValidation))
				}
				return resp, nil
			}
			h.audited(ctx, ev.Failed(audit.ReasonInternal))
			return nil, err
		}
		if err := h.recordStoredTags(ctx, cat.ID, request.Schema, request.Table, set, remove); err != nil {
			h.logger.WarnContext(ctx, "column tags: the stored copy could not be refreshed", "catalog_id", cat.ID, "err", err)
		}
		h.audited(ctx, ev.Allowed())
		return UpdateTableColumnTags200JSONResponse(ColumnTagsUpdate{Columns: normalized}), nil
	}
	h.audited(ctx, ev.Failed(audit.ReasonConflict))
	return UpdateTableColumnTags409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeConcurrentChange, Message: "the table keeps changing; try again"}}, nil
}

// catalogRefusal maps a 401, 403 or 400 from the catalog to its response, so a
// refusal by the catalog carries its own code and the caller can tell it apart
// from Baleia's own permission and validation refusals. denied reports whether
// the refusal was a permission (audited as forbidden) rather than a validation
// the catalog refused.
func catalogRefusal(err error) (UpdateTableColumnTagsResponseObject, bool, bool) {
	var status *icebergrest.StatusError
	if !errors.As(err, &status) {
		return nil, false, false
	}
	switch status.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return UpdateTableColumnTags403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeCatalogRefused, Message: "the catalog refused the request"}}, true, true
	case http.StatusBadRequest:
		return UpdateTableColumnTags422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeCatalogRefused, "the catalog refused the change")}, false, true
	default:
		return nil, false, false
	}
}

// recordStoredTags refreshes the stored copy of a table's tag properties after
// a successful commit, so a read right after the write shows the new tags
// without waiting for the next metadata sync.
func (h *DataPolicyHandlers) recordStoredTags(ctx context.Context, catalogID db.UUID, schema, table string, set map[string]string, remove []string) error {
	if h.policies == nil {
		return nil
	}
	tableID, err := h.queries.GetMetadataTableByName(ctx, db.GetMetadataTableByNameParams{CatalogID: catalogID, Namespace: []string{schema}, Name: table})
	if err != nil {
		return err
	}
	return h.policies.SetMetadataTableTagProperties(ctx, tableID, set, remove)
}

// ── publication ───────────────────────────────────────────────────────────────

// inspectViews reads the views of every catalog bound to an engine that
// enforces data policies. A catalog bound through a connector that holds
// Trino views, whose views Baleia cannot read, is listed as uninspectable:
// publishing refuses it (fail closed).
func (h *DataPolicyHandlers) inspectViews(ctx context.Context) (datapolicy.ViewInspection, error) {
	engines, err := h.queries.ListEngines(ctx)
	if err != nil {
		return datapolicy.ViewInspection{}, err
	}
	names := map[db.UUID][]string{}
	viewCapable := map[db.UUID]bool{}
	var order []db.UUID
	for _, eng := range engines {
		if !enforcesDataPolicies(eng) {
			continue
		}
		bindings, err := h.queries.ListBindingsByEngine(ctx, eng.ID)
		if err != nil {
			return datapolicy.ViewInspection{}, err
		}
		for _, b := range bindings {
			if _, seen := names[b.CatalogID]; !seen {
				order = append(order, b.CatalogID)
			}
			names[b.CatalogID] = append(names[b.CatalogID], b.EngineCatalogName)
			if b.Connector == nil || viewConnectors[*b.Connector] {
				viewCapable[b.CatalogID] = true
			}
		}
	}
	var out datapolicy.ViewInspection
	for _, catalogID := range order {
		views, readable, err := h.catalogViews(ctx, catalogID, names[catalogID])
		if err != nil {
			return datapolicy.ViewInspection{}, err
		}
		if !readable {
			if viewCapable[catalogID] {
				out.Uninspectable = append(out.Uninspectable, names[catalogID]...)
			}
			continue
		}
		out.Views = append(out.Views, views...)
	}
	return out, nil
}

// catalogViews reads every view of a catalog through its connection, or
// reports that its views cannot be read.
func (h *DataPolicyHandlers) catalogViews(ctx context.Context, catalogID db.UUID, names []string) ([]datapolicy.CatalogView, bool, error) {
	cat, err := h.queries.GetCatalogByID(ctx, catalogID)
	if err != nil {
		return nil, false, err
	}
	if cat.Origin != "source" {
		return nil, false, nil
	}
	conn, err := h.queries.GetCatalogConnectionByID(ctx, cat.ConnectionID)
	if err != nil {
		return nil, false, err
	}
	provider, err := h.connections.Get(connections.Kind(conn.Type))
	if err != nil {
		return nil, false, nil //nolint:nilerr // an unknown kind is a catalog whose views cannot be read
	}
	if _, rest := provider.(connections.IcebergRESTEndpoint); !rest {
		return nil, false, nil
	}
	plain, err := catalogs.OpenCredentials(conn, h.keyring)
	if err != nil {
		return nil, false, err
	}
	cfg, err := providers.FromStored(h.connections, provider.Kind(), conn.ID, conn.Url, conn.Config, plain)
	if err != nil {
		return nil, false, err
	}
	reader, err := provider.OpenMetadata(ctx, cfg)
	if err != nil {
		return nil, false, fmt.Errorf("open the catalog manager of %s: %w", cat.Name, err)
	}
	defer func() { _ = reader.Close() }()
	vr, ok := reader.(connections.ViewReader)
	if !ok {
		return nil, false, nil
	}
	ref := catalogSourceRef(cat)
	var out []datapolicy.CatalogView
	var walk func(parent connections.Namespace) error
	walk = func(parent connections.Namespace) error {
		namespaces, err := reader.ListNamespaces(ctx, ref, parent)
		if err != nil {
			return err
		}
		for _, ns := range namespaces {
			viewNames, err := vr.ListViews(ctx, ref, ns)
			if err != nil {
				return err
			}
			for _, name := range viewNames {
				v, err := vr.LoadView(ctx, ref, ns, name)
				if errors.Is(err, connections.ErrViewOtherDialect) {
					continue // Trino cannot run it, so it shows nobody the table
				}
				if err != nil {
					return err
				}
				out = append(out, viewsql.Resolve(names, v))
			}
			if err := walk(ns); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(nil); err != nil {
		return nil, false, fmt.Errorf("read the views of %s: %w", cat.Name, err)
	}
	return out, true, nil
}

// catalogSourceRef is the catalog's name inside its connection.
func catalogSourceRef(c db.Catalog) string {
	if c.SourceRef != nil && *c.SourceRef != "" {
		return *c.SourceRef
	}
	if c.Warehouse != nil && *c.Warehouse != "" {
		return *c.Warehouse
	}
	return c.Name
}

func (h *DataPolicyHandlers) PublishCatalogDataPolicies(ctx context.Context, request PublishCatalogDataPoliciesRequestObject) (PublishCatalogDataPoliciesResponseObject, error) {
	ev := audit.Event{Action: audit.DataPolicyPublish, ResourceType: "catalog", ResourceID: request.Id.String()}
	ctx = audit.WithAction(ctx, ev.Action)
	cat, conn, principal, err := h.dataPolicyCatalog(ctx, request.Id)
	if resp, done := catalogAccessResponse[PublishCatalogDataPoliciesResponseObject](err,
		PublishCatalogDataPolicies401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		PublishCatalogDataPolicies403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		PublishCatalogDataPolicies404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	if refusal, refused := h.dataPoliciesRefusal(); refused {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return PublishCatalogDataPolicies409JSONResponse{ConflictJSONResponse: refusal}, nil
	}
	if h.publisher == nil {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return PublishCatalogDataPolicies409JSONResponse{ConflictJSONResponse: dataPoliciesDisabled()}, nil
	}
	names, _, err := h.catalogNames(ctx, cat, conn)
	if resp, ok := catalogTargetRefusal(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return PublishCatalogDataPolicies422JSONResponse{DataPolicyRefusedJSONResponse: DataPolicyRefusedJSONResponse{
			Code: resp.Code, Message: resp.Message, Problems: []DataPolicyProblem{},
		}}, nil
	}
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}
	views, err := h.views(ctx)
	if err != nil {
		h.logger.WarnContext(ctx, "data policy publish: views could not be read", "err", err)
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return PublishCatalogDataPolicies503JSONResponse{ServiceUnavailableJSONResponse: ServiceUnavailableJSONResponse{
			Code: ErrorCodeServiceUnavailable, Message: "the catalog managers' views could not be read",
		}}, nil
	}
	rev, err := h.publisher.PublishCatalogReviewed(ctx, uuid.UUID(cat.ID.Bytes), names, views, uuid.UUID(principal.UserID.Bytes), reviewOf(request.Body))
	if resp, ok := catalogTargetRefusal(err); ok {
		// An engine stopped enforcing between the check above and the commit.
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return PublishCatalogDataPolicies422JSONResponse{DataPolicyRefusedJSONResponse: DataPolicyRefusedJSONResponse{
			Code: resp.Code, Message: resp.Message, Problems: []DataPolicyProblem{},
		}}, nil
	}
	if refused, ok := publishRefusal(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return PublishCatalogDataPolicies422JSONResponse{DataPolicyRefusedJSONResponse: refused}, nil
	}
	if errors.Is(err, datapolicy.ErrReviewStale) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return PublishCatalogDataPolicies409JSONResponse{ConflictJSONResponse: staleReview()}, nil
	}
	if errors.Is(err, datapolicy.ErrVersionConflict) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return PublishCatalogDataPolicies409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeConcurrentChange, Message: "another publish landed first; try again"}}, nil
	}
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}
	// Publishing the catalog's Rego replaces its form policies (ADR 0034). The
	// cleanup keys on what the revision committed, not on the current draft: a
	// draft saved meanwhile must not delete the form policies a form publish
	// just committed. A failed removal must not report success, or a later
	// pending draft would publish the replaced form policies again.
	committed, err := revisionContent(rev)
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}
	if committed.Catalogs[uuid.UUID(cat.ID.Bytes).String()].Rego != nil {
		if err := h.policies.DeleteByCatalog(ctx, uuid.UUID(cat.ID.Bytes)); err != nil {
			h.audited(ctx, ev.Failed(audit.ReasonInternal))
			return nil, fmt.Errorf("remove the replaced form policies: %w", err)
		}
	}
	ev.Changes = map[string]audit.Change{"revision": {To: rev.ID.String()}}
	h.audited(ctx, ev.Allowed())
	return PublishCatalogDataPolicies201JSONResponse(revisionToPublic(rev, true)), nil
}

func (h *DataPolicyHandlers) ListCatalogDefinerViews(ctx context.Context, request ListCatalogDefinerViewsRequestObject) (ListCatalogDefinerViewsResponseObject, error) {
	cat, conn, _, err := h.dataPolicyCatalog(ctx, request.Id)
	if resp, done := catalogAccessResponse[ListCatalogDefinerViewsResponseObject](err,
		ListCatalogDefinerViews401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		ListCatalogDefinerViews403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		ListCatalogDefinerViews404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	out := []DataPolicyDefinerView{}
	names, _, err := h.catalogNames(ctx, cat, conn)
	switch {
	case errors.Is(err, errPoliciesUnenforced):
		// The draft cannot be published while an engine does not enforce
		// it, but the published revision stays in force: only it counts.
		names = nil
	case errors.Is(err, errUnsupportedCatalog):
		return ListCatalogDefinerViews200JSONResponse(out), nil
	case err != nil:
		return nil, err
	}
	policies, err := h.policies.ListByCatalog(ctx, uuid.UUID(cat.ID.Bytes))
	if err != nil {
		return nil, err
	}
	// The views are judged against the policies in force and the draft: a
	// policy deleted from the draft still applies until the next publish.
	// Every enabled draft policy counts, validated or not, since it is the
	// one a publish would put in force; a disabled one would not be.
	inForce, published, err := h.publishedCatalog(ctx, uuid.UUID(cat.ID.Bytes))
	if err != nil {
		return nil, err
	}
	policied := map[datapolicy.TableName]bool{}
	if published {
		policied = datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{"published": inForce}}.PoliciedTables()
	}
	hasTagMasks := false
	for _, p := range policies {
		if p.State != datapolicy.StateEnabled {
			continue
		}
		if p.Kind == datapolicy.KindTagMask {
			hasTagMasks = true
			continue
		}
		for _, name := range names {
			policied[datapolicy.NewTableName(name, p.Target.Schema, p.Target.Table)] = true
		}
	}
	if hasTagMasks {
		// A mask by tag can reach any table of the catalog whose columns carry
		// the tag (or have none): expand it to judge the views over them.
		colsByCatalog, err := h.policies.ListCatalogColumns(ctx, []uuid.UUID{uuid.UUID(cat.ID.Bytes)})
		if err != nil {
			return nil, err
		}
		draft := datapolicy.CatalogContentOf(names, policies, colsByCatalog[uuid.UUID(cat.ID.Bytes).String()])
		for t := range (datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{"draft": draft}}).PoliciedTables() {
			policied[t] = true
		}
	}
	views, err := h.views(ctx)
	if err != nil {
		h.logger.WarnContext(ctx, "data policy definer views: views could not be read", "err", err)
		return ListCatalogDefinerViews503JSONResponse{ServiceUnavailableJSONResponse: ServiceUnavailableJSONResponse{
			Code: ErrorCodeServiceUnavailable, Message: "the catalog managers' views could not be read",
		}}, nil
	}
	trusted := map[string]bool{}
	for _, name := range h.settings.DataPolicy.Trusted {
		trusted[name] = true
	}
	for _, r := range datapolicy.DefinerReach(views.Views, policied) {
		reads := make([]string, 0, len(r.Reads))
		for _, t := range r.Reads {
			reads = append(reads, t.String())
		}
		out = append(out, DataPolicyDefinerView{View: r.View.String(), Owner: r.Owner, Reads: reads, Trusted: trusted[r.Owner], Unreadable: r.Unreadable})
	}
	return ListCatalogDefinerViews200JSONResponse(out), nil
}

// publishedCatalog returns what the published revision holds for a catalog,
// and whether it holds anything.
func (h *DataPolicyHandlers) publishedCatalog(ctx context.Context, catalogID uuid.UUID) (datapolicy.CatalogContent, bool, error) {
	rev, err := h.policies.PublishedRevision(ctx)
	if errors.Is(err, datapolicy.ErrNotFound) {
		return datapolicy.CatalogContent{}, false, nil
	}
	if err != nil {
		return datapolicy.CatalogContent{}, false, err
	}
	var content datapolicy.Content
	if err := json.Unmarshal(rev.Content, &content); err != nil {
		return datapolicy.CatalogContent{}, false, fmt.Errorf("read revision %s: %w", rev.ID, err)
	}
	catalog, ok := content.Catalogs[catalogID.String()]
	return catalog, ok, nil
}

// ── revisions and status (global admin) ──────────────────────────────────────

func (h *DataPolicyHandlers) globalAdmin(ctx context.Context) (authz.Principal, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return p, authz.ErrUnauthenticated
	}
	if !p.IsAdmin() {
		return p, authz.ErrForbidden
	}
	return p, nil
}

func (h *DataPolicyHandlers) ListDataPolicyRevisions(ctx context.Context, request ListDataPolicyRevisionsRequestObject) (ListDataPolicyRevisionsResponseObject, error) {
	switch _, err := h.globalAdmin(ctx); {
	case errors.Is(err, authz.ErrUnauthenticated):
		return ListDataPolicyRevisions401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()}, nil
	case errors.Is(err, authz.ErrForbidden):
		return ListDataPolicyRevisions403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicyAdmin()}, nil
	}
	limit := 50
	if request.Params.Limit != nil {
		limit = min(max(*request.Params.Limit, 1), 200)
	}
	revisions, err := h.policies.ListRevisions(ctx, limit)
	if err != nil {
		return nil, err
	}
	published, err := h.policies.PublishedRevision(ctx)
	if err != nil && !errors.Is(err, datapolicy.ErrNotFound) {
		return nil, err
	}
	out := make([]DataPolicyRevision, 0, len(revisions))
	for _, rev := range revisions {
		out = append(out, revisionToPublic(rev, rev.ID == published.ID))
	}
	return ListDataPolicyRevisions200JSONResponse(out), nil
}

func (h *DataPolicyHandlers) RollbackDataPolicyRevision(ctx context.Context, request RollbackDataPolicyRevisionRequestObject) (RollbackDataPolicyRevisionResponseObject, error) {
	ev := audit.Event{Action: audit.DataPolicyRollback, ResourceType: "data_policy_revision", ResourceID: request.Id.String()}
	ctx = audit.WithAction(ctx, ev.Action)
	principal, err := h.globalAdmin(ctx)
	switch {
	case errors.Is(err, authz.ErrUnauthenticated):
		return RollbackDataPolicyRevision401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()}, nil
	case errors.Is(err, authz.ErrForbidden):
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
		return RollbackDataPolicyRevision403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicyAdmin()}, nil
	}
	if refusal, refused := h.dataPoliciesRefusal(); refused {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return RollbackDataPolicyRevision409JSONResponse{ConflictJSONResponse: refusal}, nil
	}
	if h.publisher == nil {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return RollbackDataPolicyRevision409JSONResponse{ConflictJSONResponse: dataPoliciesDisabled()}, nil
	}
	views, err := h.views(ctx)
	if err != nil {
		h.logger.WarnContext(ctx, "data policy rollback: views could not be read", "err", err)
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return RollbackDataPolicyRevision503JSONResponse{ServiceUnavailableJSONResponse: ServiceUnavailableJSONResponse{
			Code: ErrorCodeServiceUnavailable, Message: "the catalog managers' views could not be read",
		}}, nil
	}
	rev, err := h.publisher.RollbackReviewed(ctx, request.Id, views, uuid.UUID(principal.UserID.Bytes), h.rollbackNames, reviewOf(request.Body))
	if resp, ok := catalogTargetRefusal(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return RollbackDataPolicyRevision422JSONResponse{DataPolicyRefusedJSONResponse: DataPolicyRefusedJSONResponse{
			Code: resp.Code, Message: resp.Message, Problems: []DataPolicyProblem{},
		}}, nil
	}
	if errors.Is(err, datapolicy.ErrNotFound) {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return RollbackDataPolicyRevision404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "revision not found"}}, nil
	}
	if refused, ok := publishRefusal(err); ok {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return RollbackDataPolicyRevision422JSONResponse{DataPolicyRefusedJSONResponse: refused}, nil
	}
	if errors.Is(err, datapolicy.ErrReviewStale) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return RollbackDataPolicyRevision409JSONResponse{ConflictJSONResponse: staleReview()}, nil
	}
	if errors.Is(err, datapolicy.ErrVersionConflict) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return RollbackDataPolicyRevision409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{Code: ErrorCodeConcurrentChange, Message: "another publish landed first; try again"}}, nil
	}
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}
	ev.Changes = map[string]audit.Change{"revision": {To: rev.ID.String()}}
	h.audited(ctx, ev.Allowed())
	return RollbackDataPolicyRevision201JSONResponse(revisionToPublic(rev, true)), nil
}

// rollbackNames gives a catalog a rollback restores its names today, under
// the rule publishing applies (catalogNames): a catalog now bound to an engine
// that does not enforce data policies refuses the rollback. A deleted catalog
// leaves the bundle.
func (h *DataPolicyHandlers) rollbackNames(ctx context.Context, catalogID uuid.UUID) ([]string, error) {
	cat, err := h.queries.GetCatalogByID(ctx, db.UUID{Bytes: catalogID, Valid: true})
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	conn, err := h.queries.GetCatalogConnectionByID(ctx, cat.ConnectionID)
	if err != nil {
		return nil, err
	}
	names, _, err := h.catalogNames(ctx, cat, conn)
	return names, err
}

func (h *DataPolicyHandlers) GetDataPolicyStatus(ctx context.Context, _ GetDataPolicyStatusRequestObject) (GetDataPolicyStatusResponseObject, error) {
	switch _, err := h.globalAdmin(ctx); {
	case errors.Is(err, authz.ErrUnauthenticated):
		return GetDataPolicyStatus401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()}, nil
	case errors.Is(err, authz.ErrForbidden):
		return GetDataPolicyStatus403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicyAdmin()}, nil
	}
	mode := dataPolicyMode(h.settings.DataPolicy)
	out := DataPolicyStatus{Enabled: h.settings.DataPolicy.Enabled, Mode: &mode, Engines: []DataPolicyEngineState{}}
	if digest := h.settings.DataPolicy.ExpectedDigest; digest != "" {
		out.ExpectedPolicyDigest = &digest
	}
	published, err := h.policies.PublishedRevision(ctx)
	switch {
	case err == nil:
		rev := revisionToPublic(published, true)
		out.Published = &rev
	case !errors.Is(err, datapolicy.ErrNotFound):
		return nil, err
	}
	engines, err := h.queries.ListEngines(ctx)
	if err != nil {
		return nil, err
	}
	statuses, err := h.policies.ListEngineStatuses(ctx)
	if err != nil {
		return nil, err
	}
	byEngine := map[uuid.UUID]datapolicy.EngineStatus{}
	for _, s := range statuses {
		byEngine[s.EngineID] = s
	}
	now := time.Now().UTC()
	leases := map[string]*time.Time{}
	for _, eng := range engines {
		if eng.Kind != "trino" {
			continue
		}
		id := uuid.UUID(eng.ID.Bytes)
		in := datapolicy.HealthInput{
			DeploymentEnabled: h.settings.DataPolicy.Enabled && !h.settings.DataPolicy.External, EngineEnabled: eng.DataPolicies,
			ExpectedDigest: h.settings.DataPolicy.ExpectedDigest, StaleAfter: dataPolicyStatusStale, Now: now,
		}
		if s, ok := byEngine[id]; ok {
			in.Status = &s
			if in.ActiveNotAfter, err = h.revisionLease(ctx, leases, s.ActiveRevision); err != nil {
				return nil, err
			}
		}
		state := datapolicy.EngineHealth(in)
		item := DataPolicyEngineState{
			EngineId: openapi_types.UUID(id), EngineName: eng.Name, DataPolicies: eng.DataPolicies,
			Health: DataPolicyEngineStateHealth(state.Health), ReportedAt: state.ReportedAt,
		}
		if state.Reason != "" {
			item.Reason = &state.Reason
		}
		if state.ActiveRevision != "" {
			active := state.ActiveRevision
			item.ActiveRevision = &active
		}
		out.Engines = append(out.Engines, item)
	}
	return GetDataPolicyStatus200JSONResponse(out), nil
}

// revisionLease returns the lease end of the revision an engine reports
// active, or nil when the report names no revision Baleia stored; leases
// caches the lookups of one status request.
func (h *DataPolicyHandlers) revisionLease(ctx context.Context, leases map[string]*time.Time, active string) (*time.Time, error) {
	if lease, ok := leases[active]; ok {
		return lease, nil
	}
	id, err := uuid.Parse(active)
	if err != nil {
		leases[active] = nil
		return nil, nil //nolint:nilerr // a report may name no revision; health judges that on its own
	}
	rev, err := h.policies.GetRevision(ctx, id)
	if errors.Is(err, datapolicy.ErrNotFound) {
		leases[active] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	leases[active] = &rev.NotAfter
	return &rev.NotAfter, nil
}

// regoEngineProblems refuses a publish whose content carries hosted Rego while
// any enforcing engine cannot read a format_version 2 bundle (ADR 0034): it has
// not reported the Rego digest this release expects, and publishing would deny
// every user on every catalog. Every enforcing engine receives the shared
// bundle, so all of them are judged, not only the published catalog's bindings.
// A status lookup that fails is an error, so publication cannot proceed without
// the check.
func (h *DataPolicyHandlers) regoEngineProblems(ctx context.Context, content datapolicy.Content) ([]datapolicy.Problem, error) {
	hasRego := false
	for _, catalog := range content.Catalogs {
		if catalog.Rego != nil {
			hasRego = true
			break
		}
	}
	if !hasRego {
		return nil, nil
	}
	engines, err := h.queries.ListEngines(ctx)
	if err != nil {
		return nil, err
	}
	statuses, err := h.policies.ListEngineStatuses(ctx)
	if err != nil {
		return nil, err
	}
	byEngine := map[uuid.UUID]datapolicy.EngineStatus{}
	for _, s := range statuses {
		byEngine[s.EngineID] = s
	}
	want := h.settings.DataPolicy.ExpectedDigest
	problems := []datapolicy.Problem{}
	for _, eng := range engines {
		if !enforcesDataPolicies(eng) {
			continue
		}
		id := uuid.UUID(eng.ID.Bytes)
		if status, ok := byEngine[id]; ok && status.PolicyDigest == want && want != "" {
			continue
		}
		problems = append(problems, datapolicy.Problem{Code: datapolicy.ProblemRegoEngineOlder, Detail: eng.Name})
	}
	return problems, nil
}

// ── conversions and responses ────────────────────────────────────────────────

func dataPolicyUnauthorized() UnauthorizedJSONResponse {
	return UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}
}

func forbiddenDataPolicies() ForbiddenJSONResponse {
	return ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only the owner of the catalog's connection or an admin may manage its data policies"}
}

// forbiddenDataPolicyAdmin refuses the deployment-wide operations: revisions,
// rollback and status belong to global admins, not to catalog owners.
func forbiddenDataPolicyAdmin() ForbiddenJSONResponse {
	return ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only an admin may manage data policy revisions and read their status"}
}

func dataPolicyNotFound() NotFoundJSONResponse {
	return NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "data policy not found"}
}

func dataPoliciesDisabled() ConflictJSONResponse {
	return ConflictJSONResponse{Code: ErrorCodeDataPoliciesDisabled, Message: "data policies are off (BALEIA_DATA_POLICIES)"}
}

// dataPoliciesExternal refuses a change to Baleia's own data policies while an
// external OPA governs (ADR 0033): they are kept but read-only.
func dataPoliciesExternal() ConflictJSONResponse {
	return ConflictJSONResponse{Code: ErrorCodeDataPoliciesExternal, Message: "data policies are governed by an external OPA; Baleia's policy screens are read-only"}
}

// dataPoliciesRefusal refuses a change to Baleia's own data policies: external
// mode keeps them read-only, and off turns them off.
func (h *DataPolicyHandlers) dataPoliciesRefusal() (ConflictJSONResponse, bool) {
	switch {
	case h.settings.DataPolicy.External:
		return dataPoliciesExternal(), true
	case !h.settings.DataPolicy.Enabled:
		return dataPoliciesDisabled(), true
	}
	return ConflictJSONResponse{}, false
}

// dataPolicyMode is BALEIA_DATA_POLICIES as the API reports it: off, opa or
// external.
func dataPolicyMode(s DataPolicySettings) DataPolicyGovernanceMode {
	switch {
	case s.External:
		return DataPolicyGovernanceModeExternal
	case s.Enabled:
		return DataPolicyGovernanceModeOPA
	default:
		return DataPolicyGovernanceModeOff
	}
}

// catalogAccessResponse maps the catalog check to its response, or reports
// that the handler goes on.
func catalogAccessResponse[R any](err error, unauth, forbidden, notFound R) (R, bool) {
	var zero R
	switch {
	case errors.Is(err, authz.ErrUnauthenticated):
		return unauth, true
	case errors.Is(err, authz.ErrForbidden):
		return forbidden, true
	case errors.Is(err, authz.ErrNotFound):
		return notFound, true
	}
	return zero, false
}

// catalogTargetRefusal maps catalogNames' refusals to a 422.
func catalogTargetRefusal(err error) (UnprocessableEntityJSONResponse, bool) {
	switch {
	case errors.Is(err, errPoliciesUnenforced):
		return unprocessable(ErrorCodeDataPoliciesUnenforced, "every engine the catalog is bound to must enforce data policies, and one must"), true
	case errors.Is(err, errUnsupportedCatalog):
		return unprocessable(ErrorCodeDataPoliciesUnsupported, "data policies need a catalog whose views Baleia can read (Iceberg REST)"), true
	}
	return UnprocessableEntityJSONResponse{}, false
}

func publishRefusal(err error) (DataPolicyRefusedJSONResponse, bool) {
	var refused *datapolicy.RefusedError
	if !errors.As(err, &refused) {
		return DataPolicyRefusedJSONResponse{}, false
	}
	out := DataPolicyRefusedJSONResponse{Code: ErrorCodeDataPolicyInvalid, Message: "the data policies cannot be published", Problems: make([]DataPolicyProblem, 0, len(refused.Problems))}
	for _, p := range refused.Problems {
		problem := DataPolicyProblem{Code: DataPolicyProblemCode(p.Code)}
		if p.PolicyID != uuid.Nil {
			id := openapi_types.UUID(p.PolicyID)
			problem.PolicyId = &id
		}
		if p.Detail != "" {
			detail := p.Detail
			problem.Detail = &detail
		}
		out.Problems = append(out.Problems, problem)
	}
	return out, true
}

// validateDataPolicy normalizes p and maps its field errors to a 422.
func validateDataPolicy(p *datapolicy.Policy) (UnprocessableEntityJSONResponse, bool) {
	p.Normalize()
	err := p.Validate()
	var invalid *datapolicy.InvalidError
	if !errors.As(err, &invalid) {
		return UnprocessableEntityJSONResponse{}, false
	}
	fields := make([]FieldError, 0, len(invalid.Fields))
	for _, f := range invalid.Fields {
		fields = append(fields, FieldError{Field: f.Field, Code: FieldCode(f.Code)})
	}
	return unprocessableFields("the data policy is invalid", fields...), true
}

// dataPolicyNameTaken reports whether a mask by tag and a column mask of the
// catalog would share a name. A mask by tag expands into column masks named
// after it, so the two kinds share the catalog's name space (ADR 0033).
func (h *DataPolicyHandlers) dataPolicyNameTaken(ctx context.Context, p datapolicy.Policy) (bool, error) {
	if p.Kind != datapolicy.KindTagMask && p.Kind != datapolicy.KindColumnMask {
		return false, nil
	}
	policies, err := h.policies.ListByCatalog(ctx, p.Target.CatalogID)
	if err != nil {
		return false, err
	}
	for _, existing := range policies {
		if existing.ID == p.ID || existing.Name != p.Name {
			continue
		}
		if p.Kind == datapolicy.KindTagMask && existing.Kind == datapolicy.KindColumnMask {
			return true, nil
		}
		if p.Kind == datapolicy.KindColumnMask && existing.Kind == datapolicy.KindTagMask {
			return true, nil
		}
	}
	return false, nil
}

func dataPolicyFromRequest(b CreateDataPolicyRequest, catalogID uuid.UUID) datapolicy.Policy {
	p := datapolicy.Policy{
		Name: b.Name, Kind: datapolicy.Kind(b.Kind),
		Target:   datapolicy.Target{CatalogID: catalogID},
		Subjects: subjectsFromPublic(b.Subjects),
	}
	if b.Description != nil {
		p.Description = *b.Description
	}
	if b.Schema != nil {
		p.Target.Schema = *b.Schema
	}
	if b.Table != nil {
		p.Target.Table = *b.Table
	}
	if b.Column != nil {
		p.Target.Column = *b.Column
	}
	if b.Tag != nil {
		p.Target.Tag = *b.Tag
	}
	if b.Mode != nil {
		p.Mode = datapolicy.Mode(*b.Mode)
	}
	if b.Priority != nil {
		p.Priority = *b.Priority
	}
	if b.Template != nil {
		p.Template = templateFromPublic(*b.Template)
	}
	if b.State != nil {
		p.State = datapolicy.State(*b.State)
	}
	if b.Expression != nil {
		p.Expression = *b.Expression
	}
	if b.ConstantValue != nil {
		p.ConstantValue = *b.ConstantValue
	}
	if b.KeepCharacters != nil {
		p.KeepCharacters = *b.KeepCharacters
	}
	if b.KeepFrom != nil {
		p.KeepFrom = string(*b.KeepFrom)
	}
	return p
}

// The API spells the null template null_value: a bare null is not an enum
// value in OpenAPI.
func templateFromPublic(t DataPolicyTemplate) datapolicy.MaskTemplate {
	if t == DataPolicyTemplateNull {
		return datapolicy.MaskTemplateNull
	}
	return datapolicy.MaskTemplate(t)
}

func templateToPublic(t datapolicy.MaskTemplate) DataPolicyTemplate {
	if t == datapolicy.MaskTemplateNull {
		return DataPolicyTemplateNull
	}
	return DataPolicyTemplate(t)
}

func subjectsFromPublic(in []DataPolicySubject) []datapolicy.Subject {
	out := make([]datapolicy.Subject, 0, len(in))
	for _, s := range in {
		var sub datapolicy.Subject
		if s.User != nil {
			sub.User = s.User.String()
		}
		if s.Team != nil {
			sub.Team = s.Team.String()
		}
		if s.Group != nil {
			sub.Group = *s.Group
		}
		if s.ServiceAccount != nil {
			sub.ServiceAccount = s.ServiceAccount.String()
		}
		if s.Everyone != nil {
			sub.Everyone = *s.Everyone
		}
		if s.Except != nil {
			sub.Except = subjectsFromPublic(*s.Except)
		}
		out = append(out, sub)
	}
	return out
}

func subjectsToPublic(in []datapolicy.Subject) []DataPolicySubject {
	out := make([]DataPolicySubject, 0, len(in))
	for _, s := range in {
		var sub DataPolicySubject
		if id, err := uuid.Parse(s.User); err == nil {
			v := openapi_types.UUID(id)
			sub.User = &v
		}
		if id, err := uuid.Parse(s.Team); err == nil {
			v := openapi_types.UUID(id)
			sub.Team = &v
		}
		if id, err := uuid.Parse(s.ServiceAccount); err == nil {
			v := openapi_types.UUID(id)
			sub.ServiceAccount = &v
		}
		if s.Group != "" {
			g := s.Group
			sub.Group = &g
		}
		if s.Everyone {
			everyone := true
			sub.Everyone = &everyone
		}
		if len(s.Except) > 0 {
			except := subjectsToPublic(s.Except)
			sub.Except = &except
		}
		out = append(out, sub)
	}
	return out
}

func (h *DataPolicyHandlers) dataPolicyToPublic(p datapolicy.Policy) DataPolicy {
	// In external mode Baleia's own policies are read-only: do not advertise
	// the edits the handlers refuse.
	actions := []DataPolicyAllowedAction{}
	if !h.settings.DataPolicy.External {
		actions = append(actions, DataPolicyAllowedActionUpdate, DataPolicyAllowedActionDelete)
	}
	out := DataPolicy{
		AllowedActions: &actions,
		Id:             openapi_types.UUID(p.ID), CatalogId: openapi_types.UUID(p.Target.CatalogID),
		Name: p.Name, Description: p.Description, Kind: DataPolicyKind(p.Kind),
		Schema: p.Target.Schema, Table: p.Target.Table, Priority: p.Priority,
		Subjects: subjectsToPublic(p.Subjects), Expression: p.Expression,
		State: DataPolicyState(p.State), Validation: DataPolicyValidation(p.Validation),
		Version: p.Version, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		Writes: writesToPublic(p.Writes()),
	}
	if p.Target.Column != "" {
		column := p.Target.Column
		out.Column = &column
	}
	if p.Target.Tag != "" {
		tag := p.Target.Tag
		out.Tag = &tag
	}
	if p.ConstantValue != "" {
		value := p.ConstantValue
		out.ConstantValue = &value
	}
	if p.KeepCharacters != 0 {
		keep := p.KeepCharacters
		out.KeepCharacters = &keep
	}
	if p.KeepFrom != "" {
		from := DataPolicyKeepFrom(p.KeepFrom)
		out.KeepFrom = &from
	}
	if p.Mode != "" {
		mode := DataPolicyMode(p.Mode)
		out.Mode = &mode
	}
	if p.Compiled != "" {
		compiled := p.Compiled
		out.Compiled = &compiled
	}
	if p.Template != "" {
		template := templateToPublic(p.Template)
		out.Template = &template
	}
	if p.InvalidReason != "" {
		reason, detail := p.InvalidReason, p.InvalidDetail
		out.InvalidReason, out.InvalidDetail = &reason, &detail
	}
	if p.CreatedBy != uuid.Nil {
		by := openapi_types.UUID(p.CreatedBy)
		out.CreatedBy = &by
	}
	return out
}

func writesToPublic(w datapolicy.Writes) DataPolicyWrites {
	return DataPolicyWrites{
		Insert: DataPolicyWriteEffect(w.Insert), Update: DataPolicyWriteEffect(w.Update),
		Delete: DataPolicyWriteEffect(w.Delete), Merge: DataPolicyWriteEffect(w.Merge),
	}
}

func revisionToPublic(rev datapolicy.Revision, published bool) DataPolicyRevision {
	out := DataPolicyRevision{
		Id: openapi_types.UUID(rev.ID), Number: rev.Number, Reason: DataPolicyRevisionReason(rev.Reason),
		Digest: rev.Digest, NotAfter: rev.NotAfter, CreatedAt: rev.CreatedAt, Published: published,
	}
	if rev.SourceID != nil {
		source := openapi_types.UUID(*rev.SourceID)
		out.SourceId = &source
	}
	if rev.CreatedBy != nil {
		by := openapi_types.UUID(*rev.CreatedBy)
		out.CreatedBy = &by
	}
	return out
}
