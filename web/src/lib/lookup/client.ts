// Name lookups for the administration pickers (#1257): the forms keep an id, the
// person picks by name. Search is paged by cursor and `ids` resolves stored ids.
import { apiErrorMessage, client } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import { m } from '#lib/paraglide/messages.js';

export type LookupKind = components['schemas']['LookupKind'];
export type LookupItem = components['schemas']['LookupItem'];

export type LookupPage = { items: LookupItem[]; nextCursor: string | null };

export class LookupError extends Error {
	constructor(message: string) {
		super(message);
		this.name = 'LookupError';
	}
}

/** One page of the kind, in name order, whose name (or e-mail, or slug) contains `q`. */
export async function searchResources(
	kind: LookupKind,
	q: string,
	cursor?: string | null
): Promise<LookupPage> {
	const { data, error } = await client.GET('/lookup/resources', {
		params: { query: { kind, q: q || undefined, cursor: cursor || undefined } }
	});
	if (error || !data) throw new LookupError(apiErrorMessage(error, m.picker_failed()));
	return { items: data.data, nextCursor: data.next_cursor ?? null };
}

/**
 * The rows of these ids that still exist, by id. An id that is not in the answer
 * is gone (or was never one), and the caller says so instead of hiding it.
 */
export async function resolveResources(
	kind: LookupKind,
	ids: string[]
): Promise<Record<string, LookupItem>> {
	const unique = [...new Set(ids.filter(Boolean))];
	if (unique.length === 0) return {};
	const found: Record<string, LookupItem> = {};
	// The server answers at most 50 ids a call.
	for (let i = 0; i < unique.length; i += 50) {
		const { data, error } = await client.GET('/lookup/resources', {
			params: { query: { kind, ids: unique.slice(i, i + 50) } }
		});
		if (error || !data) throw new LookupError(apiErrorMessage(error, m.picker_failed()));
		for (const item of data.data) found[item.id] = item;
	}
	return found;
}
