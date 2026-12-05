package api

import (
	"context"
	"errors"
	"strings"

	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/identity"
	identityldap "github.com/maltzsama/baleia/internal/identity/ldap"
	"github.com/maltzsama/baleia/internal/identity/providers"
)

// UpdateIdentityProvider — PATCH /admin/identity-providers/{id} (#285).
// Omitted config fields keep their stored value; an empty secret clears it.
// The provider type is immutable.
func (h *AuthHandlers) UpdateIdentityProvider(ctx context.Context, request UpdateIdentityProviderRequestObject) (UpdateIdentityProviderResponseObject, error) {
	ev := audit.Event{Action: audit.IdentityProviderUpdate, ResourceType: "identity_provider", ResourceID: idString(db.UUID{Bytes: request.Id, Valid: true})}
	if auth.RoleFromContext(ctx) != "admin" {
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
		return UpdateIdentityProvider403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "admin only"}}, nil
	}
	if request.Body == nil {
		return UpdateIdentityProvider422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "request body is required")}, nil
	}

	ap, err := h.providers.Get(ctx, db.UUID{Bytes: request.Id, Valid: true})
	if errors.Is(err, providers.ErrNotFound) {
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return UpdateIdentityProvider404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "identity provider not found"}}, nil
	}
	if err != nil {
		return nil, err
	}

	name := ap.Name
	if request.Body.Name != nil {
		name = strings.TrimSpace(*request.Body.Name)
		if name == "" {
			return UpdateIdentityProvider422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "name must not be empty")}, nil
		}
	}
	enabled := ap.Enabled
	if request.Body.Enabled != nil {
		enabled = *request.Body.Enabled
	}

	sealed := ap.ConfigEnc
	switch ap.Type {
	case "oidc":
		if request.Body.Ldap != nil {
			return UpdateIdentityProvider422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "ldap configuration does not belong to an oidc provider")}, nil
		}
		if request.Body.Oidc != nil {
			current, err := auth.OpenOIDCConfig(h.keyring, idString(ap.ID), ap.ConfigEnc)
			if err != nil {
				return nil, err
			}
			merged := mergeOIDCConfig(current, request.Body.Oidc)
			if err := merged.Validate(); err != nil {
				return UpdateIdentityProvider422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, err.Error())}, nil
			}
			sealed, err = auth.SealOIDCConfig(h.keyring, idString(ap.ID), merged)
			if err != nil {
				return nil, err
			}
		}
	case "ldap":
		if request.Body.Oidc != nil {
			return UpdateIdentityProvider422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "oidc configuration does not belong to an ldap provider")}, nil
		}
		if request.Body.Ldap != nil {
			current, err := identityldap.OpenConfig(h.keyring, idString(ap.ID), ap.ConfigEnc)
			if err != nil {
				return nil, err
			}
			merged := mergeLDAPConfig(current, request.Body.Ldap)
			if err := merged.Validate(); err != nil {
				return UpdateIdentityProvider422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, err.Error())}, nil
			}
			sealed, err = identityldap.SealConfig(h.keyring, idString(ap.ID), merged)
			if err != nil {
				return nil, err
			}
		}
	default:
		return nil, errors.New("identity provider has an unknown type")
	}

	ap, err = h.providers.Update(ctx, ap.ID, name, enabled, sealed)
	if err != nil {
		return nil, err
	}

	detail, err := h.identityProviderDetail(ctx, ap)
	if err != nil {
		return nil, err
	}
	h.audited(ctx, withID(ev, ap.ID).Allowed())
	return UpdateIdentityProvider200JSONResponse(detail), nil
}

