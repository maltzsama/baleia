package api

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// maxAssumedGroups bounds the groups a preview may assume.
const maxAssumedGroups = 50

// previewSubjectKey names a subject for the audit trail.
func previewSubjectKey(s datapolicy.Subject) string {
	switch {
	case s.User != "":
		return "user:" + s.User
	case s.Team != "":
		return "team:" + s.Team
	case s.Group != "":
		return "group:" + s.Group
	case s.ServiceAccount != "":
		return "service_account:" + s.ServiceAccount
	}
	return "everyone"
}

func previewEffect(tables []datapolicy.TablePreview, excluded []string) DataPolicyPreviewEffect {
	out := DataPolicyPreviewEffect{Tables: make([]DataPolicyPreviewTable, 0, len(tables)), Excluded: excluded}
	for _, t := range tables {
		row := DataPolicyPreviewTable{
			Schema: t.Schema, Table: t.Table, Rows: DataPolicyPreviewRows(t.Rows),
			RowPolicies: append([]string{}, t.Policies...), Masks: make([]DataPolicyPreviewMask, 0, len(t.Masks)),
		}
		if t.Filter != "" {
			filter := t.Filter
			row.Filter = &filter
		}
		for _, m := range t.Masks {
			row.Masks = append(row.Masks, DataPolicyPreviewMask{
				Column: m.Column, Expression: m.Expression, Policy: m.Policy, Shadowed: append([]string{}, m.Shadowed...), Conflict: m.Conflict,
			})
		}
		out.Tables = append(out.Tables, row)
	}
	return out
}

