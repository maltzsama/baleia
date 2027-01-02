package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// Reading what a publish or a rollback changes, and what a revision holds
// (#1263). Nothing here writes, and nothing here logs a policy's expression
// or subjects: they are in the response only.

// catalogNameOf is the name of a catalog, or nil when it no longer exists.
func (h *DataPolicyHandlers) catalogNameOf(ctx context.Context, id uuid.UUID) (*string, error) {
	cat, err := h.queries.GetCatalogByID(ctx, db.UUID{Bytes: id, Valid: true})
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	name := cat.Name
	return &name, nil
}

func publishedToPublic(p datapolicy.Published) DataPolicyPublished {
	out := DataPolicyPublished{
		Kind: DataPolicyKind(p.Kind), Schema: p.Schema, Table: p.Table, Name: p.Name,
		Subjects: subjectsToPublic(p.Subjects), Expression: p.Expression,
	}
	switch p.Kind {
	case datapolicy.KindRowFilter:
		mode := DataPolicyMode(p.Mode)
		out.Mode = &mode
	case datapolicy.KindColumnMask:
		column, priority := p.Column, p.Priority
		out.Column, out.Priority = &column, &priority
	case datapolicy.KindTagMask:
		priority, template := p.Priority, templateToPublic(p.Template)
		out.Priority, out.Template = &priority, &template
		if p.Tag != "" {
			tag := p.Tag
			out.Tag = &tag
		}
		switch p.Template {
		case datapolicy.MaskTemplateConstant:
			value := p.ConstantValue
			out.ConstantValue = &value
		case datapolicy.MaskTemplatePartial:
			keep := p.KeepCharacters
			out.KeepCharacters = &keep
			if p.KeepFrom != "" {
				from := DataPolicyKeepFrom(p.KeepFrom)
				out.KeepFrom = &from
			}
		}
	}
	return out
}

func publishedListToPublic(in []datapolicy.Published) []DataPolicyPublished {
	out := make([]DataPolicyPublished, 0, len(in))
	for _, p := range in {
		out = append(out, publishedToPublic(p))
	}
	return out
}

func orEmpty(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func (h *DataPolicyHandlers) changesToPublic(ctx context.Context, changes []datapolicy.CatalogChange, review string) (DataPolicyChanges, error) {
	out := DataPolicyChanges{
		Review: review, Catalogs: make([]DataPolicyCatalogChanges, 0, len(changes)),
		SharedWarehouses: []DataPolicySharedWarehouse{},
	}
	for _, c := range changes {
		name, err := h.catalogNameOf(ctx, c.CatalogID)
		if err != nil {
			return DataPolicyChanges{}, err
		}
		item := DataPolicyCatalogChanges{
			CatalogId: openapi_types.UUID(c.CatalogID), CatalogName: name,
			NamesFrom: orEmpty(c.NamesFrom), NamesTo: orEmpty(c.NamesTo),
			Policies: make([]DataPolicyChange, 0, len(c.Policies)),
		}
		for _, p := range c.Policies {
			change := DataPolicyChange{Change: DataPolicyChangeKind(p.Change), Fields: make([]DataPolicyChangeField, 0, len(p.Fields))}
			if p.Before != nil {
				before := publishedToPublic(*p.Before)
				change.Before = &before
			}
			if p.After != nil {
				after := publishedToPublic(*p.After)
				change.After = &after
			}
			for _, f := range p.Fields {
				change.Fields = append(change.Fields, DataPolicyChangeField(f))
			}
			item.Policies = append(item.Policies, change)
		}
		out.Catalogs = append(out.Catalogs, item)
	}
	return out, nil
}

func (h *DataPolicyHandlers) GetCatalogDataPolicyChanges(ctx context.Context, request GetCatalogDataPolicyChangesRequestObject) (GetCatalogDataPolicyChangesResponseObject, error) {
	cat, conn, _, err := h.dataPolicyCatalog(ctx, request.Id)
	if resp, done := catalogAccessResponse[GetCatalogDataPolicyChangesResponseObject](err,
		GetCatalogDataPolicyChanges401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		GetCatalogDataPolicyChanges403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		GetCatalogDataPolicyChanges404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	if refusal, refused := h.dataPoliciesRefusal(); refused {
		return GetCatalogDataPolicyChanges409JSONResponse{ConflictJSONResponse: refusal}, nil
	}
	if h.publisher == nil {
		return GetCatalogDataPolicyChanges409JSONResponse{ConflictJSONResponse: dataPoliciesDisabled()}, nil
	}
	names, _, err := h.catalogNames(ctx, cat, conn)
	if resp, ok := catalogTargetRefusal(err); ok {
		return GetCatalogDataPolicyChanges422JSONResponse{UnprocessableEntityJSONResponse: resp}, nil
	}
	if err != nil {
		return nil, err
	}
	id := uuid.UUID(cat.ID.Bytes)
	_, published, err := h.publishedContent(ctx)
	if err != nil {
		return nil, err
	}
	from := published.Catalogs[id.String()]
	to, _, err := h.publisher.CatalogAfter(ctx, id, names)
	if err != nil {
		var refused *datapolicy.RefusedError
		if errors.As(err, &refused) {
			message := "the catalog's Rego is not valid"
			if len(refused.Problems) > 0 && refused.Problems[0].Detail != "" {
				message = refused.Problems[0].Detail
			}
			return GetCatalogDataPolicyChanges422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeDataPolicyInvalid, message)}, nil
		}
		return nil, err
	}
	change := datapolicy.DiffCatalog(from, to)
	change.CatalogID = id
	var changes []datapolicy.CatalogChange
	if !change.Empty() {
		changes = append(changes, change)
	}
	out, err := h.changesToPublic(ctx, changes, datapolicy.CatalogReview(id, from, to))
	if err != nil {
		return nil, err
	}
	after := maps.Clone(published.Catalogs)
	if after == nil {
		after = map[string]datapolicy.CatalogContent{}
	}
	after[id.String()] = to
	if out.SharedWarehouses, err = h.sharedWarehouses(ctx, after, id); err != nil {
		return nil, err
	}
	return GetCatalogDataPolicyChanges200JSONResponse(out), nil
}

