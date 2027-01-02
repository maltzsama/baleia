// Column tags (ADR 0033, #1570). Reading is part of the metadata detail; this
// writes them through the catalog and validates the short lowercase names the
// server accepts.
import { client } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import type { MetadataColumn } from './client.js';

export type ColumnTagUpdate = components['schemas']['ColumnTagUpdate'];

/** A tag is a short lowercase name: up to 32 characters (ADR 0033). */
export const TAG_MAX_LENGTH = 32;

// It starts with a lowercase letter and holds only lowercase letters, digits,
// "_" and "-", the same rule the server enforces.
const TAG_PATTERN = new RegExp(`^[a-z][a-z0-9_-]{0,${TAG_MAX_LENGTH - 1}}$`);

/** Whether `tag` is a valid column tag, in the server's own rule. */
export function isValidTag(tag: string): boolean {
	return TAG_PATTERN.test(tag);
}

/**
 * The tags already found on the table's columns, sorted and deduplicated, for
 * suggestions: the read carries every known tag (ADR 0033).
 */
export function knownColumnTags(columns: readonly MetadataColumn[]): string[] {
	const seen = new Set<string>();
	for (const column of columns) {
		for (const tag of column.tags ?? []) seen.add(tag);
	}
	return [...seen].sort();
}

/** An error body for a response that carried none (a proxy's empty 502, for example). */
function fallbackBody(status?: number): { code: string } {
	switch (status) {
		case 401:
			return { code: 'unauthorized' };
		case 403:
			return { code: 'forbidden' };
		case 404:
			return { code: 'not_found' };
		case 409:
			return { code: 'conflict' };
		case 422:
			return { code: 'validation_error' };
		case 429:
			return { code: 'rate_limited' };
		default:
			return { code: status && status >= 500 ? 'service_unavailable' : 'internal' };
	}
}

/** A body that carries a code is a usable API error body; anything else is empty. */
function hasCode(body: unknown): body is { code: string } {
	return (
		!!body && typeof body === 'object' && typeof (body as { code?: unknown }).code === 'string'
	);
}

/** A failed tag write; `body` is the API error body, for the error catalog (FD7). */
export class ColumnTagsError extends Error {
	readonly body: unknown;
	readonly status?: number;

	constructor(body: unknown, status?: number) {
		super('column tags request failed');
		this.name = 'ColumnTagsError';
		this.status = status;
		this.body = hasCode(body) ? body : fallbackBody(status);
	}

	get code(): string | undefined {
		return (this.body as { code?: string } | undefined)?.code;
	}
}

/**
 * Sets columns' tags through the catalog. `tags` is the desired list (empty
 * clears it) and `based_on` the tags read, so a concurrent change answers 409
 * concurrent_change instead of overwriting it.
 */
export async function updateColumnTags(
	catalogId: string,
	schema: string,
	table: string,
	columns: ColumnTagUpdate[]
): Promise<ColumnTagUpdate[]> {
	const result = await client.PUT('/catalogs/{id}/tables/{schema}/{table}/column-tags', {
		params: { path: { id: catalogId, schema, table } },
		body: { columns }
	});
	if (result.error !== undefined || !result.response?.ok || !result.data) {
		throw new ColumnTagsError(result.error, result.response?.status);
	}
	return result.data.columns;
}
