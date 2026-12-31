package api

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// targetError is a target that cannot be used: 404 when it is not a target of
// the workspace (no existence oracle), else 422 with a code.
type targetError struct {
	notFound bool
	code     ErrorCode
	message  string
}

func (e *targetError) Error() string { return string(e.code) + ": " + e.message }

func (e *targetError) unprocessable() UnprocessableEntityJSONResponse {
	field, msg := "target", e.message
	return UnprocessableEntityJSONResponse{
		Code:    e.code,
		Message: e.message,
		Errors: []struct {
			Field   *string `json:"field,omitempty"`
			Message *string `json:"message,omitempty"`
		}{{Field: &field, Message: &msg}},
	}
}

var errTargetNotFound = &targetError{notFound: true, code: ErrorCodeNotFound, message: "target not found"}

var errTargetWithheld = &targetError{
	code:    ErrorCodeDataPoliciesUnenforced,
	message: "the catalog, or one on the same warehouse, has data policies this engine does not apply; use an engine that applies them",
}

func usable(r db.ListWorkspaceTargetsRow) bool {
	return r.BindingEnabled && r.EngineEnabled && r.CatalogEnabled
}

// preferred leaves out of an implicit choice an engine that follows a
// connection, when another engine serves the same catalog.
func preferred(rows []db.ListWorkspaceTargetsRow) []db.ListWorkspaceTargetsRow {
	other := map[[16]byte]bool{}
	for _, r := range rows {
		if !r.EngineFollowsConnection {
			other[r.CatalogID.Bytes] = true
		}
	}
	return slices.DeleteFunc(rows, func(r db.ListWorkspaceTargetsRow) bool {
		return r.EngineFollowsConnection && other[r.CatalogID.Bytes]
	})
}

func rowTarget(r db.ListWorkspaceTargetsRow, schema string) queryengine.Target {
	return queryengine.Target{
		EngineID:      r.EngineID,
		EngineKind:    r.EngineKind,
		EngineName:    r.EngineName,
		BindingID:     r.BindingID,
		CatalogID:     r.CatalogID,
		CatalogName:   r.CatalogName,
		EngineCatalog: r.EngineCatalogName,
		Schema:        schema,
	}
}

// ResolveTarget decides where a run executes (#13):
//
//  1. an explicit binding, or a catalog (with engine_id when it is bound to
//     several engines);
//  2. else the workspace default target;
//  3. else the workspace's only target (one catalog with one binding);
//  4. else 422 target_required.
//
// The binding's catalog must be one the workspace may use (#16), else 404; the
// binding, engine and catalog must be enabled, else 422 target_unavailable. A
// binding withheld from its engine (ADR 0032) is 422 data_policies_unenforced
// when chosen, and an implicit choice passes over it. A grant never makes the
// target read-only: the engine and the catalog manager decide what may be
// written (#651). There is no fallback to the workspace owner's first catalog
// or to polaris_catalog_name.
func (h *core) ResolveTarget(ctx context.Context, ws db.Workspace, req *TargetRequest) (queryengine.Target, error) {
	rows, err := h.access.Targets(ctx, ws.ID)
	if err != nil {
		return queryengine.Target{}, err
	}
	schema := ""
	if req != nil && req.Schema != nil {
		schema = *req.Schema
	}
	unavailable := &targetError{code: ErrorCodeTargetUnavailable, message: "the target's binding, engine or catalog is disabled"}

	switch {
	case req != nil && req.BindingId != nil:
		for _, r := range rows {
			if r.BindingID.Bytes == *req.BindingId {
				if !usable(r) {
					return queryengine.Target{}, unavailable
				}
				if r.PolicyWithheld {
					return queryengine.Target{}, errTargetWithheld
				}
				return rowTarget(r, schema), nil
			}
		}
		return queryengine.Target{}, errTargetNotFound

	case req != nil && req.CatalogId != nil:
		var bound, live []db.ListWorkspaceTargetsRow
		withheld := false
		for _, r := range rows {
			if r.CatalogID.Bytes != *req.CatalogId {
				continue
			}
			if req.EngineId != nil && r.EngineID.Bytes != *req.EngineId {
				continue
			}
			bound = append(bound, r)
			switch {
			case !usable(r):
			case r.PolicyWithheld:
				withheld = true
			default:
				live = append(live, r)
			}
		}
		live = preferred(live)
		switch {
		case len(bound) == 0:
			return queryengine.Target{}, errTargetNotFound
		case len(live) == 0 && withheld:
			return queryengine.Target{}, errTargetWithheld
		case len(live) == 0:
			return queryengine.Target{}, unavailable
		case len(live) > 1:
			return queryengine.Target{}, &targetError{code: ErrorCodeEngineRequired, message: "the catalog is bound to several engines; set engine_id or binding_id"}
		}
		return rowTarget(live[0], schema), nil
	}

	if ws.DefaultBindingID.Valid {
		if schema == "" && ws.DefaultSchema != nil {
			schema = *ws.DefaultSchema
		}
		for _, r := range rows {
			if r.BindingID == ws.DefaultBindingID && usable(r) {
				if r.PolicyWithheld {
					return queryengine.Target{}, errTargetWithheld
				}
				return rowTarget(r, schema), nil
			}
		}
		return queryengine.Target{}, &targetError{code: ErrorCodeTargetUnavailable, message: "the workspace default target is no longer available"}
	}

	var live []db.ListWorkspaceTargetsRow
	catalogs := map[[16]byte]bool{}
	withheld := false
	for _, r := range rows {
		switch {
		case !usable(r):
		case r.PolicyWithheld:
			withheld = true
		default:
			live = append(live, r)
			catalogs[r.CatalogID.Bytes] = true
		}
	}
	if live = preferred(live); len(live) == 1 && len(catalogs) == 1 {
		return rowTarget(live[0], schema), nil
	}
	if len(live) == 0 && withheld {
		return queryengine.Target{}, errTargetWithheld
	}
	return queryengine.Target{}, &targetError{code: ErrorCodeTargetRequired, message: "choose a target: the workspace has no default and more than one, or no, target"}
}

