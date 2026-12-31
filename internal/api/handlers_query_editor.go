package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/agentpolicy"
	"github.com/maltzsama/baleia/internal/arrowipc"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/content"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/resultview"
	"github.com/maltzsama/baleia/internal/storage"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/workbench/executions"
	"github.com/maltzsama/baleia/internal/workbench/folders"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
	"github.com/maltzsama/baleia/internal/workbench/savedqueries"
	"github.com/maltzsama/baleia/internal/workload"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// ── Helpers ───────────────────────────────────────────────────────────────────

// ── Folders ───────────────────────────────────────────────────────────────────

func (h *QueryHandlers) ListFolders(ctx context.Context, request ListFoldersRequestObject) (ListFoldersResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return ListFolders401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	userID, err := uuidFromString(auth.UserIDFromContext(ctx))
	if err != nil {
		return nil, err
	}
	var spaceID db.UUID
	if request.Params.SpaceId != nil {
		spaceID = db.UUID{Bytes: *request.Params.SpaceId, Valid: true}
	}
	// With a parent, only its children; without, every visible folder.
	var parent *db.UUID
	if request.Params.ParentId != nil {
		parent = &db.UUID{Bytes: *request.Params.ParentId, Valid: true}
	}
	visible, err := h.folders.List(ctx, workspaceIDFromRequest(request.Id), userID, spaceID, parent)
	if err != nil {
		return nil, err
	}

	result := make([]QueryFolder, 0, len(visible))
	for _, f := range visible {
		result = append(result, dbFolderToPublic(f))
	}
	return ListFolders200JSONResponse(result), nil
}

func (h *QueryHandlers) CreateFolder(ctx context.Context, request CreateFolderRequestObject) (CreateFolderResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return CreateFolder401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	ws := workspaceIDFromRequest(request.Id)
	space, se, err := h.spaceForWrite(ctx, ws, request.Body.SpaceId, authz.SpaceEditor)
	if err != nil {
		return nil, err
	}
	if se != nil {
		if se.status == 403 {
			return CreateFolder403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "you may not edit this space"}}, nil
		}
		return CreateFolder404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "space not found"}}, nil
	}

	var parent *db.UUID
	if request.Body.ParentId != nil {
		parent = &db.UUID{Bytes: *request.Body.ParentId, Valid: true}
	}
	folderSlug := ""
	if request.Body.Slug != nil {
		folderSlug = *request.Body.Slug
	}
	folder, err := h.folders.Create(ctx, ws, space.ID, parent, request.Body.Name, folderSlug)
	switch {
	case errors.Is(err, folders.ErrParentNotFound):
		return CreateFolder404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "parent folder not found"}}, nil
	case errors.Is(err, folders.ErrInvalidSlug):
		return CreateFolder422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "slug must match ^[a-z][a-z0-9_]{0,62}$")}, nil
	case errors.Is(err, folders.ErrSlugTaken):
		return CreateFolder422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeConflict, "a folder with this slug already exists in the space")}, nil
	case err != nil:
		return nil, err
	}

	return CreateFolder201JSONResponse(dbFolderToPublic(folder)), nil
}

func (h *QueryHandlers) DeleteFolder(ctx context.Context, request DeleteFolderRequestObject) (DeleteFolderResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return DeleteFolder401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	ws := workspaceIDFromRequest(request.Id)
	folderID := db.UUID{Bytes: request.FolderId, Valid: true}
	folder, err := h.folders.Get(ctx, ws, folderID)
	if errors.Is(err, folders.ErrNotFound) {
		return DeleteFolder404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "folder not found"}}, nil
	}
	if err != nil {
		return nil, err
	}
	_, se, err := h.requireSpace(ctx, ws, folder.SpaceID, authz.SpaceEditor)
	if err != nil {
		if errors.Is(err, authz.ErrUnauthenticated) {
			return DeleteFolder401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
		}
		return nil, err
	}
	if se != nil {
		if se.status == 403 {
			return DeleteFolder403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "you may not edit this space"}}, nil
		}
		return DeleteFolder404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "folder not found"}}, nil
	}

	if err := h.folders.Delete(ctx, ws, folderID); errors.Is(err, folders.ErrNotFound) {
		return DeleteFolder404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "folder not found"}}, nil
	} else if err != nil {
		return nil, err
	}

	return DeleteFolder204Response{}, nil
}

// ── Saved Queries ─────────────────────────────────────────────────────────────

func (h *QueryHandlers) ListSavedQueries(ctx context.Context, request ListSavedQueriesRequestObject) (ListSavedQueriesResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return ListSavedQueries401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	var lim *int32
	if request.Params.Limit != nil {
		if *request.Params.Limit < 1 || *request.Params.Limit > 200 {
			return ListSavedQueries422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "limit must be between 1 and 200")}, nil
		}
		v := int32(*request.Params.Limit)
		lim = &v
	}

	filter := savedqueries.Filter{Q: request.Params.Q, Limit: lim}
	if request.Params.FolderId != nil {
		filter.FolderID = db.UUID{Bytes: *request.Params.FolderId, Valid: true}
	}
	if request.Params.SpaceId != nil {
		filter.SpaceID = db.UUID{Bytes: *request.Params.SpaceId, Valid: true}
	}
	userID, err := uuidFromString(auth.UserIDFromContext(ctx))
	if err != nil {
		return nil, err
	}
	items, err := h.saved.List(ctx, workspaceIDFromRequest(request.Id), userID, filter)
	if err != nil {
		return nil, err
	}

	result := make([]SavedQuery, 0, len(items))
	for _, it := range items {
		result = append(result, dbSavedQueryToPublic(it.Query, it.Version))
	}
	return ListSavedQueries200JSONResponse(result), nil
}

func (h *QueryHandlers) CreateSavedQuery(ctx context.Context, request CreateSavedQueryRequestObject) (CreateSavedQueryResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return CreateSavedQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	userID := auth.UserIDFromContext(ctx)
	createdBy, err := uuidFromString(userID)
	if err != nil {
		return nil, err
	}

	ws := workspaceIDFromRequest(request.Id)
	space, se, err := h.spaceForWrite(ctx, ws, request.Body.SpaceId, authz.SpaceEditor)
	if err != nil {
		return nil, err
	}
	if se != nil {
		if se.status == 403 {
			return CreateSavedQuery403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "you may not edit this space"}}, nil
		}
		return CreateSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "space not found"}}, nil
	}

	defs, badParameters := parameterDefinitions(request.Body.Parameters)
	if len(badParameters) > 0 {
		return CreateSavedQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields("invalid query parameters", badParameters...)}, nil
	}
	in := savedqueries.New{
		SpaceID:    space.ID,
		Name:       request.Body.Name,
		SQL:        request.Body.Sql,
		Target:     h.savedQueryTargetFunc(ws, request.Body.Target),
		Parameters: parametersJSON(defs),
	}
	if request.Body.FolderId != nil {
		in.FolderID = db.UUID{Bytes: *request.Body.FolderId, Valid: true}
	}
	if request.Body.Slug != nil {
		in.Slug = *request.Body.Slug
	}
	query, err := h.saved.Create(ctx, createdBy, ws, in)
	var te *targetError
	switch {
	case errors.Is(err, savedqueries.ErrFolderNotFound):
		return CreateSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "folder not found"}}, nil
	case errors.Is(err, savedqueries.ErrInvalidSlug):
		return CreateSavedQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "slug must match ^[a-z][a-z0-9_]{0,62}$")}, nil
	case errors.As(err, &te):
		return CreateSavedQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(savedQueryTargetCode(te))}, nil
	case errors.Is(err, savedqueries.ErrNameTaken):
		return savedQueryConflict("a saved query with this name already exists in this workspace"), nil
	case err != nil:
		return nil, err
	}

	return CreateSavedQuery201JSONResponse(dbSavedQueryToPublic(query, 1)), nil
}

