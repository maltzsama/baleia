// Starting a retriever from a query (#1269): the entry points of the workbench and
// of the saved query lists share the rule for who sees the action and where it goes.
import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { client } from '#lib/api/client.js';
import { can } from '#lib/authz/can.js';
import { authStore } from '#lib/stores/auth.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import type { SavedQuery } from '#lib/stores/savedQueries.svelte.js';
import { retrieverDraft, type RetrieverDraft, type RetrieverOrigin } from './draft.svelte';

/**
 * Whether the person may create retrievers here: the feature is on and the
 * workspace lets them edit content. Which destinations they can write to is the
 * form's concern, and the server decides it again.
 */
export function mayCreateRetriever(): boolean {
	return (
		(authStore.user?.features?.retrievers ?? false) && can(workspaceStore.current, 'edit_content')
	);
}

export function startRetriever(draft: RetrieverDraft): void {
	retrieverDraft.offer(draft);
	void goto(resolve('retrievers/new'));
}

/**
 * Where a saved query was written: the engine and catalog of its target and its
 * default schema. Null when it has no target or the targets cannot be read, in
 * which case the form simply has nothing to compare.
 */
async function originOf(workspaceId: string, query: SavedQuery): Promise<RetrieverOrigin | null> {
	const bindingId = query.target?.binding_id;
	if (!bindingId) return null;
	try {
		const { data } = await client.GET('/workspaces/{id}/targets', {
			params: { path: { id: workspaceId } }
		});
		const target = data?.find((item) => item.binding_id === bindingId);
		if (!target) return null;
		return {
			engine: target.engine_name,
			catalog: target.engine_catalog_name,
			schema: query.target?.schema ?? ''
		};
	} catch {
		// Without the target there is nothing to compare, and nothing is lost.
		return null;
	}
}

/** Opens the retriever form with a copy of a saved query. */
export async function startRetrieverFromQuery(
	workspaceId: string,
	query: SavedQuery
): Promise<void> {
	const origin = await originOf(workspaceId, query);
	// The form reads the workspace on screen: a query copied from another one stays put.
	if (workspaceStore.current?.id !== workspaceId) return;
	startRetriever({ sql: query.sql, name: query.name, origin });
}