// DeleteIdentityProvider — DELETE /admin/identity-providers/{id} (#285).
// Linked users make the delete a 409 unless suspend_users=true; in that case
// they are suspended and detached, never orphaned.
func (h *AuthHandlers) DeleteIdentityProvider(ctx context.Context, request DeleteIdentityProviderRequestObject) (DeleteIdentityProviderResponseObject, error) {
	ev := audit.Event{Action: audit.IdentityProviderDelete, ResourceType: "identity_provider", ResourceID: idString(db.UUID{Bytes: request.Id, Valid: true})}
	if auth.RoleFromContext(ctx) != "admin" {
		h.audited(ctx, ev.Denied(audit.ReasonForbidden))
		return DeleteIdentityProvider403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "admin only"}}, nil
	}

	id := db.UUID{Bytes: request.Id, Valid: true}
	suspend := request.Params.SuspendUsers != nil && *request.Params.SuspendUsers
	switch err := h.providers.Delete(ctx, id, suspend); {
	case errors.Is(err, providers.ErrNotFound):
		h.audited(ctx, ev.Failed(audit.ReasonNotFound))
		return DeleteIdentityProvider404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "identity provider not found"}}, nil
	case errors.Is(err, providers.ErrInUse):
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return DeleteIdentityProvider409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{
			Code:    ErrorCodeProviderInUse,
			Message: "users are still linked to this provider; pass suspend_users=true to suspend and detach them",
		}}, nil
	case err != nil:
		return nil, err
	}

	h.audited(ctx, withID(ev, id).Allowed())
	return DeleteIdentityProvider204Response{}, nil
}

// TestIdentityProvider — POST /admin/identity-providers/{id}/test (#286).
func (h *AuthHandlers) TestIdentityProvider(ctx context.Context, request TestIdentityProviderRequestObject) (TestIdentityProviderResponseObject, error) {
	if auth.RoleFromContext(ctx) != "admin" {
		return TestIdentityProvider403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "admin only"}}, nil
	}
	ap, err := h.providers.Get(ctx, db.UUID{Bytes: request.Id, Valid: true})
	if errors.Is(err, providers.ErrNotFound) {
		return TestIdentityProvider404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "identity provider not found"}}, nil
	}
	if err != nil {
		return nil, err
	}

	var cfg providerConfig
	switch ap.Type {
	case "oidc":
		oidcCfg, err := auth.OpenOIDCConfig(h.keyring, idString(ap.ID), ap.ConfigEnc)
		if err != nil {
			return nil, err
		}
		cfg.oidc = &oidcCfg
	case "ldap":
		ldapCfg, err := identityldap.OpenConfig(h.keyring, idString(ap.ID), ap.ConfigEnc)
		if err != nil {
			return nil, err
		}
		cfg.ldap = &ldapCfg
	default:
		return nil, errors.New("identity provider has an unknown type")
	}

	username := ""
	if request.Params.TestUsername != nil {
		username = *request.Params.TestUsername
	}
	return TestIdentityProvider200JSONResponse(h.probeIdentityProvider(ctx, cfg, username)), nil
}

// TestIdentityProviderTransient — POST /admin/identity-providers/test (#286).
// It validates and probes an unsaved configuration and writes nothing.
func (h *AuthHandlers) TestIdentityProviderTransient(ctx context.Context, request TestIdentityProviderTransientRequestObject) (TestIdentityProviderTransientResponseObject, error) {
	if auth.RoleFromContext(ctx) != "admin" {
		return TestIdentityProviderTransient403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "admin only"}}, nil
	}
	body := request.Body
	if body == nil {
		return TestIdentityProviderTransient422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "request body is required")}, nil
	}

	oidc, ldap := body.Oidc, body.Ldap
	if body.ProviderId != nil {
		var refused *UnprocessableEntityJSONResponse
		var err error
		oidc, ldap, refused, err = h.withStoredSecret(ctx, db.UUID{Bytes: *body.ProviderId, Valid: true}, body.Type, oidc, ldap)
		switch {
		case errors.Is(err, providers.ErrNotFound):
			return TestIdentityProviderTransient404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "identity provider not found"}}, nil
		case err != nil:
			return nil, err
		case refused != nil:
			return TestIdentityProviderTransient422JSONResponse{UnprocessableEntityJSONResponse: *refused}, nil
		}
	}
	cfg, err := parseProviderConfigParts(body.Type, oidc, ldap)
	if err != nil {
		return TestIdentityProviderTransient422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, err.Error())}, nil
	}
	username := ""
	if body.TestUsername != nil {
		username = *body.TestUsername
	}
	return TestIdentityProviderTransient200JSONResponse(h.probeIdentityProvider(ctx, cfg, username)), nil
}