func (h *QueryHandlers) GetSavedQuery(ctx context.Context, request GetSavedQueryRequestObject) (GetSavedQueryResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return GetSavedQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	var queryID db.UUID
	queryID.Bytes = request.QueryId
	queryID.Valid = true

	ws := workspaceIDFromRequest(request.Id)
	query, err := h.saved.Get(ctx, ws, queryID)
	if errors.Is(err, savedqueries.ErrNotFound) {
		return GetSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "saved query not found"}}, nil
	}
	if err != nil {
		return nil, err
	}
	_, se, err := h.requireSpace(ctx, ws, query.SpaceID, authz.SpaceViewer)
	if err != nil {
		if errors.Is(err, authz.ErrUnauthenticated) {
			return GetSavedQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
		}
		return nil, err
	}
	if se != nil {
		if se.status == 403 {
			return GetSavedQuery403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "not allowed to read this space"}}, nil
		}
		return GetSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "saved query not found"}}, nil
	}

	return GetSavedQuery200JSONResponse(dbSavedQueryToPublic(query, h.savedQueryVersion(ctx, ws, query.ID))), nil
}

func (h *QueryHandlers) UpdateSavedQuery(ctx context.Context, request UpdateSavedQueryRequestObject) (UpdateSavedQueryResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return UpdateSavedQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	ws := workspaceIDFromRequest(request.Id)
	queryID := db.UUID{Bytes: request.QueryId, Valid: true}
	current, err := h.saved.Get(ctx, ws, queryID)
	if errors.Is(err, savedqueries.ErrNotFound) {
		return UpdateSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "saved query not found"}}, nil
	}
	if err != nil {
		return nil, err
	}

	_, se, err := h.requireSpace(ctx, ws, current.SpaceID, authz.SpaceEditor)
	if err != nil {
		if errors.Is(err, authz.ErrUnauthenticated) {
			return UpdateSavedQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
		}
		return nil, err
	}
	if se != nil {
		if se.status == 403 {
			return UpdateSavedQuery403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "you may not edit this space"}}, nil
		}
		return UpdateSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "saved query not found"}}, nil
	}

	spaceID := current.SpaceID
	if request.Body.SpaceId != nil {
		spaceID = db.UUID{Bytes: *request.Body.SpaceId, Valid: true}
		if spaceID != current.SpaceID {
			_, se, err := h.requireSpace(ctx, ws, spaceID, authz.SpaceEditor)
			if err != nil {
				if errors.Is(err, authz.ErrUnauthenticated) {
					return UpdateSavedQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
				}
				return nil, err
			}
			if se != nil {
				if se.status == 403 {
					return UpdateSavedQuery403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "you may not edit the destination space"}}, nil
				}
				return UpdateSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "destination space not found"}}, nil
			}
		}
	}

	updatedBy, err := uuidFromString(auth.UserIDFromContext(ctx))
	if err != nil {
		return nil, err
	}
	defs, badParameters := parameterDefinitions(request.Body.Parameters)
	if len(badParameters) > 0 {
		return UpdateSavedQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields("invalid query parameters", badParameters...)}, nil
	}
	change := savedqueries.Change{
		Name:       request.Body.Name,
		SQL:        request.Body.Sql,
		Slug:       request.Body.Slug,
		SpaceID:    &spaceID,
		MoveToRoot: request.Body.MoveToRoot != nil && *request.Body.MoveToRoot,
	}
	if request.Body.Parameters != nil {
		raw := parametersJSON(defs)
		change.Parameters = &raw
	}
	if request.Body.FolderId != nil {
		change.FolderID = &db.UUID{Bytes: *request.Body.FolderId, Valid: true}
	}
	if request.Body.Target != nil {
		change.Target = h.savedQueryTargetFunc(ws, request.Body.Target)
	}
	if request.Body.ExpectedVersion != nil {
		v := int32(*request.Body.ExpectedVersion)
		change.ExpectedVersion = &v
	}
	updated, err := h.saved.Update(ctx, updatedBy, current, change)
	var te *targetError
	switch {
	case errors.Is(err, savedqueries.ErrFolderNotFound):
		return UpdateSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "folder not found"}}, nil
	case errors.Is(err, savedqueries.ErrInvalidSlug):
		return UpdateSavedQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "slug must match ^[a-z][a-z0-9_]{0,62}$")}, nil
	case errors.As(err, &te):
		return UpdateSavedQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(savedQueryTargetCode(te))}, nil
	case errors.Is(err, savedqueries.ErrNameTaken):
		return savedQueryUpdateConflict("a saved query with this name already exists in this workspace"), nil
	case err != nil:
		if c, ok := h.versionConflictResponse(ctx, err); ok {
			return UpdateSavedQuery409JSONResponse{ConflictJSONResponse: c}, nil
		}
		return nil, err
	}

	return UpdateSavedQuery200JSONResponse(dbSavedQueryToPublic(updated, h.savedQueryVersion(ctx, ws, queryID))), nil
}

func (h *QueryHandlers) DeleteSavedQuery(ctx context.Context, request DeleteSavedQueryRequestObject) (DeleteSavedQueryResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return DeleteSavedQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	ws := workspaceIDFromRequest(request.Id)
	queryID := db.UUID{Bytes: request.QueryId, Valid: true}
	current, err := h.saved.Get(ctx, ws, queryID)
	if errors.Is(err, savedqueries.ErrNotFound) {
		return DeleteSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "saved query not found"}}, nil
	}
	if err != nil {
		return nil, err
	}
	_, se, err := h.requireSpace(ctx, ws, current.SpaceID, authz.SpaceEditor)
	if err != nil {
		if errors.Is(err, authz.ErrUnauthenticated) {
			return DeleteSavedQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
		}
		return nil, err
	}
	if se != nil {
		if se.status == 403 {
			return DeleteSavedQuery403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "you may not edit this space"}}, nil
		}
		return DeleteSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "saved query not found"}}, nil
	}

	actor, err := uuidFromString(auth.UserIDFromContext(ctx))
	if err != nil {
		return nil, err
	}
	if err := h.saved.Delete(ctx, actor, ws, queryID); err != nil {
		if errors.Is(err, content.ErrNotFound) {
			return DeleteSavedQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "saved query not found"}}, nil
		}
		return nil, err
	}

	return DeleteSavedQuery204Response{}, nil
}

// ── Executions ────────────────────────────────────────────────────────────────

const (
	defaultExecutionPage = 20
	maxExecutionPage     = 100
)

