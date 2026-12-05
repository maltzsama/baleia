package api

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/lookup"
)

// LookupResources — GET /lookup/resources (#1257). An administrator finds the
// things the administration forms point at by name: a page of a search, or the
// names of ids already stored. Everyone else is refused: the forms it serves
// are the administrator's.
func (h *OpsHandlers) LookupResources(ctx context.Context, request LookupResourcesRequestObject) (LookupResourcesResponseObject, error) {
	if auth.RoleFromContext(ctx) != authz.RoleAdmin {
		return LookupResources403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only an administrator may look resources up by name"}}, nil
	}
	p := request.Params
	kind := lookup.Kind(p.Kind)

	var (
		rows []lookup.Row
		next string
		err  error
	)
	if p.Ids != nil && len(*p.Ids) > 0 {
		ids := make([]uuid.UUID, len(*p.Ids))
		for i, id := range *p.Ids {
			ids[i] = uuid.UUID(id)
		}
		rows, err = h.lookup.Resolve(ctx, kind, ids)
	} else {
		var page lookup.Page
		page, err = h.lookup.Search(ctx, kind, deref(p.Q), deref(p.Cursor), derefInt(p.Limit))
		rows, next = page.Items, page.NextCursor
	}
	var invalid *lookup.InvalidError
	switch {
	case errors.As(err, &invalid):
		return LookupResources422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, invalid.Msg)}, nil
	case err != nil:
		return nil, err
	}

	out := LookupPage{Data: make([]LookupItem, 0, len(rows))}
	for _, row := range rows {
		id, err := uuid.Parse(row.ID)
		if err != nil {
			return nil, err
		}
		item := LookupItem{Id: id, Name: row.Name}
		if row.Detail != "" {
			detail := row.Detail
			item.Detail = &detail
		}
		out.Data = append(out.Data, item)
	}
	if next != "" {
		out.NextCursor = &next
	}
	return LookupResources200JSONResponse(out), nil
}

// noLookup stands in where no store is wired: a lookup answers with an error.
type noLookup struct{}

func (noLookup) LookupRows(context.Context, lookup.Query) ([]lookup.Row, error) {
	return nil, lookup.ErrUnsupported
}