// sharedWarehouses are the catalogs that share a warehouse when those content
// holds policies for are the ones with data policies: the pairs catalog is in,
// or every pair for uuid.Nil.
func (h *DataPolicyHandlers) sharedWarehouses(ctx context.Context, content map[string]datapolicy.CatalogContent, catalog uuid.UUID) ([]DataPolicySharedWarehouse, error) {
	policied := make(map[uuid.UUID]bool, len(content))
	for key, c := range content {
		id, err := uuid.Parse(key)
		if err != nil {
			return nil, fmt.Errorf("catalog %q: %w", key, err)
		}
		policied[id] = c.HasPolicies()
	}
	shared, err := h.policies.SharedWarehouses(ctx, policied)
	if err != nil {
		return nil, err
	}
	out := make([]DataPolicySharedWarehouse, 0, len(shared))
	for _, s := range shared {
		if catalog == uuid.Nil || s.CatalogID == catalog || s.OtherID == catalog {
			out = append(out, DataPolicySharedWarehouse{Catalog: s.Catalog, Other: s.Other})
		}
	}
	return out, nil
}

// revisionContent reads a revision's content.
func revisionContent(rev datapolicy.Revision) (datapolicy.Content, error) {
	var content datapolicy.Content
	if err := json.Unmarshal(rev.Content, &content); err != nil {
		return datapolicy.Content{}, fmt.Errorf("read revision %s: %w", rev.ID, err)
	}
	return content, nil
}

// publishedContent is what is published now, and nothing when nothing is.
func (h *DataPolicyHandlers) publishedContent(ctx context.Context) (datapolicy.Revision, datapolicy.Content, error) {
	rev, err := h.policies.PublishedRevision(ctx)
	if errors.Is(err, datapolicy.ErrNotFound) {
		return datapolicy.Revision{}, datapolicy.Content{}, nil
	}
	if err != nil {
		return datapolicy.Revision{}, datapolicy.Content{}, err
	}
	content, err := revisionContent(rev)
	return rev, content, err
}

func (h *DataPolicyHandlers) GetDataPolicyRevision(ctx context.Context, request GetDataPolicyRevisionRequestObject) (GetDataPolicyRevisionResponseObject, error) {
	switch _, err := h.globalAdmin(ctx); {
	case errors.Is(err, authz.ErrUnauthenticated):
		return GetDataPolicyRevision401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()}, nil
	case errors.Is(err, authz.ErrForbidden):
		return GetDataPolicyRevision403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicyAdmin()}, nil
	}
	rev, err := h.policies.GetRevision(ctx, uuid.UUID(request.Id))
	if errors.Is(err, datapolicy.ErrNotFound) {
		return GetDataPolicyRevision404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "revision not found"}}, nil
	}
	if err != nil {
		return nil, err
	}
	content, err := revisionContent(rev)
	if err != nil {
		return nil, err
	}
	published, _, err := h.publishedContent(ctx)
	if err != nil {
		return nil, err
	}
	out := DataPolicyRevisionDetail{Revision: revisionToPublic(rev, rev.ID == published.ID), Catalogs: []DataPolicyRevisionCatalog{}}
	for key, catalog := range content.Catalogs {
		id, err := uuid.Parse(key)
		if err != nil {
			continue
		}
		name, err := h.catalogNameOf(ctx, id)
		if err != nil {
			return nil, err
		}
		out.Catalogs = append(out.Catalogs, DataPolicyRevisionCatalog{
			CatalogId: openapi_types.UUID(id), CatalogName: name, Names: orEmpty(catalog.Names),
			Policies: publishedListToPublic(datapolicy.PoliciesOf(catalog)),
		})
	}
	slices.SortFunc(out.Catalogs, func(a, b DataPolicyRevisionCatalog) int {
		return slices.Compare(a.CatalogId[:], b.CatalogId[:])
	})
	return GetDataPolicyRevision200JSONResponse(out), nil
}