func (h *QueryHandlers) ListExecutions(ctx context.Context, request ListExecutionsRequestObject) (ListExecutionsResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return ListExecutions401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	caller := auth.UserIDFromContext(ctx)
	callerID, err := uuidFromString(caller)
	if err != nil {
		return ListExecutions401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}

	p := request.Params
	limit := defaultExecutionPage
	if p.Limit != nil {
		if *p.Limit < 1 || *p.Limit > maxExecutionPage {
			return ListExecutions422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "limit must be between 1 and 100")}, nil
		}
		limit = *p.Limit
	}

	userFilter := db.UUID{}
	if p.UserId != nil && *p.UserId != "" {
		if *p.UserId == "me" {
			userFilter = callerID
		} else {
			uid, err := uuidFromString(*p.UserId)
			if err != nil {
				return ListExecutions422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "invalid user_id")}, nil
			}
			userFilter = uid
		}
	}

	params := db.ListExecutionHistoryParams{
		WorkspaceID: workspaceIDFromRequest(request.Id),
		UserID:      userFilter,
		Q:           p.Q,
	}
	if p.Status != nil {
		status := string(*p.Status)
		params.Status = &status
	}
	if p.Class != nil {
		class := string(*p.Class)
		switch class {
		case "interactive", "heavy", "background":
		default:
			return ListExecutions422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "unknown workload class")}, nil
		}
		params.QueueClass = &class
	}
	if p.From != nil {
		params.FromTime = db.Timestamptz{Time: *p.From, Valid: true}
	}
	if p.To != nil {
		params.ToTime = db.Timestamptz{Time: *p.To, Valid: true}
	}
	if p.CatalogId != nil {
		params.CatalogID = db.UUID{Bytes: *p.CatalogId, Valid: true}
	}
	if p.EngineId != nil {
		params.EngineID = db.UUID{Bytes: *p.EngineId, Valid: true}
	}
	if p.TableId != nil {
		table, err := h.queries.GetGrantedMetadataTable(ctx, db.GetGrantedMetadataTableParams{
			WorkspaceID: params.WorkspaceID, TableID: db.UUID{Bytes: *p.TableId, Valid: true},
		})
		if errors.Is(err, db.ErrNoRows) {
			return ListExecutions404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "table not found"}}, nil
		}
		if err != nil {
			return nil, err
		}
		// A statement reference keeps the last level of the namespace.
		last := ""
		if n := len(table.Namespace); n > 0 {
			last = table.Namespace[n-1]
		}
		params.Table = &db.HistoryTable{CatalogID: table.CatalogID, Namespace: last, Name: table.Name}
	}
	if p.Cursor != nil && *p.Cursor != "" {
		at, id, ok := decodeHistoryCursor(*p.Cursor)
		if !ok {
			return ListExecutions422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "invalid cursor")}, nil
		}
		params.CursorAt = db.Timestamptz{Time: at, Valid: true}
		params.CursorID = id
	}

	// Visibility (#36): the workspace owner and global admins see every
	// execution; everyone else sees only their own.
	page, err := h.executions.History(ctx, executions.Viewer{UserID: callerID, Admin: auth.RoleFromContext(ctx) == "admin"}, params, limit)
	if err != nil {
		return nil, err
	}
	out := ListExecutions200JSONResponse{Data: make([]Execution, 0, len(page.Rows))}
	if page.More {
		last := page.Rows[len(page.Rows)-1]
		cursor := encodeHistoryCursor(last.StartedAt.Time, last.ID)
		out.NextCursor = &cursor
	}
	for _, row := range page.Rows {
		item := historyRowToPublic(row)
		// The history list is a person's route, so the row's user decides.
		item.AllowedActions = executionActions(h.canReadResults(ctx, db.QueryExecution{UserID: row.UserID}))
		out.Data = append(out.Data, item)
	}
	return out, nil
}

func encodeHistoryCursor(at time.Time, id db.UUID) string {
	return base64.RawURLEncoding.EncodeToString(
		[]byte(at.UTC().Format(time.RFC3339Nano) + "|" + uuid.UUID(id.Bytes).String()),
	)
}

func decodeHistoryCursor(cursor string) (time.Time, db.UUID, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, db.UUID{}, false
	}
	ts, idStr, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, db.UUID{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, db.UUID{}, false
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return time.Time{}, db.UUID{}, false
	}
	return at, db.UUID{Bytes: [16]byte(id), Valid: true}, true
}

// historyRowToPublic maps one joined history row, including the runner.
func historyRowToPublic(row db.ListExecutionHistoryRow) Execution {
	uid := openapi_types.UUID(row.UserID.Bytes)
	name := row.UserName
	sql := row.Sql
	origin := row.Origin
	exec := Execution{
		Id:          openapi_types.UUID(row.ID.Bytes),
		WorkspaceId: openapi_types.UUID(row.WorkspaceID.Bytes),
		UserId:      &uid,
		UserName:    &name,
		Status:      ExecutionStatus(row.Status),
		Origin:      &origin,
		Sql:         sql,
		Target:      executionTargetFrom(row.TargetSnapshot, row.EngineID, row.TargetBindingID, row.TargetCatalogID),
	}
	if row.SavedQueryID.Valid {
		sqid := openapi_types.UUID(row.SavedQueryID.Bytes)
		exec.SavedQueryId = &sqid
	}
	if row.EngineQueryID != nil {
		exec.EngineQueryId = row.EngineQueryID
	}
	if row.RowsReturned != nil {
		rows := int(*row.RowsReturned)
		exec.RowsReturned = &rows
	}
	if row.DurationMs != nil {
		duration := int(*row.DurationMs)
		exec.DurationMs = &duration
	}
	if row.StartedAt.Valid {
		started := row.StartedAt.Time
		exec.StartedAt = &started
	}
	if row.FinishedAt.Valid {
		finished := row.FinishedAt.Time
		exec.FinishedAt = &finished
	}
	if row.QueueClass != nil {
		queue := ExecutionQueue{
			Class:  ExecutionQueueClass(*row.QueueClass),
			Reason: row.QueueReason,
		}
		if row.QueueWaitMs != nil {
			queue.WaitMs = int(*row.QueueWaitMs)
		}
		switch {
		case row.QueuedAt.Valid:
			queue.QueuedAt = row.QueuedAt.Time
		case row.StartedAt.Valid:
			queue.QueuedAt = row.StartedAt.Time
		}
		if row.AdmittedAt.Valid {
			admitted := row.AdmittedAt.Time
			queue.AdmittedAt = &admitted
		}
		exec.Queue = &queue
	}
	return exec
}

