// Permission helpers (#104). Components read `allowed_actions` from a resource
// and `global_actions` from /auth/me; they never compare `role`.
import type { AuthUser } from '../stores/auth.svelte';

export type Resource = { allowed_actions?: readonly string[] };

export type GlobalAction =
	| 'create_connection'
	| 'create_workspace'
	| 'create_shared_workspace'
	| 'manage_users'
	| 'manage_identity'
	| 'view_all_audit'
	| 'view_system'
	| 'manage_assistant'
	| 'manage_workload'
	| 'manage_monitoring'
	| 'manage_data_policies'
	| 'view_all_queries';

/** can reports whether the resource carries the action. An absent list is false. */
export function can(resource: Resource | null | undefined, action: string): boolean {
	return !!resource?.allowed_actions?.includes(action);
}

/**
 * canReadResults reports whether the caller may ask for an execution's stored
 * rows. Only who ran the query carries `read_results`. An API that sends no
 * `allowed_actions` decides on the request itself.
 */
export function canReadResults(execution: Resource | null | undefined): boolean {
	return !execution?.allowed_actions || can(execution, 'read_results');
}

/** canGlobal reports whether /auth/me carries the global action. */
export function canGlobal(user: AuthUser | null | undefined, action: GlobalAction): boolean {
	return !!user?.global_actions?.includes(action);
}