// PreviewCatalogDataPolicies evaluates a catalog's draft and published policies
// for one subject. It reads no data and runs nothing as the subject: the only
// inputs are the policies, a user's teams and the groups the caller assumes, so
// it exposes nothing the caller could not already read as a manager of the
// policies (docs/adr/0031-data-policy-preview.md).
func (h *DataPolicyHandlers) PreviewCatalogDataPolicies(ctx context.Context, request PreviewCatalogDataPoliciesRequestObject) (PreviewCatalogDataPoliciesResponseObject, error) {
	ev := audit.Event{Action: audit.DataPolicyPreview, ResourceType: "catalog", ResourceID: request.Id.String()}
	ctx = audit.WithAction(ctx, ev.Action)
	cat, _, principal, err := h.dataPolicyCatalog(ctx, request.Id)
	if errors.Is(err, authz.ErrForbidden) {
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
	}
	if resp, done := catalogAccessResponse[PreviewCatalogDataPoliciesResponseObject](err,
		PreviewCatalogDataPolicies401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		PreviewCatalogDataPolicies403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		PreviewCatalogDataPolicies404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	if !h.settings.DataPolicy.Enabled {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return PreviewCatalogDataPolicies409JSONResponse{ConflictJSONResponse: dataPoliciesDisabled()}, nil
	}
	refused := func(message string) PreviewCatalogDataPoliciesResponseObject {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return PreviewCatalogDataPolicies422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, message)}
	}
	if request.Body == nil {
		return refused("a body is required"), nil
	}
	subject := subjectsFromPublic([]DataPolicySubject{request.Body.Subject})[0]
	if err := datapolicy.ValidatePreviewSubject(subject); err != nil {
		return refused("the subject must name exactly one user, team, group, service account, or everyone"), nil
	}
	var assumed []string
	if request.Body.AssumedGroups != nil {
		assumed = slices.Compact(slices.Sorted(slices.Values(*request.Body.AssumedGroups)))
	}
	if len(assumed) > maxAssumedGroups || slices.Contains(assumed, "") {
		return refused("assumed groups are up to 50 non-empty names"), nil
	}

	// A user and a service account are accounts with teams, which enforcement
	// applies to both. Only the teams the caller may read count, as on the team
	// routes; the rest are reported as missing instead of disclosed.
	var teams []string
	var hiddenTeams bool
	if account := cmp.Or(subject.User, subject.ServiceAccount); account != "" {
		id, err := uuid.Parse(account)
		if err != nil {
			return refused("the subject must name exactly one user, team, group, service account, or everyone"), nil
		}
		all, err := h.policies.TeamsOfUser(ctx, id)
		if err != nil {
			h.audited(ctx, ev.Failed(audit.ReasonInternal))
			return nil, err
		}
		if teams, hiddenTeams, err = h.readableTeams(ctx, principal, all); err != nil {
			h.audited(ctx, ev.Failed(audit.ReasonInternal))
			return nil, err
		}
	}
	identity := datapolicy.IdentityOf(subject, teams, assumed)

	catalogID := uuid.UUID(cat.ID.Bytes)
	policies, err := h.policies.ListByCatalog(ctx, catalogID)
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}
	var columns datapolicy.CatalogColumns
	for _, p := range policies {
		if p.Kind != datapolicy.KindTagMask {
			continue
		}
		colsByCatalog, err := h.policies.ListCatalogColumns(ctx, []uuid.UUID{catalogID})
		if err != nil {
			h.audited(ctx, ev.Failed(audit.ReasonInternal))
			return nil, err
		}
		columns = colsByCatalog[catalogID.String()]
		break
	}
	draft := datapolicy.CatalogContentOf(nil, policies, columns)
	excluded := []string{}
	for _, p := range policies {
		if p.State == datapolicy.StateEnabled && p.Validation != datapolicy.ValidationValid {
			excluded = append(excluded, p.Name)
		}
	}
	slices.Sort(excluded)
	rev, content, err := h.publishedContent(ctx)
	if err != nil {
		h.audited(ctx, ev.Failed(audit.ReasonInternal))
		return nil, err
	}
	published, hasPublished := content.Catalogs[catalogID.String()]

	missing := []DataPolicyPreviewMissing{DataPolicyPreviewMissingGroups}
	if hiddenTeams {
		missing = append(missing, DataPolicyPreviewMissingTeams)
	}
	out := DataPolicyPreview{
		Identity: DataPolicyPreviewIdentity{
			Teams:         identityTeams(identity),
			AssumedGroups: append([]string{}, assumed...),
			Missing:       missing,
		},
		Draft: previewEffect(datapolicy.PreviewCatalog(draft, identity), excluded),
	}
	groups := datapolicy.ReferencedGroups(draft)
	if hasPublished {
		effect := previewEffect(datapolicy.PreviewCatalog(published, identity), []string{})
		out.Published = &effect
		revisionID := rev.ID
		out.PublishedRevisionId = &revisionID
		groups = slices.Compact(slices.Sorted(slices.Values(append(groups, datapolicy.ReferencedGroups(published)...))))
	}
	out.ReferencedGroups = groups
	if out.ReferencedGroups == nil {
		out.ReferencedGroups = []string{}
	}
	ev.Changes = map[string]audit.Change{"subject": {To: previewSubjectKey(subject)}}
	if len(assumed) > 0 {
		ev.Changes["assumed_groups"] = audit.Change{To: assumed}
	}
	h.audited(ctx, ev.Allowed())
	return PreviewCatalogDataPolicies200JSONResponse(out), nil
}

// readableTeams keeps the teams the caller may read, as GetTeam decides, and
// says whether any was left out. A manager of a catalog's policies is not
// thereby allowed to learn which teams someone belongs to.
func (h *DataPolicyHandlers) readableTeams(ctx context.Context, p authz.Principal, teams []string) ([]string, bool, error) {
	var out []string
	hidden := false
	for _, t := range teams {
		id, err := uuid.Parse(t)
		if err != nil {
			continue
		}
		switch _, err := h.authz().Team(ctx, p, db.UUID{Bytes: id, Valid: true}, authz.ActRead); {
		case err == nil:
			out = append(out, t)
		case errors.Is(err, authz.ErrNotFound), errors.Is(err, authz.ErrForbidden):
			hidden = true
		default:
			return nil, false, err
		}
	}
	return out, hidden, nil
}

// identityTeams lists the teams the preview resolved, for the response.
func identityTeams(id datapolicy.Identity) []openapi_types.UUID {
	out := make([]openapi_types.UUID, 0, len(id.Teams))
	for _, t := range id.Teams {
		if parsed, err := uuid.Parse(t); err == nil {
			out = append(out, openapi_types.UUID(parsed))
		}
	}
	return out
}