func (h *QueryHandlers) RunQuery(ctx context.Context, request RunQueryRequestObject) (RunQueryResponseObject, error) {
	ev := audit.Event{Action: audit.ExecutionCreate, ResourceType: "execution", WorkspaceID: request.Id.String()}
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		h.audited(ctx, ev.Denied(audit.ReasonNotFound))
		return RunQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	userID := auth.UserIDFromContext(ctx)
	uid, err := uuidFromString(userID)
	if err != nil {
		return nil, err
	}

	var wsID db.UUID
	wsID.Bytes = request.Id
	wsID.Valid = true

	workspace, err := h.access.Workspace(ctx, wsID)
	if err != nil {
		return RunQuery422JSONResponse{
			UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{
				Code:    ErrorCodeValidationError,
				Message: "workspace not found",
			},
		}, nil
	}

	// #111: rerun copies the original statements on the server, never re-splits
	// SQL. The target defaults to the original one unless the request names one.
	var rerunOf db.UUID
	var rerunFromPosition int32
	if request.Body.Rerun != nil {
		originalID := db.UUID{Bytes: request.Body.Rerun.ExecutionId, Valid: true}
		original, err := h.executions.Get(ctx, workspaceIDFromRequest(request.Id), originalID)
		if errors.Is(err, executions.ErrNotFound) {
			h.audited(ctx, ev.Failed(audit.ReasonNotFound))
			return RunQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "execution not found"}}, nil
		}
		if err != nil {
			return nil, err
		}
		if original.UserID.Bytes != uid.Bytes && (!workspace.OwnerUserID.Valid || workspace.OwnerUserID.Bytes != uid.Bytes) {
			h.audited(ctx, ev.Failed(audit.ReasonForbidden))
			return RunQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "execution not found"}}, nil
		}
		rerunOf = original.ID
		rerunFromPosition = int32(request.Body.Rerun.FromPosition)
		request.Body.Sql = original.Sql
		if request.Body.Target == nil && original.TargetBindingID.Valid {
			binding := openapi_types.UUID(original.TargetBindingID.Bytes)
			request.Body.Target = &TargetRequest{BindingId: &binding, Schema: original.TargetSchema}
		}
	}

	target, err := h.ResolveTarget(ctx, workspace, request.Body.Target)
	if te, ok := asTargetError(err); ok {
		if te.notFound {
			h.audited(ctx, ev.Denied(audit.ReasonNotFound))
			return RunQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: te.message}}, nil
		}
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return RunQuery422JSONResponse{UnprocessableEntityJSONResponse: te.unprocessable()}, nil
	}
	if err != nil {
		return nil, err
	}
	// An agent follows its owner's workspace role, like a person (#653): a
	// viewer agent's session is read-only, enforced by the engine (an engine
	// that cannot is refused when the session opens, queryengine.CodeReadOnly,
	// unless its credentials are asserted read-only); an editor or admin
	// agent may write, and the catalog manager decides what (ADR 0015).
	principal, _ := authz.PrincipalFromContext(ctx)
	agentID := db.UUID{}
	origin := workload.OriginEditor
	if principal.IsAgent() {
		// The policy applies to the resolved target, not to the ids the
		// agent sent: a binding brings its own catalog and engine.
		if !agentScopeAllows(ctx, idString(target.CatalogID), idString(target.EngineID)) {
			h.audited(ctx, ev.Denied(audit.ReasonForbidden))
			return RunQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "target not allowed by the agent policy"}}, nil
		}
		if !agentpolicy.RunsAgents(target.EngineKind) {
			h.audited(ctx, ev.Denied(audit.ReasonForbidden))
			return RunQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeNotSupported, "agents cannot run queries on this engine")}, nil
		}
		role, err := h.authz().WorkspaceRole(ctx, principal, workspace.ID)
		if err != nil {
			return nil, err
		}
		// The built-in assistant stays read-only whatever its owner's role.
		agent, err := h.workbenchReader().GetAgentByID(ctx, principal.AgentID)
		if err != nil {
			return nil, err
		}
		target.ReadOnly = role < authz.WorkspaceEditor || agent.Kind != "external"
		agentID = principal.AgentID
		origin = workload.OriginAgent
	}
	// A target runs where an adapter for its engine kind exists; direct
	// engines get theirs in #81-#83.
	if !h.kinds.HasKind(target.EngineKind) {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return RunQuery422JSONResponse{UnprocessableEntityJSONResponse: (&targetError{
			code:    ErrorCodeEngineUnsupported,
			message: "queries on " + target.EngineKind + " engines are not available yet",
		}).unprocessable()}, nil
	}
	// The parameters of the SQL become typed literals for the target's dialect
	// (#1216). A re-run copies statements that already hold theirs.
	sql := request.Body.Sql
	if request.Body.Rerun == nil {
		bound, invalid, err := h.bindRunParameters(target.EngineKind, sql, request.Body.Parameters)
		if err != nil {
			return nil, err
		}
		if invalid != nil {
			h.audited(ctx, ev.Failed(audit.ReasonValidation))
			return RunQuery422JSONResponse{UnprocessableEntityJSONResponse: *invalid}, nil
		}
		sql = bound
	}
	var savedQueryID db.UUID
	if request.Body.SavedQueryId != nil {
		savedQueryID.Bytes = *request.Body.SavedQueryId
		savedQueryID.Valid = true
		// A saved query from another workspace, or from a space the caller
		// cannot see, must not be attached to an execution (it would leak its
		// id into this workspace's history).
		saved, err := h.saved.Get(ctx, workspaceIDFromRequest(request.Id), savedQueryID)
		if errors.Is(err, savedqueries.ErrNotFound) {
			h.audited(ctx, ev.Failed(audit.ReasonNotFound))
			return RunQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "saved query not found"}}, nil
		}
		if err != nil {
			return nil, err
		}
		if _, se, err := h.requireSpace(ctx, workspaceIDFromRequest(request.Id), saved.SpaceID, authz.SpaceViewer); err != nil {
			if errors.Is(err, authz.ErrUnauthenticated) {
				return RunQuery401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
			}
			return nil, err
		} else if se != nil {
			h.audited(ctx, ev.Failed(audit.ReasonForbidden))
			return RunQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "saved query not found"}}, nil
		}
	}

	// Per-user Trino identity: user SQL reaches Trino as the Baleia user, never
	// as the admin or service identity.
	trinoUser, err := h.trinoIdentityFor(ctx, uid)
	if err != nil {
		return nil, err
	}
	execution, err := h.executions.Start(ctx, executions.Run{
		WorkspaceID:  workspaceIDFromRequest(request.Id),
		UserID:       uid,
		SavedQueryID: savedQueryID,
		SQL:          sql,
		Target:       target,
		Identity:     queryengine.Identity{UserID: trinoUser, AgentID: idString(agentID), Principal: idString(uid)},
		AgentID:      agentID,
		// Correlates the row, the workflow and the activity logs with the
		// request log line.
		RequestID:          middleware.GetReqID(ctx),
		RerunOf:            rerunOf,
		RerunFromPosition:  rerunFromPosition,
		Origin:             origin,
		Role:               principal.Role,
		TeamID:             workspace.OwnerTeamID,
		AgentMaxConcurrent: agentMaxConcurrent(ctx),
	})
	if err != nil {
		return nil, err
	}

	// The target, never the SQL text.
	ev = withID(ev, execution.ID)
	ev.Changes = map[string]audit.Change{"target": {To: map[string]any{
		"catalog": target.CatalogName, "engine": target.EngineName, "engine_kind": target.EngineKind, "schema": target.Schema, "read_only": target.ReadOnly,
	}}}
	h.audited(ctx, ev.Allowed())
	return RunQuery202JSONResponse(h.executionToPublic(ctx, execution)), nil
}

func (h *QueryHandlers) GetExecution(ctx context.Context, request GetExecutionRequestObject) (GetExecutionResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return GetExecution401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	var executionID db.UUID
	executionID.Bytes = request.ExecutionId
	executionID.Valid = true

	execution, err := h.executions.Get(ctx, workspaceIDFromRequest(request.Id), executionID)
	if errors.Is(err, executions.ErrNotFound) {
		return GetExecution404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "execution not found"}}, nil
	}
	if err != nil {
		return nil, err
	}
	if !h.canSeeExecution(ctx, workspaceIDFromRequest(request.Id), execution) {
		return GetExecution404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "execution not found"}}, nil
	}

	out := h.executionToPublic(ctx, execution)
	if out.SessionEnd, err = h.sessionEnd(ctx, execution); err != nil {
		return nil, err
	}
	return GetExecution200JSONResponse(out), nil
}

// canReadResults enforces who may read the rows and the engine error text of
// an execution the caller already sees: only who ran it.
func (h *core) canReadResults(ctx context.Context, exec db.QueryExecution) bool {
	p, err := authz.PrincipalFromContext(ctx)
	return err == nil && resultaccess.Runner(p, exec)
}

// resultPolicies compares the data policy effect recorded with stored rows
// with today's.
func (h *core) resultPolicies() resultaccess.Policies {
	p := resultaccess.Policies{Enabled: h.settings.DataPolicy.Enabled && !h.settings.DataPolicy.External, Engines: h.queries}
	if h.store != nil {
		p.Revisions = repo.NewDataPolicies(h.store)
	}
	return p
}

// resultsCurrent reports whether the stored rows of statement may still be
// read: resultaccess.ErrPolicyChanged when the data policies no longer filter
// its runner as they did, another error when that cannot be told. A nil
// statement recorded nothing.
func (h *core) resultsCurrent(ctx context.Context, exec db.QueryExecution, statement *db.QueryStatement) error {
	return h.resultPolicies().Check(ctx, exec, resultaccess.RecordedBy(statement), func(ctx context.Context) (string, error) {
		return h.trinoIdentityFor(ctx, exec.UserID)
	})
}

// executionResultsCurrent is resultsCurrent for the rows the execution itself
// points at: those of its last statement that returned any.
func (h *core) executionResultsCurrent(ctx context.Context, exec db.QueryExecution) error {
	if !h.settings.DataPolicy.Enabled || h.settings.DataPolicy.External {
		return nil
	}
	statements, err := h.queries.ListQueryStatementsByWorkspace(ctx, db.ListQueryStatementsByWorkspaceParams{ExecutionID: exec.ID, WorkspaceID: exec.WorkspaceID})
	if err != nil {
		return err
	}
	var statement *db.QueryStatement
	if exec.ResultKey != nil {
		statement = resultaccess.StatementOf(statements, *exec.ResultKey)
	}
	return h.resultsCurrent(ctx, exec, statement)
}

// executionToPublic is the execution with what the caller may do with it.
func (h *core) executionToPublic(ctx context.Context, exec db.QueryExecution) Execution {
	out := dbExecutionToPublic(exec)
	out.AllowedActions = executionActions(h.canReadResults(ctx, exec))
	return out
}

