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
} from '$lib/metadata/client';

/** Workspaces tried, in the order given, before giving up on suggestions. */
const MAX_WORKSPACES = 10;
/** Tables listed for one schema; a larger schema is typed, not scrolled. */
const MAX_TABLES = 2000;
const TABLE_PAGE = 500;

export type SuggestedTable = { id: string; name: string };
export type SuggestedColumn = { name: string; type: string };

/** The first workspace that grants the catalog, or null when none does. */
export async function findMetadataWorkspace(
	catalogId: string,
	workspaceIds: readonly string[]
): Promise<string | null> {
	for (const id of workspaceIds.slice(0, MAX_WORKSPACES)) {
		try {
			const catalogs = await loadCatalogs(id);
			if (catalogs.some((catalog) => catalog.id === catalogId)) return id;
		} catch {
			// A workspace that cannot be read is skipped, not fatal.
		}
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

/** Every table of a schema, by name. */
export async function loadTableNames(
	workspaceId: string,
	catalogId: string,
	schema: string
): Promise<SuggestedTable[]> {
	const out: SuggestedTable[] = [];
	let cursor: string | undefined;
	do {
		const page = await loadTables(workspaceId, catalogId, [schema], cursor, TABLE_PAGE);
		for (const item of page.items) out.push({ id: item.id, name: item.name });
		cursor = page.next_cursor ?? undefined;
	} while (cursor && out.length < MAX_TABLES);
	return out;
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
