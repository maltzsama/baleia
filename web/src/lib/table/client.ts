// Reads behind the table detail's Queries and Health tabs (#1210).
import { apiErrorMessage, client } from '$lib/api/client';
import { m } from '$lib/paraglide/messages';
import type { components } from '$lib/api/schema';

export type Execution = components['schemas']['Execution'];
export type TableHealth = components['schemas']['TableHealth'];

export const QUERIES_PAGE = 10;

export class TableReadError extends Error {
	constructor(
		message: string,
		readonly status: number
	) {
		super(message);
	}
}

/** One page of the runs whose statements referenced the table, newest first. */
export async function listTableQueries(
	workspaceId: string,
	tableId: string,
	cursor?: string
): Promise<{ rows: Execution[]; next: string | null }> {
	const { data, error, response } = await client.GET('/workspaces/{id}/executions', {
		params: {
			path: { id: workspaceId },
			query: { table_id: tableId, limit: QUERIES_PAGE, cursor }
		}
	});
	if (error || !data) {
		throw new TableReadError(
			apiErrorMessage(error, m.tabledetail_queries_failed()),
			response?.status ?? 0
		);
	}
	return { rows: data.data, next: data.next_cursor ?? null };
}

/** The table's health snapshot, or null when none was measured. */
export async function loadTableHealth(
	catalogId: string,
	namespace: string[],
	table: string
): Promise<TableHealth | null> {
	const { data, error, response } = await client.GET('/catalogs/{catalog_id}/table-health', {
		params: {
			path: { catalog_id: catalogId },
			query: { ns: namespace.join('.'), table, limit: 1 }
		}
	});
	if (error || !data) {
		throw new TableReadError(
			apiErrorMessage(error, m.tabledetail_health_failed()),
			response?.status ?? 0
		);
	}
	return data[0] ?? null;
}
