// Save a query as a view (#1214): the dialect writes the CREATE VIEW, the person
// reads it, and only then does it run, as an ordinary execution with their own
// access (so the engine and the catalog manager decide, and History lists it).
import { apiErrorMessage, client } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import { m } from '#lib/paraglide/messages.js';

export type ViewDraft = {
	/** The engine's catalog name; ignored where one connection sees one catalog. */
	catalog: string;
	schema: string;
	name: string;
	replace: boolean;
};

export type GeneratedView =
	| { supported: true; sql: string; object: string }
	| { supported: false; reason: 'views_unsupported' | 'replace_unsupported' };

type Result = components['schemas']['GenerateViewResult'];

/** What the dialect makes of the query and the destination; nothing runs. */
export async function generateView(
	dialect: string,
	sql: string,
	draft: ViewDraft
): Promise<GeneratedView> {
	const schema = draft.schema.trim();
	const { data, error } = await client.POST('/dialects/{name}/create-view', {
		params: { path: { name: dialect } },
		body: {
			sql,
			name: draft.name.trim(),
			...(draft.catalog ? { catalog: draft.catalog } : {}),
			...(schema ? { schema: [schema] } : {}),
			replace: draft.replace
		}
	});
	if (error || !data) throw new Error(apiErrorMessage(error, m.saveview_generate_failed()));
	return interpret(data);
}

function interpret(data: Result): GeneratedView {
	if (data.supported && data.sql && data.object) {
		return { supported: true, sql: data.sql, object: data.object };
	}
	return {
		supported: false,
		reason: data.reason === 'replace_unsupported' ? 'replace_unsupported' : 'views_unsupported'
	};
}

/** Starts the reviewed statement where the query was written, so its names resolve alike. */
export async function startViewRun(
	workspaceId: string,
	bindingId: string,
	schema: string,
	sql: string
): Promise<string> {
	const { data, error } = await client.POST('/workspaces/{id}/executions', {
		params: { path: { id: workspaceId } },
		body: {
			workspace_id: workspaceId,
			sql,
			target: { binding_id: bindingId, ...(schema ? { schema } : {}) }
		}
	});
	if (error || !data) throw new Error(apiErrorMessage(error, m.saveview_start_failed()));
	return data.id;
}