// executionActions lists the allowed actions of an execution: empty, not
// absent, when the caller may not read its rows.
func executionActions(readResults bool) *[]ExecutionAllowedAction {
	actions := []ExecutionAllowedAction{}
	if readResults {
		actions = append(actions, ExecutionAllowedActionReadResults)
	}
	return &actions
}

// agentOwnsExecution enforces that an agent sees only the executions it
// created (#58). A human principal is unaffected.
func agentOwnsExecution(ctx context.Context, exec db.QueryExecution) bool {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil || !p.IsAgent() {
		return true
	}
	return exec.AgentID.Valid && exec.AgentID.Bytes == p.AgentID.Bytes
}

// canSeeExecution enforces who may read an execution: an agent only its own
// (#58); a human the workspace owner's/admin's or their own, mirroring
// executions.History (#611).
func (h *QueryHandlers) canSeeExecution(ctx context.Context, ws db.UUID, exec db.QueryExecution) bool {
	if !agentOwnsExecution(ctx, exec) {
		return false
	}
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return false
	}
	if p.IsAgent() {
		return true
	}
	ok, err := h.executions.Visible(ctx, executions.Viewer{UserID: p.UserID, Admin: p.IsAdmin()}, ws, exec)
	return err == nil && ok
}

func (h *QueryHandlers) CancelExecution(ctx context.Context, request CancelExecutionRequestObject) (CancelExecutionResponseObject, error) {
	ev := audit.Event{Action: audit.ExecutionCancel, ResourceType: "execution", ResourceID: uuid.UUID(request.ExecutionId).String(), WorkspaceID: request.Id.String()}
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		h.audited(ctx, ev.Denied(audit.ReasonNotFound))
		return CancelExecution401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	var executionID db.UUID
	executionID.Bytes = request.ExecutionId
	executionID.Valid = true
	wsID := workspaceIDFromRequest(request.Id)

	// The workspace owner/admin or the user who ran it may cancel (#611); an
	// agent may cancel only the executions it created (#58).
	exec, err := h.executions.Get(ctx, wsID, executionID)
	if err != nil && !errors.Is(err, executions.ErrNotFound) {
		return nil, err
	}
	if err != nil || !h.canSeeExecution(ctx, wsID, exec) {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return CancelExecution404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "execution not found"}}, nil
	}

	// Only a running execution is cancelled; a completion racing this call
	// is never overwritten (#58).
	execution, cancelled, err := h.executions.Cancel(ctx, wsID, executionID)
	if err != nil {
		if errors.Is(err, executions.ErrNotFound) {
			h.audited(ctx, ev.Failed(audit.ReasonNotFound))
			return CancelExecution404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "execution not found"}}, nil
		}
		return nil, err
	}
	if !cancelled {
		// Already finished: nothing was cancelled.
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return CancelExecution200JSONResponse(h.executionToPublic(ctx, execution)), nil
	}
	h.audited(ctx, ev.Allowed())
	return CancelExecution200JSONResponse(h.executionToPublic(ctx, execution)), nil
}

func (h *QueryHandlers) ListStatements(ctx context.Context, request ListStatementsRequestObject) (ListStatementsResponseObject, error) {
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		return ListStatements401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	var executionID db.UUID
	executionID.Bytes = request.ExecutionId
	executionID.Valid = true
	wsID := workspaceIDFromRequest(request.Id)

	// A foreign or absent execution is a 404, never an empty 200 that would
	// hide a cross-workspace id. A member who may not see the execution gets
	// the same 404 (#611).
	exec, err := h.executions.Get(ctx, wsID, executionID)
	if err != nil {
		if errors.Is(err, executions.ErrNotFound) {
			return ListStatements404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "execution not found"}}, nil
		}
		return nil, err
	}
	if !h.canSeeExecution(ctx, wsID, exec) {
		return ListStatements404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "execution not found"}}, nil
	}
	statements, err := h.executions.Statements(ctx, wsID, executionID)
	if errors.Is(err, executions.ErrNotFound) {
		return ListStatements404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "execution not found"}}, nil
	}
	if err != nil {
		return nil, err
	}

	// The engine's error text can quote data values: the code is enough for
	// someone who did not run the query.
	runner := h.canReadResults(ctx, exec)
	result := make([]QueryStatement, 0, len(statements))
	for _, s := range statements {
		st := dbStatementToPublic(s)
		if !runner {
			st.ErrorMessage = nil
		}
		result = append(result, st)
	}

	return ListStatements200JSONResponse(result), nil
}

func (h *QueryHandlers) GetResults(ctx context.Context, request GetResultsRequestObject) (GetResultsResponseObject, error) {
	ev := audit.Event{Action: audit.ResultsDownload, ResourceType: "execution", ResourceID: uuid.UUID(request.ExecutionId).String(), WorkspaceID: request.Id.String()}
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		h.audited(ctx, ev.Denied(audit.ReasonNotFound))
		return GetResults401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	var executionID db.UUID
	executionID.Bytes = request.ExecutionId
	executionID.Valid = true

	notFound := func(message string) GetResultsResponseObject {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return GetResults404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: message}}
	}
	execution, err := h.executions.Get(ctx, workspaceIDFromRequest(request.Id), executionID)
	if errors.Is(err, executions.ErrNotFound) {
		return notFound("execution not found"), nil
	}
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}
	if !h.canSeeExecution(ctx, workspaceIDFromRequest(request.Id), execution) {
		return notFound("execution not found"), nil
	}
	if !h.canReadResults(ctx, execution) {
		h.audited(ctx, ev.Denied(audit.ReasonNotRunner))
		return GetResults403JSONResponse{ForbiddenJSONResponse: resultsRunnerOnly}, nil
	}

	if execution.Status != "finished" {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return GetResults409JSONResponse{
			Code:    ErrorCodeConflict,
			Message: "execution not yet completed",
		}, nil
	}

	if execution.ResultKey == nil || *execution.ResultKey == "" {
		return notFound("no results available"), nil
	}
	if err := h.executionResultsCurrent(ctx, execution); errors.Is(err, resultaccess.ErrPolicyChanged) {
		h.audited(ctx, ev.Denied(audit.ReasonPolicyChanged))
		return GetResults403JSONResponse{ForbiddenJSONResponse: resultsPolicyChanged}, nil
	} else if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}

	reader, err := h.results.Open(ctx, *execution.ResultKey)
	if errors.Is(err, storage.ErrNotFound) {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return GetResults404JSONResponse{NotFoundJSONResponse: resultsExpired}, nil
	}
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}
	h.audited(ctx, ev.Allowed())
	return arrowStreamResponse{logger: h.logger, reader: reader, contentType: storedResultContentType}, nil
}

// storedResultContentType is what the stored object holds once decrypted.
const storedResultContentType = "application/vnd.apache.arrow.file"

// resultsExpired answers for a result that was stored and is no longer kept.
var resultsExpired = NotFoundJSONResponse{Code: ErrorCodeResultsExpired, Message: resultsExpiredMessage}

const resultsExpiredMessage = "the stored result is no longer kept; run the query again"

// resultsRunnerOnly answers someone who sees an execution but did not run it.
var resultsRunnerOnly = ForbiddenJSONResponse{Code: ErrorCodeResultsRunnerOnly, Message: "only who ran the query can read its results"}

// resultsPolicyChanged answers the runner whose stored rows the data policies
// of today would not produce.
var resultsPolicyChanged = ForbiddenJSONResponse{Code: ErrorCodeResultsPolicyChanged, Message: resultsPolicyChangedMessage}

const resultsPolicyChangedMessage = "the data policies changed since this query ran; run it again"

type arrowStreamResponse struct {
	reader      io.ReadCloser
	contentType string
	// disposition is the Content-Disposition header for an export; empty for
	// the viewer's inline Arrow stream.
	disposition string
	// totalRows is the statement's full row count for a paged read; nil when the
	// whole result is streamed.
	totalRows *int64
	// logger takes the reason a response was cut short.
	logger *slog.Logger
}