// ListWorkspaceTargets returns the usable targets of a workspace to its members.
func (h *WorkspaceHandlers) ListWorkspaceTargets(ctx context.Context, request ListWorkspaceTargetsRequestObject) (ListWorkspaceTargetsResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); errors.Is(err, ErrWorkspaceNotFound) {
		return ListWorkspaceTargets404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "workspace not found"}}, nil
	} else if err != nil {
		return nil, err
	}
	wsID := db.UUID{Bytes: request.Id, Valid: true}
	ws, err := h.access.Workspace(ctx, wsID)
	if err != nil {
		return nil, err
	}
	rows, err := h.access.Targets(ctx, wsID)
	if err != nil {
		return nil, err
	}
	out := make([]WorkspaceTarget, 0, len(rows))
	for _, r := range rows {
		if !usable(r) || r.PolicyWithheld {
			continue
		}
		out = append(out, WorkspaceTarget{
			BindingId:         openapi_types.UUID(r.BindingID.Bytes),
			CatalogId:         openapi_types.UUID(r.CatalogID.Bytes),
			CatalogName:       r.CatalogName,
			EngineId:          openapi_types.UUID(r.EngineID.Bytes),
			EngineName:        r.EngineName,
			EngineKind:        r.EngineKind,
			EngineCatalogName: r.EngineCatalogName,
			Mode:              WorkspaceTargetMode(r.Mode),
			IsDefault:         ws.DefaultBindingID.Valid && ws.DefaultBindingID == r.BindingID,
		})
	}
	return ListWorkspaceTargets200JSONResponse(out), nil
}

// ListWorkspaceEngines returns to the members of a workspace what the SQL
// editor needs about each engine of its targets, and nothing about how the
// engine is connected. GET /engines lists only the caller's own.
func (h *WorkspaceHandlers) ListWorkspaceEngines(ctx context.Context, request ListWorkspaceEnginesRequestObject) (ListWorkspaceEnginesResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); errors.Is(err, ErrWorkspaceNotFound) {
		return ListWorkspaceEngines404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "workspace not found"}}, nil
	} else if err != nil {
		return nil, err
	}
	rows, err := h.access.Targets(ctx, db.UUID{Bytes: request.Id, Valid: true})
	if err != nil {
		return nil, err
	}
	seen := map[[16]byte]bool{}
	var engines []db.Engine
	for _, r := range rows {
		if !usable(r) || r.PolicyWithheld || seen[r.EngineID.Bytes] {
			continue
		}
		seen[r.EngineID.Bytes] = true
		e, err := h.topology.Engine(ctx, r.EngineID)
		if errors.Is(err, db.ErrNoRows) {
			continue // deleted since the targets were read
		}
		if err != nil {
			return nil, err
		}
		engines = append(engines, e)
	}
	slices.SortFunc(engines, func(a, b db.Engine) int { return strings.Compare(a.Name, b.Name) })

	out := make([]WorkspaceEngine, len(engines))
	inParallel(len(engines), func(i int) {
		e := engines[i]
		rt := h.engineRuntime(ctx, e)
		out[i] = WorkspaceEngine{
			Id:           openapi_types.UUID(e.ID.Bytes),
			Name:         e.Name,
			Kind:         e.Kind,
			IdentityMode: WorkspaceEngineIdentityMode(e.IdentityMode),
			Version:      rt.Probe.Version,
			Capabilities: rt.Capabilities,
			Dialect:      rt.Dialect,
		}
	})
	return ListWorkspaceEngines200JSONResponse(out), nil
}

// ListWorkspaceWithheldCatalogs returns what ListWorkspaceTargets leaves out
// because of data policies. It is a list of its own so that no reader of the
// targets takes one of these for a place to run.
func (h *WorkspaceHandlers) ListWorkspaceWithheldCatalogs(ctx context.Context, request ListWorkspaceWithheldCatalogsRequestObject) (ListWorkspaceWithheldCatalogsResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); errors.Is(err, ErrWorkspaceNotFound) {
		return ListWorkspaceWithheldCatalogs404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "workspace not found"}}, nil
	} else if err != nil {
		return nil, err
	}
	rows, err := h.access.Targets(ctx, db.UUID{Bytes: request.Id, Valid: true})
	if err != nil {
		return nil, err
	}
	out := []WithheldCatalog{}
	for _, r := range rows {
		if usable(r) && r.PolicyWithheld {
			out = append(out, WithheldCatalog{
				BindingId:   openapi_types.UUID(r.BindingID.Bytes),
				CatalogId:   openapi_types.UUID(r.CatalogID.Bytes),
				CatalogName: r.CatalogName,
				EngineId:    openapi_types.UUID(r.EngineID.Bytes),
				EngineName:  r.EngineName,
			})
		}
	}
	return ListWorkspaceWithheldCatalogs200JSONResponse(out), nil
}

// asTargetError reports whether err is a target failure.
func asTargetError(err error) (*targetError, bool) {
	var te *targetError
	ok := errors.As(err, &te)
	return te, ok
}
