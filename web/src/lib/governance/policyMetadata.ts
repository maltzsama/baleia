// What the policy editor suggests from the stored metadata (#1262).
//
// Metadata is read through a workspace the caller belongs to and that the
// catalog is granted to, so a suggestion is never more than that caller may
// browse: managing a catalog's policies through its connection does not widen
// it. A manager with no such workspace gets no suggestions and types the names;
// the server validates every policy either way.
import {
	loadCatalogs,
	loadNamespaces,
	loadTable,
	loadTables,
	type MetadataColumn
} from '#lib/metadata/client.js';

/** Workspaces asked at once while looking for one that grants the catalog. */
const WORKSPACE_BATCH = 5;
/** Tables listed for one schema; a larger schema is typed, not scrolled. */
const MAX_TABLES = 2000;
const TABLE_PAGE = 500;

export type SuggestedTable = { id: string; name: string };
export type SuggestedColumn = { name: string; type: string };

/**
 * A workspace that grants the catalog, or null when none of them does. Every
 * workspace given is asked, a few at a time, so "none" is never a cut-off.
 */
export async function findMetadataWorkspace(
	catalogId: string,
	workspaceIds: readonly string[]
): Promise<string | null> {
	for (let i = 0; i < workspaceIds.length; i += WORKSPACE_BATCH) {
		const batch = workspaceIds.slice(i, i + WORKSPACE_BATCH);
		const found = await Promise.all(
			batch.map(async (id) => {
				try {
					const catalogs = await loadCatalogs(id);
					return catalogs.some((catalog) => catalog.id === catalogId) ? id : null;
				} catch {
					// A workspace that cannot be read is skipped, not fatal.
					return null;
				}
			})
		);
		const hit = found.find((id) => id !== null);
		if (hit) return hit;
	}
	return null;
}

/**
 * The schemas of a catalog: its top-level namespaces. A policy names one
 * schema, so a namespace nested deeper is typed by hand.
 */
export async function loadSchemaNames(workspaceId: string, catalogId: string): Promise<string[]> {
	const list = await loadNamespaces(workspaceId, catalogId);
	return list.items
		.map((item) => item.path)
		.filter((path) => path.length === 1)
		.map((path) => path[0])
		.sort((a, b) => a.localeCompare(b));
}

/** The tables of a schema, by name; `complete` is false past the suggestion limit. */
export async function loadTableNames(
	workspaceId: string,
	catalogId: string,
	schema: string
): Promise<{ tables: SuggestedTable[]; complete: boolean }> {
	const out: SuggestedTable[] = [];
	let cursor: string | undefined;
	do {
		const page = await loadTables(workspaceId, catalogId, [schema], cursor, TABLE_PAGE);
		for (const item of page.items) out.push({ id: item.id, name: item.name });
		cursor = page.next_cursor ?? undefined;
	} while (cursor && out.length < MAX_TABLES);
	return { tables: out, complete: !cursor };
}

/** A table's columns with the types the engine shows them as. */
export async function loadColumns(
	workspaceId: string,
	tableId: string
): Promise<SuggestedColumn[]> {
	const table = await loadTable(workspaceId, tableId);
	return table.columns
		.slice()
		.sort((a: MetadataColumn, b: MetadataColumn) => a.ordinal - b.ordinal)
		.map((column) => ({ name: column.name, type: column.display_type ?? column.native_type }));
}