func (r arrowStreamResponse) VisitGetResultsResponse(w http.ResponseWriter) error {
	return r.write(w)
}

func (r arrowStreamResponse) VisitGetStatementResultsResponse(w http.ResponseWriter) error {
	return r.write(w)
}

func (r arrowStreamResponse) write(w http.ResponseWriter) error {
	defer r.reader.Close()
	w.Header().Set("Content-Type", r.contentType)
	if r.disposition != "" {
		w.Header().Set("Content-Disposition", r.disposition)
	}
	if r.totalRows != nil {
		w.Header().Set("X-Total-Rows", strconv.FormatInt(*r.totalRows, 10))
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, r.reader); err != nil {
		// The 200 is sent and may be on the wire: only cutting the connection
		// tells the client that what it has is not the whole result. Returning
		// the error would end the response well, with an error body appended.
		if r.logger != nil {
			r.logger.Warn("result response aborted", "err", err)
		}
		panic(http.ErrAbortHandler)
	}
	return nil
}

// GetStatementResults streams a single statement's result set, scoped to the
// requesting workspace. Same auth and delivery model as GetResults.
func (h *QueryHandlers) GetStatementResults(ctx context.Context, request GetStatementResultsRequestObject) (GetStatementResultsResponseObject, error) {
	ev := audit.Event{Action: audit.ResultsDownload, ResourceType: "execution", ResourceID: uuid.UUID(request.ExecutionId).String(), WorkspaceID: request.Id.String()}
	if err := requireWorkspaceAccess(ctx, h.access, request.Id); err != nil {
		h.audited(ctx, ev.Denied(audit.ReasonNotFound))
		return GetStatementResults401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "workspace not found"}}, nil
	}

	var executionID db.UUID
	executionID.Bytes = request.ExecutionId
	executionID.Valid = true

	if request.Position < 0 || request.Position > math.MaxInt32 {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return GetStatementResults404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "statement not found"}}, nil
	}
	wsID := workspaceIDFromRequest(request.Id)
	exec, err := h.executions.Get(ctx, wsID, executionID)
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return GetStatementResults404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "statement not found"}}, nil
	}
	if !h.canSeeExecution(ctx, wsID, exec) {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return GetStatementResults404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "statement not found"}}, nil
	}
	if !h.canReadResults(ctx, exec) {
		h.audited(ctx, ev.Denied(audit.ReasonNotRunner))
		return GetStatementResults403JSONResponse{ForbiddenJSONResponse: resultsRunnerOnly}, nil
	}
	statement, err := h.executions.Statement(ctx, wsID, executionID, int32(request.Position))
	if errors.Is(err, executions.ErrNotFound) {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return GetStatementResults404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "statement not found"}}, nil
	}
	if err != nil {
		return nil, err
	}

	if statement.Status != "finished" {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return GetStatementResults409JSONResponse{
			Code:    ErrorCodeConflict,
			Message: "statement has no result yet",
		}, nil
	}
	resultIndex := 0
	if request.Params.ResultIndex != nil {
		resultIndex = *request.Params.ResultIndex
	}
	if resultIndex < 0 {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return GetStatementResults422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "result_index must be zero or greater")}, nil
	}
	format := exportArrow
	if request.Params.Format != nil {
		parsed, ok := parseExportFormat(*request.Params.Format)
		if !ok {
			h.audited(ctx, ev.Failed(audit.ReasonValidation))
			return GetStatementResults422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "format must be arrow, csv, tsv or jsonl")}, nil
		}
		format = parsed
	}

	offset, limit := 0, 0
	if request.Params.Offset != nil {
		offset = *request.Params.Offset
	}
	if request.Params.Limit != nil {
		limit = *request.Params.Limit
	}
	if offset < 0 || limit < 0 {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return GetStatementResults422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "offset and limit must be zero or greater")}, nil
	}

	rawView := ""
	if request.Params.View != nil {
		rawView = *request.Params.View
	}
	view, err := resultview.Parse(rawView)
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return GetStatementResults422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, err.Error())}, nil
	}

	resultKey := resultKeyFor(statement.ResultSets, statement.ResultKey, resultIndex)
	if resultKey == "" {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return GetStatementResults404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "statement produced no result set"}}, nil
	}

	// Before the view cache and storage: every read is checked.
	if err := h.resultsCurrent(ctx, exec, &statement); errors.Is(err, resultaccess.ErrPolicyChanged) {
		h.audited(ctx, ev.Denied(audit.ReasonPolicyChanged))
		return GetStatementResults403JSONResponse{ForbiddenJSONResponse: resultsPolicyChanged}, nil
	} else if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}

	disposition := fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("%s-%d.%s", request.ExecutionId, request.Position, format.extension()))

	if !view.Empty() {
		return h.viewedResults(ctx, ev, resultKey, view, format, offset, limit, disposition)
	}

	// Paged read of the stored Arrow object: seek to the covering batches and
	// re-emit only the requested rows, so the client never downloads the whole
	// result (#238). The full row count travels in X-Total-Rows.
	if format == exportArrow && limit > 0 {
		page, err := h.pageOf(ctx, resultKey, int64(offset), int64(limit))
		if err != nil {
			return h.resultReadFailed(ctx, ev, err)
		}
		totalRows := int64(0)
		if statement.RowsReturned != nil {
			totalRows = *statement.RowsReturned
		}
		h.audited(ctx, ev.Allowed())
		return arrowStreamResponse{
			logger:      h.logger,
			reader:      io.NopCloser(bytes.NewReader(page)),
			contentType: "application/vnd.apache.arrow.stream",
			disposition: disposition,
			totalRows:   &totalRows,
		}, nil
	}

	reader, err := h.results.Open(ctx, resultKey)
	if err != nil {
		return h.resultReadFailed(ctx, ev, err)
	}
	contentType := format.contentType()
	if format == exportArrow {
		contentType = storedResultContentType
	}

	h.audited(ctx, ev.Allowed())
	if format == exportArrow {
		return arrowStreamResponse{logger: h.logger, reader: reader, contentType: contentType, disposition: disposition}, nil
	}

	// Convert as the object streams out of storage; the pipe keeps memory
	// bounded by one record batch.
	pr, pw := io.Pipe()
	go func() {
		defer reader.Close()
		pw.CloseWithError(convertResult(pw, reader, format))
	}()
	return arrowStreamResponse{logger: h.logger, reader: pr, contentType: contentType, disposition: disposition}, nil
}

// resultViewChunk is how many rows of a view are read and written at a time.
// Each chunk reads again every record batch it touches, so it is large: an
// export of a sorted view of a million rows reads the result a few times, not
// dozens.
const resultViewChunk = 250000

