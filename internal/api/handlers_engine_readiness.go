package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/execscope"
	"github.com/maltzsama/baleia/internal/queryengine"
)

// readinessTimeout answers before a browser or a proxy gives up, and before the
// engine's own bound on its check.
const readinessTimeout = 10 * time.Second

// GetEngineReadiness — GET /engines/{id}/readiness. Whether the caller can use
// the engine, asked with the caller's token and catalogs (ADR 0032). The answer
// carries no text of the engine.
func (h *CatalogHandlers) GetEngineReadiness(ctx context.Context, request GetEngineReadinessRequestObject) (GetEngineReadinessResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return GetEngineReadiness401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	id := db.UUID{Bytes: request.Id, Valid: true}
	catalogs, err := h.reachableCatalogs(ctx, p.UserID, id)
	if err != nil {
		return nil, err
	}
	eng, _, err := h.authz().Engine(ctx, p, id, authz.ActRead)
	// Who queries the engine through a workspace may ask too: the view of an
	// engine itself is for administrators and the connection's owner.
	if errors.Is(err, authz.ErrNotFound) && len(catalogs) > 0 && !p.IsAgent() {
		eng, err = h.topology.Engine(ctx, id)
	}
	if errors.Is(err, authz.ErrNotFound) {
		return GetEngineReadiness404JSONResponse{NotFoundJSONResponse: engineNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	out := h.engineReadiness(ctx, p.UserID, eng, catalogs)
	return GetEngineReadiness200JSONResponse(out), nil
}

func (h *CatalogHandlers) engineReadiness(ctx context.Context, user db.UUID, eng db.Engine, catalogs []string) EngineReadiness {
	notApplicable := EngineReadiness{State: EngineReadinessStateNotApplicable}
	if !eng.Enabled || h.engines == nil {
		return notApplicable
	}
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	notChecked := func(err error) EngineReadiness {
		code := readinessCode(ctx, err)
		h.logger.InfoContext(ctx, "engine readiness not checked", "engine_id", idString(eng.ID), "code", code, "err", err)
		return EngineReadiness{State: EngineReadinessStateNotChecked, Code: &code}
	}
	engine, err := h.engines.Get(ctx, eng.ID)
	if err != nil {
		// Only an engine reached per user has such a check.
		if eng.IdentityMode != queryengine.IdentityPerUser {
			return notApplicable
		}
		return notChecked(err)
	}
	checker, ok := queryengine.As[queryengine.ReadinessChecker](engine)
	if !ok {
		return notApplicable
	}
	token, err := queryengine.SessionToken(ctx, engine, queryengine.SessionSpec{
		Identity: queryengine.Identity{Principal: idString(user)},
	})
	if err != nil {
		return notChecked(err)
	}
	blocked, err := checker.CheckReadiness(ctx, token, catalogs)
	switch {
	case blocked:
		return EngineReadiness{State: EngineReadinessStateBlocked}
	case err != nil:
		return notChecked(err)
	}
	return EngineReadiness{State: EngineReadinessStateReady}
}

// reachableCatalogs is the scope of every workspace of user on the engine.
func (h *CatalogHandlers) reachableCatalogs(ctx context.Context, user, engineID db.UUID) ([]string, error) {
	workspaces, err := h.queries.ListWorkspacesByUser(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("list the caller's workspaces: %w", err)
	}
	var catalogs []string
	for _, w := range workspaces {
		scope, err := execscope.For(h.queries, w.ID, engineID)(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the catalog scope: %w", err)
		}
		catalogs = append(catalogs, scope...)
	}
	slices.Sort(catalogs)
	return slices.Compact(catalogs), nil
}

// readinessCode says why a readiness is not known.
func readinessCode(ctx context.Context, err error) EngineReadinessCode {
	switch {
	case errors.Is(err, queryengine.ErrNothingToCheck):
		return EngineReadinessCodeNoCatalog
	case ctx.Err() != nil:
		return EngineReadinessCodeTimeout
	}
	switch code := queryengine.CodeOf(err); code {
	case queryengine.CodeUserSignInRequired, queryengine.CodeUserTokenExpired,
		queryengine.CodeUserTokenClientMismatch, queryengine.CodeUserTokenUnsupported:
		return EngineReadinessCode(code)
	case queryengine.CodeTimeout:
		return EngineReadinessCodeTimeout
	case queryengine.CodePermission:
		return EngineReadinessCodeRefused
	}
	return EngineReadinessCodeUnreachable
}