// withStoredSecret fills the secret a draft of a stored provider leaves empty
// with the stored one, so an edit can be tested without entering it again
// (#1261). The secret never follows the provider to a new destination: when
// the draft moves the issuer, the directory URL, its private CA or its
// transport security, the secret must be entered again and the request is
// refused with a required field error until it is. The stored secret stays on
// the server; only the probe uses it.
func (h *AuthHandlers) withStoredSecret(ctx context.Context, id db.UUID, typ IdentityProviderType, oidc *OIDCConfig, ldap *LDAPConfig) (*OIDCConfig, *LDAPConfig, *UnprocessableEntityJSONResponse, error) {
	ap, err := h.providers.Get(ctx, id)
	if err != nil {
		return nil, nil, nil, err
	}
	if string(typ) != ap.Type {
		r := unprocessable(ErrorCodeValidationError, "the provider type cannot change")
		return nil, nil, &r, nil
	}
	required := func(field string) (*OIDCConfig, *LDAPConfig, *UnprocessableEntityJSONResponse, error) {
		r := unprocessableFields("enter the secret again to test a new destination", FieldError{Field: field, Code: FieldCodeRequired})
		return nil, nil, &r, nil
	}
	switch typ {
	case IdentityProviderTypeOidc:
		if oidc == nil || oidc.ClientSecret != "" {
			return oidc, ldap, nil, nil
		}
		stored, err := auth.OpenOIDCConfig(h.keyring, idString(ap.ID), ap.ConfigEnc)
		if err != nil {
			return nil, nil, nil, err
		}
		if strings.TrimRight(oidc.IssuerUrl, "/") != strings.TrimRight(stored.IssuerURL, "/") {
			return required("client_secret")
		}
		draft := *oidc
		draft.ClientSecret = stored.ClientSecret
		return &draft, ldap, nil, nil
	case IdentityProviderTypeLdap:
		if ldap == nil || ldap.BindPassword != "" {
			return oidc, ldap, nil, nil
		}
		stored, err := identityldap.OpenConfig(h.keyring, idString(ap.ID), ap.ConfigEnc)
		if err != nil {
			return nil, nil, nil, err
		}
		draftTLS := ldap.StartTls != nil && *ldap.StartTls
		draftCA := ""
		if ldap.CaPem != nil {
			draftCA = *ldap.CaPem
		}
		if strings.TrimRight(ldap.Url, "/") != strings.TrimRight(stored.URL, "/") || draftTLS != stored.StartTLS || strings.TrimSpace(draftCA) != strings.TrimSpace(stored.CAPem) {
			return required("bind_password")
		}
		draft := *ldap
		draft.BindPassword = stored.BindPassword
		return oidc, &draft, nil, nil
	}
	return oidc, ldap, nil, nil
}

// mergeOIDCConfig applies the present fields of an update to the stored config.
// A nil secret keeps the stored value; a pointer to "" clears it.
func mergeOIDCConfig(current auth.OIDCProviderConfig, upd *UpdateOIDCConfig) auth.OIDCProviderConfig {
	out := current
	if upd.IssuerUrl != nil {
		out.IssuerURL = *upd.IssuerUrl
	}
	if upd.ClientId != nil {
		out.ClientID = *upd.ClientId
	}
	if upd.ClientSecret != nil {
		out.ClientSecret = *upd.ClientSecret
	}
	if upd.AutoCreate != nil {
		out.AutoCreate = *upd.AutoCreate
	}
	if upd.AllowedEmailDomains != nil {
		out.AllowedEmailDomains = *upd.AllowedEmailDomains
	}
	if upd.RoleMapping != nil {
		out.RoleMapping = roleMappings(*upd.RoleMapping)
	}
	if upd.TeamMapping != nil {
		out.TeamMapping = teamMappings(*upd.TeamMapping)
	}
	if upd.WorkspaceMapping != nil {
		out.WorkspaceMapping = workspaceMappings(*upd.WorkspaceMapping)
	}
	if upd.DefaultRole != nil {
		out.DefaultRole = string(*upd.DefaultRole)
	}
	if upd.Claims != nil {
		out.Claims = mergeClaims(out.Claims, *upd.Claims)
	}
	return out
}

