// Reads behind the table detail's Queries, Health and Snapshots tabs (#1210, #1215).
import { apiErrorMessage, client } from '#lib/api/client.js';
import { m } from '#lib/paraglide/messages.js';
import type { components } from '#lib/api/schema.js';

export type Execution = components['schemas']['Execution'];
export type TableHealth = components['schemas']['TableHealth'];
export type TableSnapshot = components['schemas']['TableSnapshot'];

export const QUERIES_PAGE = 10;

export class TableReadError extends Error {
	constructor(
		message: string,
		readonly status: number,
		/** The API's error code, when it sent one. */
		readonly code = ''
	) {
		super(message);
	}
}

/** The API's `code` of an error body, '' when it has none. */
function codeOf(error: unknown): string {
	const code = (error as { code?: unknown } | undefined)?.code;
	return typeof code === 'string' ? code : '';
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

export const SNAPSHOTS_PAGE = 25;

/** One page of the table's Iceberg snapshots, newest first, read as the caller. */
export async function listTableSnapshots(
	workspaceId: string,
	tableId: string,
	bindingId: string,
	cursor?: string
): Promise<{ rows: TableSnapshot[]; next: string | null }> {
	const { data, error, response } = await client.GET(
		'/workspaces/{id}/metadata/tables/{table_id}/snapshots',
		{
			params: {
				path: { id: workspaceId, table_id: tableId },
				query: { binding_id: bindingId || undefined, cursor, limit: SNAPSHOTS_PAGE }
			}
		}
	);
	if (error || !data) {
		throw new TableReadError(
			apiErrorMessage(error, m.tabledetail_snapshots_failed()),
			response?.status ?? 0,
			codeOf(error)
		);
	}
	return { rows: data.data, next: data.next_cursor ?? null };
}

/**
 * The statement that reads the table as of a snapshot, rendered for the
 * binding's dialect. The API checks the snapshot still exists and runs nothing.
 */
export async function loadSnapshotQuery(
	workspaceId: string,
	tableId: string,
	snapshotId: string,
	bindingId: string
): Promise<{ sql: string; bindingId: string }> {
	const { data, error, response } = await client.GET(
		'/workspaces/{id}/metadata/tables/{table_id}/snapshots/{snapshot_id}/query',
		{
			params: {
				path: { id: workspaceId, table_id: tableId, snapshot_id: snapshotId },
				query: { binding_id: bindingId || undefined }
			}
		}
	);
	if (error || !data) {
		throw new TableReadError(
			apiErrorMessage(error, m.tabledetail_snapshots_open_failed()),
			response?.status ?? 0,
			codeOf(error)
		);
	}
	return { sql: data.sql, bindingId: data.binding_id };
}
