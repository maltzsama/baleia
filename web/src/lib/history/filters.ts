// URL ↔ history filter math (#36). The filters live in the query string so a
// reload or a shared link restores the view; this module is pure so it can be
// tested without a SvelteKit runtime.
import type { operations } from '$lib/api/schema';

export type HistoryFilters = {
	status: string;
	queueClass: string;
	q: string;
	from: string;
	to: string;
};

export type HistoryQuery = NonNullable<operations['listExecutions']['parameters']['query']>;

export function parseHistoryFilters(url: URL): HistoryFilters {
	return {
		status: url.searchParams.get('status') ?? '',
		queueClass: url.searchParams.get('class') ?? '',
		q: url.searchParams.get('q') ?? '',
		from: url.searchParams.get('from') ?? '',
		to: url.searchParams.get('to') ?? ''
	};
}

/** A datetime-local value that parses, or null: a link with a broken date still opens. */
function validInstant(value: string): string | null {
	if (!value) return null;
	const date = new Date(value);
	return Number.isNaN(date.getTime()) ? null : date.toISOString();
}

/** Builds the API query; `from`/`to` are datetime-local values in the URL. */
export function historyQuery(filters: HistoryFilters, cursor?: string, limit = 50): HistoryQuery {
	const from = validInstant(filters.from);
	const to = validInstant(filters.to);
	return {
		limit,
		...(filters.status ? { status: filters.status as HistoryQuery['status'] } : {}),
		...(filters.queueClass ? { class: filters.queueClass as HistoryQuery['class'] } : {}),
		...(filters.q ? { q: filters.q } : {}),
		...(from ? { from } : {}),
		...(to ? { to } : {}),
		...(cursor ? { cursor } : {})
	};
}
