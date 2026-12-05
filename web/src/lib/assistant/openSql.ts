// Opening the assistant's SQL in the workbench (#1271): always a new tab, so no
// work in progress is touched, and never run. The target is the workspace's own
// default or its only one; with several and no default the person picks.
import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { apiErrorMessage } from '#lib/api/errors.js';
import { client } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import { editor } from '#lib/stores/editor.svelte.js';

export type SqlTarget = components['schemas']['WorkspaceTarget'];

export async function loadSqlTargets(workspaceId: string): Promise<SqlTarget[]> {
	const { data, error } = await client.GET('/workspaces/{id}/targets', {
		params: { path: { id: workspaceId } }
	});
	// A failed lookup is not a workspace without targets.
	if (error || !data) throw new Error(apiErrorMessage(error));
	return data;
}

/** The target that needs no question, or null when the person has to choose. */
export function clearTarget(
	targets: SqlTarget[],
	defaultBindingId: string | null | undefined
): SqlTarget | null {
	const preferred = targets.find((item) => item.binding_id === defaultBindingId);
	if (preferred) return preferred;
	return targets.length === 1 ? targets[0] : null;
}

/** Whether a fenced block is SQL a person would want in the workbench. */
export function looksLikeSql(language: string | undefined, code: string): boolean {
	const lang = (language ?? '').trim().toLowerCase();
	if (lang === 'sql') return true;
	if (lang !== '') return false;
	return /^\s*(select|with|explain|show|describe)\b/i.test(code);
}

/** Adds a tab with the SQL on the chosen target and shows the workbench. */
export function openInWorkbench(
	sql: string,
	name: string,
	target: SqlTarget | null,
	schema: string
): void {
	editor.addTab({
		name,
		sql,
		bindingId: target?.binding_id ?? '',
		schema,
		savedBindingId: target?.binding_id ?? '',
		savedSchema: schema
	});
	void goto(resolve('sql'));
}