// viewedResults answers a read of a stored result sorted, filtered and searched
// by view (#1203). The whole stored object is read once to find the rows, kept
// for the next page; the rows are then taken from it in the view's order, paged
// or streamed whole for an export.
func (h *QueryHandlers) viewedResults(ctx context.Context, ev audit.Event, key string, spec resultview.Spec, format exportFormat, offset, limit int, disposition string) (GetStatementResultsResponseObject, error) {
	view, err := h.resultViews.Get(ctx, key+"\x00"+spec.Key(), func(ctx context.Context) (*resultview.View, error) {
		ra, err := h.results.OpenReaderAt(ctx, key)
		if err != nil {
			return nil, err
		}
		return resultview.Compute(ctx, ra, spec)
	})
	var bad *resultview.SpecError
	switch {
	case errors.As(err, &bad):
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return GetStatementResults422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, bad.Message)}, nil
	case errors.Is(err, arrowipc.ErrNotFile):
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return GetStatementResults422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "this result was stored in an older format and cannot be sorted or filtered; run the query again")}, nil
	case err != nil:
		return h.resultReadFailed(ctx, ev, err)
	}
	totalRows := int64(len(view.Rows))

	if format == exportArrow && limit > 0 {
		ra, err := h.results.OpenReaderAt(ctx, key)
		if err != nil {
			return h.resultReadFailed(ctx, ev, err)
		}
		var page bytes.Buffer
		if err := arrowipc.TakeRows(&page, ra, view.Positions(offset, limit), resultViewChunk); err != nil {
			return h.resultReadFailed(ctx, ev, err)
		}
		h.audited(ctx, ev.Allowed())
		return arrowStreamResponse{
			logger:      h.logger,
			reader:      io.NopCloser(&page),
			contentType: "application/vnd.apache.arrow.stream",
			disposition: disposition,
			totalRows:   &totalRows,
		}, nil
	}

	ra, err := h.results.OpenReaderAt(ctx, key)
	if err != nil {
		return h.resultReadFailed(ctx, ev, err)
	}
	h.audited(ctx, ev.Allowed())
	rows := view.Positions(0, 0)
	pr, pw := io.Pipe()
	if format == exportArrow {
		go func() { pw.CloseWithError(arrowipc.TakeRows(pw, ra, rows, resultViewChunk)) }()
		return arrowStreamResponse{logger: h.logger, reader: pr, contentType: format.contentType(), disposition: disposition, totalRows: &totalRows}, nil
	}
	// Convert the view as it is read, as a stored result is.
	arrowRead, arrowWrite := io.Pipe()
	go func() { arrowWrite.CloseWithError(arrowipc.TakeRows(arrowWrite, ra, rows, resultViewChunk)) }()
	go func() {
		err := convertResult(pw, arrowRead, format)
		_ = arrowRead.CloseWithError(err)
		pw.CloseWithError(err)
	}()
	return arrowStreamResponse{logger: h.logger, reader: pr, contentType: format.contentType(), disposition: disposition}, nil
}

// resultReadFailed answers a failed read of a stored result. An object that is
// gone (retention, a lifecycle rule) is a 404 that no retry can change; any
// other storage failure stays an error, so a transient one can be retried.
func (h *QueryHandlers) resultReadFailed(ctx context.Context, ev audit.Event, err error) (GetStatementResultsResponseObject, error) {
	if !errors.Is(err, storage.ErrNotFound) {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}
	h.audited(ctx, ev.Failed(audit.ReasonNotFound))
	return GetStatementResults404JSONResponse{NotFoundJSONResponse: resultsExpired}, nil
}

// pageOf returns rows [offset, offset+limit) of a stored result. Results are
// Arrow files (seek by footer, no full download); only the oldest, stored as
// plain streams, are decoded from the start and sliced.
func (h *QueryHandlers) pageOf(ctx context.Context, key string, offset, limit int64) ([]byte, error) {
	ra, err := h.results.OpenReaderAt(ctx, key)
	if err != nil {
		return nil, err
	}
	file, err := arrowipc.IsFile(ra)
	if err != nil {
		return nil, err
	}
	if file {
		return arrowipc.SliceRows(ra, offset, limit)
	}
	data, err := io.ReadAll(io.NewSectionReader(ra, 0, ra.Size()))
	if err != nil {
		return nil, err
	}
	return arrowipc.SliceStream(data, offset, limit)
}

// IssueWsTicket mints a single-use WebSocket ticket (#26) so the client never
// puts the JWT in a URL.
func (h *QueryHandlers) IssueWsTicket(ctx context.Context, request IssueWsTicketRequestObject) (IssueWsTicketResponseObject, error) {
	userID := auth.UserIDFromContext(ctx)
	if userID == "" {
		return IssueWsTicket401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "not authenticated"}}, nil
	}
	executionID := ""
	if request.Body != nil && request.Body.ExecutionId != nil {
		executionID = request.Body.ExecutionId.String()
	}
	ticket, expiresAt := h.wsTicketStore().Issue(userID, executionID)
	return IssueWsTicket201JSONResponse{Ticket: ticket, ExpiresAt: expiresAt}, nil
}

func (h *QueryHandlers) StreamExecution(ctx context.Context, request StreamExecutionRequestObject) (StreamExecutionResponseObject, error) {
	return StreamExecution401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "websocket not yet implemented"}}, nil
}

// ── helpers ───────────────────────────────────────────────────────────────────

// trinoIdentityFor maps a Baleia user to the Trino identity used for their
// queries, according to BALEIA_TRINO_USER_IDENTITY ("uuid" default: u_<uuid>,
// "email": the user's e-mail). Never an admin or service identity.
func (h *core) trinoIdentityFor(ctx context.Context, uid db.UUID) (string, error) {
	return h.access.TrinoIdentity(ctx, h.settings.Execution.TrinoUserIdentity, uid)
}

// savedQueryTarget validates the optional target of a saved query: the binding
// must be a target of the workspace (its catalog granted, #16).
// savedQueryTargetFunc resolves a saved query's target for the service; a
// target error comes back as a *targetError.
func (h *QueryHandlers) savedQueryTargetFunc(ws db.UUID, t *SavedQueryTarget) savedqueries.Target {
	return func(ctx context.Context) (db.UUID, *string, error) {
		bindingID, schema, te := h.savedQueryTarget(ctx, ws, t)
		if te != nil {
			return db.UUID{}, nil, te
		}
		return bindingID, schema, nil
	}
}

// savedQueryTargetCode is the 422 code and message of a target error.
func savedQueryTargetCode(te *targetError) (ErrorCode, string) {
	if te.code != "" {
		return te.code, te.message
	}
	return ErrorCodeTargetNotGranted, "the target's catalog is not granted to this workspace"
}

func (h *QueryHandlers) savedQueryTarget(ctx context.Context, ws db.UUID, t *SavedQueryTarget) (db.UUID, *string, *targetError) {
	if t == nil || t.BindingId == nil {
		return db.UUID{}, nil, nil
	}
	workspace, err := h.access.Workspace(ctx, ws)
	if err != nil {
		return db.UUID{}, nil, &targetError{code: ErrorCodeWorkspaceNotFound, message: "workspace not found"}
	}
	target, err := h.ResolveTarget(ctx, workspace, &TargetRequest{BindingId: t.BindingId, Schema: t.Schema})
	if err != nil {
		if te, ok := asTargetError(err); ok {
			if te.notFound {
				return db.UUID{}, nil, &targetError{code: ErrorCodeTargetNotGranted, message: "the target's catalog is not granted to this workspace"}
			}
			return db.UUID{}, nil, te
		}
		return db.UUID{}, nil, &targetError{code: ErrorCodeInternal, message: err.Error()}
	}
	return target.BindingID, t.Schema, nil
}

func dbFolderToPublic(f db.QueryFolder) QueryFolder {
	qf := QueryFolder{
		Id:          openapi_types.UUID(f.ID.Bytes),
		WorkspaceId: openapi_types.UUID(f.WorkspaceID.Bytes),
		SpaceId:     openapi_types.UUID(f.SpaceID.Bytes),
		Slug:        f.Slug,
		Name:        f.Name,
		CreatedAt:   pgTimestampToTime(f.CreatedAt),
	}
	if f.ParentID.Valid {
		pid := openapi_types.UUID(f.ParentID.Bytes)
		qf.ParentId = &pid
	}
	return qf
}

func dbSavedQueryToPublic(q db.SavedQuery, version int32) SavedQuery {
	sq := SavedQuery{
		Id:          openapi_types.UUID(q.ID.Bytes),
		WorkspaceId: openapi_types.UUID(q.WorkspaceID.Bytes),
		SpaceId:     openapi_types.UUID(q.SpaceID.Bytes),
		Slug:        q.Slug,
		CreatedBy:   openapi_types.UUID(q.CreatedBy.Bytes),
		Name:        q.Name,
		Sql:         q.Sql,
		Parameters:  ptr(publicParameters(q.Parameters)),
		Version:     int(version),
		CreatedAt:   pgTimestampToTime(q.CreatedAt),
		UpdatedAt:   timePtr(q.UpdatedAt),
	}
	if q.FolderID.Valid {
		fid := openapi_types.UUID(q.FolderID.Bytes)
		sq.FolderId = &fid
	}
	if q.UpdatedBy.Valid {
		by := openapi_types.UUID(q.UpdatedBy.Bytes)
		sq.UpdatedBy = &by
	}
	if q.TargetBindingID.Valid || q.TargetSchema != nil {
		sq.Target = &SavedQueryTarget{Schema: q.TargetSchema}
		if q.TargetBindingID.Valid {
			bid := openapi_types.UUID(q.TargetBindingID.Bytes)
			sq.Target.BindingId = &bid
		}
	}
	return sq
}