func (h *DataPolicyHandlers) CompareDataPolicyRevisions(ctx context.Context, request CompareDataPolicyRevisionsRequestObject) (CompareDataPolicyRevisionsResponseObject, error) {
	switch _, err := h.globalAdmin(ctx); {
	case errors.Is(err, authz.ErrUnauthenticated):
		return CompareDataPolicyRevisions401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()}, nil
	case errors.Is(err, authz.ErrForbidden):
		return CompareDataPolicyRevisions403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicyAdmin()}, nil
	}
	notFound := CompareDataPolicyRevisions404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "revision not found"}}
	target, err := h.policies.GetRevision(ctx, uuid.UUID(request.Id))
	if errors.Is(err, datapolicy.ErrNotFound) {
		return notFound, nil
	}
	if err != nil {
		return nil, err
	}
	to, err := revisionContent(target)
	if err != nil {
		return nil, err
	}
	var from datapolicy.Content
	if request.Params.Against != nil {
		base, err := h.policies.GetRevision(ctx, uuid.UUID(*request.Params.Against))
		if errors.Is(err, datapolicy.ErrNotFound) {
			return notFound, nil
		}
		if err != nil {
			return nil, err
		}
		if from, err = revisionContent(base); err != nil {
			return nil, err
		}
	} else if _, from, err = h.publishedContent(ctx); err != nil {
		return nil, err
	}
	out, err := h.changesToPublic(ctx, datapolicy.DiffContent(from.Catalogs, to.Catalogs), datapolicy.ReviewToken(from.Catalogs, to.Catalogs))
	if err != nil {
		return nil, err
	}
	return CompareDataPolicyRevisions200JSONResponse(out), nil
}

func (h *DataPolicyHandlers) PreviewDataPolicyRollback(ctx context.Context, request PreviewDataPolicyRollbackRequestObject) (PreviewDataPolicyRollbackResponseObject, error) {
	switch _, err := h.globalAdmin(ctx); {
	case errors.Is(err, authz.ErrUnauthenticated):
		return PreviewDataPolicyRollback401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()}, nil
	case errors.Is(err, authz.ErrForbidden):
		return PreviewDataPolicyRollback403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicyAdmin()}, nil
	}
	if refusal, refused := h.dataPoliciesRefusal(); refused {
		return PreviewDataPolicyRollback409JSONResponse{ConflictJSONResponse: refusal}, nil
	}
	if h.publisher == nil {
		return PreviewDataPolicyRollback409JSONResponse{ConflictJSONResponse: dataPoliciesDisabled()}, nil
	}
	from, to, review, err := h.publisher.RollbackPreview(ctx, uuid.UUID(request.Id), h.rollbackNames)
	if resp, ok := catalogTargetRefusal(err); ok {
		return PreviewDataPolicyRollback422JSONResponse{UnprocessableEntityJSONResponse: resp}, nil
	}
	if errors.Is(err, datapolicy.ErrNotFound) {
		return PreviewDataPolicyRollback404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "revision not found"}}, nil
	}
	if err != nil {
		return nil, err
	}
	out, err := h.changesToPublic(ctx, datapolicy.DiffContent(from, to), review)
	if err != nil {
		return nil, err
	}
	if out.SharedWarehouses, err = h.sharedWarehouses(ctx, to, uuid.Nil); err != nil {
		return nil, err
	}
	return PreviewDataPolicyRollback200JSONResponse(out), nil
}

// reviewOf is the review a publish or rollback request carries, or "".
func reviewOf(body *ReviewedDataPolicyChanges) string {
	if body == nil {
		return ""
	}
	return body.Review
}

// staleReview is the answer to a publish or rollback whose reviewed changes
// are no longer the ones it would make.
func staleReview() ConflictJSONResponse {
	return ConflictJSONResponse{Code: ErrorCodeConcurrentChange, Message: "the changes are not the ones that were reviewed; review them again"}
}
