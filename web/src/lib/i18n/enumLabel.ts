import { m } from '#lib/paraglide/messages.js';

type Labels = Record<string, () => string>;

/**
 * The words for the values the API sends as codes (roles, statuses, modes).
 * A value this build does not know is shown as it came, so a newer server never
 * leaves a blank badge; a known one follows the language (#1246).
 */
function label(labels: Labels, value: string | null | undefined): string {
	if (value == null) return '';
	const known = Object.hasOwn(labels, value) ? labels[value] : undefined;
	return known ? known() : value;
}

const userRoles: Labels = {
	admin: () => m.settings_users_admin(),
	member: () => m.settings_users_member()
};
const teamRoles: Labels = {
	owner: () => m.settings_teams_owner(),
	member: () => m.settings_teams_member()
};
const spaceRoles: Labels = {
	viewer: () => m.components_spaceaccessdialog_viewer(),
	editor: () => m.components_spaceaccessdialog_editor(),
	manager: () => m.components_spaceaccessdialog_manager()
};
const userStatuses: Labels = {
	active: () => m.statusbadge_active(),
	suspended: () => m.enum_user_suspended()
};
const authProviders: Labels = {
	local: () => m.enum_auth_local(),
	oidc: () => m.enum_auth_oidc(),
	ldap: () => m.enum_auth_ldap(),
	service: () => m.enum_auth_service()
};
const outcomes: Labels = {
	allowed: () => m.settings_audit_allowed(),
	denied: () => m.settings_audit_denied(),
	error: () => m.settings_audit_error(),
	success: () => m.enum_outcome_success(),
	aborted_safety: () => m.enum_outcome_aborted_safety()
};
const origins: Labels = {
	source: () => m.catalogs_source(),
	native: () => m.catalogs_native()
};
const executionOrigins: Labels = {
	editor: () => m.enum_exec_origin_editor(),
	agent: () => m.enum_exec_origin_agent(),
	explore: () => m.enum_exec_origin_explore(),
	retriever: () => m.enum_exec_origin_retriever(),
	metadata: () => m.enum_exec_origin_metadata(),
	maintenance: () => m.enum_exec_origin_maintenance(),
	export: () => m.enum_exec_origin_export(),
	download: () => m.enum_exec_origin_download(),
	bi: () => m.enum_exec_origin_bi()
};
const bindingModes: Labels = {
	managed: () => m.enum_mode_managed(),
	adopted: () => m.enum_mode_adopted(),
	native: () => m.catalogs_native()
};
const engineClasses: Labels = {
	federated: () => m.engines_federated(),
	direct: () => m.engines_direct()
};
const agentStatuses: Labels = {
	active: () => m.statusbadge_active(),
	disabled: () => m.statusbadge_disabled()
};
const healthStatuses: Labels = {
	ok: () => m.monitoring_health_ok(),
	degraded: () => m.monitoring_health_degraded(),
	missing: () => m.engines_detail_missing(),
	unreachable: () => m.statusbadge_unreachable(),
	unknown: () => m.statusbadge_unknown()
};
const importActions: Labels = {
	CREATE: () => m.enum_import_created(),
	UPDATE: () => m.enum_import_updated(),
	NO_CHANGES: () => m.content_spaces_no_changes(),
	ERROR: () => m.enum_import_error()
};
const checkStatuses: Labels = {
	ok: () => m.enum_check_ok(),
	failed: () => m.statusbadge_failed(),
	skipped: () => m.statusbadge_skipped()
};

export const userRoleLabel = (value: string | null | undefined) => label(userRoles, value);
export const teamRoleLabel = (value: string | null | undefined) => label(teamRoles, value);
export const spaceRoleLabel = (value: string | null | undefined) => label(spaceRoles, value);
export const userStatusLabel = (value: string | null | undefined) => label(userStatuses, value);
export const authProviderLabel = (value: string | null | undefined) => label(authProviders, value);
export const outcomeLabel = (value: string | null | undefined) => label(outcomes, value);
export const originLabel = (value: string | null | undefined) => label(origins, value);
export const executionOriginLabel = (value: string | null | undefined) =>
	label(executionOrigins, value);
export const bindingModeLabel = (value: string | null | undefined) => label(bindingModes, value);
export const engineClassLabel = (value: string | null | undefined) => label(engineClasses, value);
export const agentStatusLabel = (value: string | null | undefined) => label(agentStatuses, value);
export const healthStatusLabel = (value: string | null | undefined) => label(healthStatuses, value);
export const checkStatusLabel = (value: string | null | undefined) => label(checkStatuses, value);
export const importActionLabel = (value: string | null | undefined) => label(importActions, value);