// savedQueryVersion returns the latest content version, or 0 when none.
func (h *core) savedQueryVersion(ctx context.Context, ws, id db.UUID) int32 {
	return h.history.Latest(ctx, ws, content.EntitySavedQuery, id)
}

// versionConflictResponse maps content.ErrVersionConflict to the 409 body with
// the current version and who wrote it.
func (h *core) versionConflictResponse(ctx context.Context, err error) (ConflictJSONResponse, bool) {
	var vc *content.VersionConflict
	if !errors.As(err, &vc) {
		return ConflictJSONResponse{}, false
	}
	params := map[string]any{
		"current_version": vc.Current,
		"updated_at":      vc.UpdatedAt,
	}
	if vc.UpdatedBy.Valid {
		by := map[string]any{"id": uuidStr(vc.UpdatedBy)}
		if name := h.access.UserName(ctx, vc.UpdatedBy); name != "" {
			by["name"] = name
		}
		params["updated_by"] = by
	}
	return ConflictJSONResponse{
		Code:    ErrorCodeVersionConflict,
		Message: "the content changed since you loaded it",
		Params:  &params,
	}, true
}

func dbExecutionToPublic(e db.QueryExecution) Execution {
	id := openapi_types.UUID(e.ID.Bytes)
	workspaceID := openapi_types.UUID(e.WorkspaceID.Bytes)
	status := ExecutionStatus(e.Status)

	origin := e.Origin
	exec := Execution{
		Id:          id,
		WorkspaceId: workspaceID,
		Status:      status,
		Origin:      &origin,
		Sql:         e.Sql,
	}
	if e.SavedQueryID.Valid {
		sqid := openapi_types.UUID(e.SavedQueryID.Bytes)
		exec.SavedQueryId = &sqid
	}
	if e.EngineQueryID != nil {
		exec.EngineQueryId = e.EngineQueryID
	}
	if e.RowsReturned != nil {
		rows := int(*e.RowsReturned)
		exec.RowsReturned = &rows
	}
	if e.DurationMs != nil {
		dur := int(*e.DurationMs)
		exec.DurationMs = &dur
	}
	if e.StartedAt.Valid {
		started := e.StartedAt.Time
		exec.StartedAt = &started
	}
	if e.FinishedAt.Valid {
		finished := e.FinishedAt.Time
		exec.FinishedAt = &finished
	}
	if e.ErrorCode != nil {
		exec.ErrorCode = e.ErrorCode
	}
	if e.QueueClass != nil {
		queue := ExecutionQueue{
			Class:    ExecutionQueueClass(*e.QueueClass),
			Reason:   e.QueueReason,
			Position: 0,
			QueuedAt: e.QueuedAt.Time,
		}
		if e.AdmittedAt.Valid {
			admitted := e.AdmittedAt.Time
			queue.AdmittedAt = &admitted
		}
		switch {
		case e.QueueWaitMs != nil:
			queue.WaitMs = int(*e.QueueWaitMs)
		case e.QueuedAt.Valid:
			queue.WaitMs = int(time.Since(e.QueuedAt.Time).Milliseconds())
			if queue.WaitMs < 0 {
				queue.WaitMs = 0
			}
		}
		exec.Queue = &queue
	}
	exec.Target = executionTargetFrom(e.TargetSnapshot, e.EngineID, e.TargetBindingID, e.TargetCatalogID)
	if exec.Target != nil {
		exec.ReadOnly = exec.Target.ReadOnly
	}
	return exec
}

func executionTarget(e db.QueryExecution) *ExecutionTarget {
	return executionTargetFrom(e.TargetSnapshot, e.EngineID, e.TargetBindingID, e.TargetCatalogID)
}

// executionTargetFrom is the target an execution recorded when it started: the
// ids (null once the binding, catalog or engine is gone) and the snapshot.
func executionTargetFrom(snapshot []byte, engineID, bindingID, catalogID db.UUID) *ExecutionTarget {
	if len(snapshot) == 0 {
		return nil
	}
	var t ExecutionTarget
	if err := json.Unmarshal(snapshot, &t); err != nil {
		return nil
	}
	uuidOrNil := func(u db.UUID) *openapi_types.UUID {
		if !u.Valid {
			return nil
		}
		v := openapi_types.UUID(u.Bytes)
		return &v
	}
	t.EngineId, t.BindingId, t.CatalogId = uuidOrNil(engineID), uuidOrNil(bindingID), uuidOrNil(catalogID)
	return &t
}

func dbStatementToPublic(s db.QueryStatement) QueryStatement {
	id := openapi_types.UUID(s.ID.Bytes)
	execID := openapi_types.UUID(s.ExecutionID.Bytes)

	qs := QueryStatement{
		Id:          id,
		ExecutionId: execID,
		Position:    int(s.Position),
		Sql:         s.Sql,
		Status:      QueryStatementStatus(s.Status),
	}
	if s.EngineQueryID != nil {
		qs.EngineQueryId = s.EngineQueryID
	}
	var sets []struct {
		Bytes       int  `json:"bytes"`
		ResultIndex int  `json:"result_index"`
		Rows        int  `json:"rows"`
		Truncated   bool `json:"truncated"`
	}
	if len(s.ResultSets) > 0 && json.Unmarshal(s.ResultSets, &sets) == nil {
		qs.ResultSets = &sets
	}
	count := len(sets)
	qs.ResultCount = &count
	if s.StartedAt.Valid {
		started := s.StartedAt.Time
		qs.StartedAt = &started
	}
	if s.FinishedAt.Valid {
		finished := s.FinishedAt.Time
		qs.FinishedAt = &finished
	}
	if s.RowsReturned != nil {
		rows := int(*s.RowsReturned)
		qs.RowsReturned = &rows
	}
	if s.DurationMs != nil {
		dur := int(*s.DurationMs)
		qs.DurationMs = &dur
	}
	if s.ResultBytes != nil {
		sz := int(*s.ResultBytes)
		qs.ResultBytes = &sz
	}
	if s.Truncated {
		tr := true
		qs.Truncated = &tr
	}
	if s.ErrorMessage != nil {
		qs.ErrorMessage = s.ErrorMessage
	}
	qs.ErrorCode = s.ErrorCode
	if s.UpdateCount != nil {
		n := int(*s.UpdateCount)
		qs.UpdateCount = &n
	}
	if s.ErrorLine != nil && s.ErrorColumn != nil {
		line, column := int(*s.ErrorLine), int(*s.ErrorColumn)
		qs.ErrorLine, qs.ErrorColumn = &line, &column
	}
	return qs
}

// ── Helpers ─────────────────────────────────────────────────────────────────────

type savedQueryConflictJSONResponse struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func (r savedQueryConflictJSONResponse) VisitCreateSavedQueryResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	return json.NewEncoder(w).Encode(r)
}

func (r savedQueryConflictJSONResponse) VisitUpdateSavedQueryResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	return json.NewEncoder(w).Encode(r)
}

func savedQueryConflict(msg string) savedQueryConflictJSONResponse {
	return savedQueryConflictJSONResponse{Code: ErrorCodeConflict, Message: msg}
}

func savedQueryUpdateConflict(msg string) savedQueryConflictJSONResponse {
	return savedQueryConflictJSONResponse{Code: ErrorCodeConflict, Message: msg}
}

func isUniqueViolation(err error) bool {
	pgErr, ok := db.AsPGError(err)
	return ok && pgErr.Code == "23505"
}