func mergeClaims(current auth.OIDCClaimsConfig, upd OIDCClaimsConfig) auth.OIDCClaimsConfig {
	out := current
	if upd.Subject != nil {
		out.Subject = *upd.Subject
	}
	if upd.Email != nil {
		out.Email = *upd.Email
	}
	if upd.Name != nil {
		out.Name = *upd.Name
	}
	if upd.Groups != nil {
		out.Groups = *upd.Groups
	}
	return out
}

// mergeLDAPConfig applies the present fields of an update to the stored config.
func mergeLDAPConfig(current identityldap.Config, upd *UpdateLDAPConfig) identityldap.Config {
	out := current
	if upd.Url != nil {
		out.URL = *upd.Url
	}
	if upd.StartTls != nil {
		out.StartTLS = *upd.StartTls
	}
	if upd.CaPem != nil {
		out.CAPem = *upd.CaPem
	}
	if upd.BindDn != nil {
		out.BindDN = *upd.BindDn
	}
	if upd.BindPassword != nil {
		out.BindPassword = *upd.BindPassword
	}
	if upd.BaseDn != nil {
		out.BaseDN = *upd.BaseDn
	}
	if upd.UserFilter != nil {
		out.UserFilter = *upd.UserFilter
	}
	if upd.GroupAttribute != nil {
		out.GroupAttribute = *upd.GroupAttribute
	}
	if upd.EmailAttribute != nil {
		out.EmailAttribute = *upd.EmailAttribute
	}
	if upd.NameAttribute != nil {
		out.NameAttribute = *upd.NameAttribute
	}
	if upd.NestedGroups != nil {
		out.NestedGroups = *upd.NestedGroups
	}
	if upd.RequiredGroup != nil {
		out.RequiredGroup = *upd.RequiredGroup
	}
	if upd.TimeoutSeconds != nil {
		out.TimeoutSeconds = *upd.TimeoutSeconds
	}
	if upd.RoleMapping != nil {
		out.RoleMapping = roleMappings(*upd.RoleMapping)
	}
	if upd.TeamMapping != nil {
		out.TeamMapping = teamMappings(*upd.TeamMapping)
	}
	if upd.WorkspaceMapping != nil {
		out.WorkspaceMapping = workspaceMappings(*upd.WorkspaceMapping)
	}
	if upd.DefaultRole != nil {
		out.DefaultRole = string(*upd.DefaultRole)
	}
	return out.Normalize()
}

func roleMappings(in []IdentityRoleMapping) []identity.RoleMapping {
	out := make([]identity.RoleMapping, 0, len(in))
	for _, m := range in {
		out = append(out, identity.RoleMapping{Group: m.Group, Role: string(m.Role)})
	}
	return out
}

func teamMappings(in []IdentityTeamMapping) []identity.TeamMapping {
	out := make([]identity.TeamMapping, 0, len(in))
	for _, m := range in {
		out = append(out, identity.TeamMapping{Group: m.Group, TeamID: m.TeamId, TeamRole: string(m.TeamRole)})
	}
	return out
}

func workspaceMappings(in []IdentityWorkspaceMapping) []identity.WorkspaceMapping {
	out := make([]identity.WorkspaceMapping, 0, len(in))
	for _, m := range in {
		out = append(out, identity.WorkspaceMapping{Group: m.Group, WorkspaceID: m.WorkspaceId, Role: string(m.Role)})
	}
	return out
}
