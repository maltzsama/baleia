package api

import (
	"context"
	"errors"
	"time"

	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/metadata/browse"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/workbench/savedqueries"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// favoriteStore keeps what a person marked; *repo.Repo implements it (#1213).
type favoriteStore interface {
	FavoritesOf(ctx context.Context, user, workspace db.UUID) ([]repo.Favorite, error)
	MarkFavorite(ctx context.Context, user, workspace db.UUID, kind string, resource db.UUID, now time.Time) (time.Time, error)
	UnmarkFavorite(ctx context.Context, user, workspace db.UUID, kind string, resource db.UUID) error
}

// noFavorites stands in where no store is wired: nothing is marked, nothing can be.
type noFavorites struct{}

func (noFavorites) FavoritesOf(context.Context, db.UUID, db.UUID) ([]repo.Favorite, error) {
	return nil, nil
}

func (noFavorites) MarkFavorite(context.Context, db.UUID, db.UUID, string, db.UUID, time.Time) (time.Time, error) {
	return time.Time{}, errors.New("favorites are not available without a store")
}

func (noFavorites) UnmarkFavorite(context.Context, db.UUID, db.UUID, string, db.UUID) error {
	return nil
}

// favoriteItem names one favorite as the caller may see it. visible is false for
// an item that is gone or that the caller cannot read, whichever it is: nothing
// of it is returned, so a favorite never discloses what its owner lost access to.
func (h *QueryHandlers) favoriteItem(ctx context.Context, ws db.UUID, kind FavoriteKind, id db.UUID) (item Favorite, visible bool, err error) {
	item = Favorite{Kind: kind, ResourceId: openapi_types.UUID(id.Bytes)}
	switch kind {
	case FavoriteKindSavedQuery:
		q, err := h.saved.Get(ctx, ws, id)
		if errors.Is(err, savedqueries.ErrNotFound) {
			return item, false, nil
		}
		if err != nil {
			return item, false, err
		}
		_, se, err := h.requireSpace(ctx, ws, q.SpaceID, authz.SpaceViewer)
		if err != nil || se != nil {
			return item, false, err
		}
		space := openapi_types.UUID(q.SpaceID.Bytes)
		item.Name, item.SpaceId = q.Name, &space
		return item, true, nil
	case FavoriteKindTable:
		t, err := h.browse.TableRef(ctx, ws, id)
		if errors.Is(err, browse.ErrTableNotFound) {
			return item, false, nil
		}
		if err != nil {
			return item, false, err
		}
		catalog := openapi_types.UUID(t.CatalogID.Bytes)
		item.Name, item.CatalogId, item.Namespace = t.Name, &catalog, &t.Namespace
		return item, true, nil
	}
	return item, false, nil
}

// dropUnreachableFavorites unmarks what the person's favorites point at but that
// they can no longer open, and says how many it freed.
func (h *QueryHandlers) dropUnreachableFavorites(ctx context.Context, user, ws db.UUID) (int, error) {
	rows, err := h.favorites.FavoritesOf(ctx, user, ws)
	if err != nil {
		return 0, err
	}
	freed := 0
	for _, row := range rows {
		_, visible, err := h.favoriteItem(ctx, ws, FavoriteKind(row.Kind), row.ResourceID)
		if err != nil {
			return freed, err
		}
		if visible {
			continue
		}
		if err := h.favorites.UnmarkFavorite(ctx, user, ws, row.Kind, row.ResourceID); err != nil {
			return freed, err
		}
		freed++
	}
	return freed, nil
}

// ListFavorites — GET /workspaces/{id}/favorites
func (h *QueryHandlers) ListFavorites(ctx context.Context, request ListFavoritesRequestObject) (ListFavoritesResponseObject, error) {
	ws, nf, err := h.metadataWorkspace(ctx, request.Id)
	if err != nil {
		return nil, err
	}
	if nf {
		return ListFavorites404JSONResponse{NotFoundJSONResponse: metadataNotFound("workspace not found")}, nil
	}
	user, err := uuidFromString(auth.UserIDFromContext(ctx))
	if err != nil {
		return nil, err
	}
	rows, err := h.favorites.FavoritesOf(ctx, user, ws)
	if err != nil {
		return nil, err
	}
	out := FavoriteList{Data: make([]Favorite, 0, len(rows))}
	for _, row := range rows {
		item, visible, err := h.favoriteItem(ctx, ws, FavoriteKind(row.Kind), row.ResourceID)
		if err != nil {
			return nil, err
		}
		if !visible {
			continue
		}
		item.CreatedAt = row.CreatedAt
		out.Data = append(out.Data, item)
	}
	return ListFavorites200JSONResponse(out), nil
}

// AddFavorite — PUT /workspaces/{id}/favorites/{kind}/{resource_id}
func (h *QueryHandlers) AddFavorite(ctx context.Context, request AddFavoriteRequestObject) (AddFavoriteResponseObject, error) {
	ws, nf, err := h.metadataWorkspace(ctx, request.Id)
	if err != nil {
		return nil, err
	}
	if nf {
		return AddFavorite404JSONResponse{NotFoundJSONResponse: metadataNotFound("workspace not found")}, nil
	}
	user, err := uuidFromString(auth.UserIDFromContext(ctx))
	if err != nil {
		return nil, err
	}
	resource := db.UUID{Bytes: request.ResourceId, Valid: true}
	item, visible, err := h.favoriteItem(ctx, ws, request.Kind, resource)
	if err != nil {
		return nil, err
	}
	if !visible {
		return AddFavorite404JSONResponse{NotFoundJSONResponse: metadataNotFound("item not found")}, nil
	}
	now := time.Now().UTC()
	markedAt, err := h.favorites.MarkFavorite(ctx, user, ws, string(request.Kind), resource, now)
	if errors.Is(err, repo.ErrFavoritesFull) {
		// Slots held by items the person can no longer see would otherwise stay
		// taken for good: nothing lists them, so nothing can remove them.
		freed, dropErr := h.dropUnreachableFavorites(ctx, user, ws)
		if dropErr != nil {
			return nil, dropErr
		}
		if freed > 0 {
			markedAt, err = h.favorites.MarkFavorite(ctx, user, ws, string(request.Kind), resource, now)
		}
	}
	if errors.Is(err, repo.ErrFavoritesFull) {
		return AddFavorite422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeResourceExhausted, "too many favorites in this workspace")}, nil
	}
	if err != nil {
		return nil, err
	}
	item.CreatedAt = markedAt
	return AddFavorite200JSONResponse(item), nil
}

// RemoveFavorite — DELETE /workspaces/{id}/favorites/{kind}/{resource_id}
func (h *QueryHandlers) RemoveFavorite(ctx context.Context, request RemoveFavoriteRequestObject) (RemoveFavoriteResponseObject, error) {
	ws, nf, err := h.metadataWorkspace(ctx, request.Id)
	if err != nil {
		return nil, err
	}
	if nf {
		return RemoveFavorite404JSONResponse{NotFoundJSONResponse: metadataNotFound("workspace not found")}, nil
	}
	user, err := uuidFromString(auth.UserIDFromContext(ctx))
	if err != nil {
		return nil, err
	}
	if err := h.favorites.UnmarkFavorite(ctx, user, ws, string(request.Kind), db.UUID{Bytes: request.ResourceId, Valid: true}); err != nil {
		return nil, err
	}
	return RemoveFavorite204Response{}, nil
}
