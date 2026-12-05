// URL ↔ history filter math (#36, #1207). The filters live in the query string so
// a reload or a shared link restores the view; this module is pure so it can be
// tested without a SvelteKit runtime.
import type { operations } from '#lib/api/schema.js';

/** The time presets, as they are named in the URL. `custom` shows the from/to fields. */
export const TIME_RANGES = ['1h', '24h', '7d', 'custom'] as const;
export type TimeRange = (typeof TIME_RANGES)[number];

const PRESET_MS: Record<'1h' | '24h' | '7d', number> = {
	'1h': 60 * 60 * 1000,
	'24h': 24 * 60 * 60 * 1000,
	'7d': 7 * 24 * 60 * 60 * 1000
};

export type HistoryFilters = {
	status: string;
	queueClass: string;
	q: string;
	from: string;
	to: string;
	/** `me`, or the id of a member. Empty is everyone the caller may see. */
	user: string;
	engine: string;
	catalog: string;
	/** A preset (`1h`, `24h`, `7d`) or `custom`; empty is any time. */
	range: TimeRange | '';
};

export type HistoryQuery = NonNullable<operations['listExecutions']['parameters']['query']>;

export const EMPTY_HISTORY_FILTERS: HistoryFilters = {
	status: '',
	queueClass: '',
	q: '',
	from: '',
	to: '',
	user: '',
	engine: '',
	catalog: '',
	range: ''
};

/** The URL keys of each filter, so one place knows how a filter is named. */
export const FILTER_PARAMS: Record<keyof HistoryFilters, string> = {
	status: 'status',
	queueClass: 'class',
	q: 'q',
	from: 'from',
	to: 'to',
	user: 'user',
	engine: 'engine',
	catalog: 'catalog',
	range: 'range'
};

function isTimeRange(value: string): value is TimeRange {
	return (TIME_RANGES as readonly string[]).includes(value);
}

export function parseHistoryFilters(url: URL): HistoryFilters {
	const get = (key: keyof HistoryFilters) => url.searchParams.get(FILTER_PARAMS[key]) ?? '';
	const range = get('range');
	return {
		status: get('status'),
		queueClass: get('queueClass'),
		q: get('q'),
		from: get('from'),
		to: get('to'),
		user: get('user'),
		engine: get('engine'),
		catalog: get('catalog'),
		// An unknown preset is no preset, so a stale link still opens the list.
		range: isTimeRange(range) ? range : ''
	};
}

const LOCAL_DATETIME = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/;

/**
 * A bound that is a real moment, or null. A datetime-local value is checked field
 * by field, since `new Date` would move an impossible day (February 30) to the
 * next month instead of rejecting it. Anything else must at least parse.
 */
function validInstant(value: string): Date | null {
	if (!value) return null;
	const local = LOCAL_DATETIME.exec(value);
	if (local) {
		const [year, month, day, hour, minute, second] = local
			.slice(1)
			.map((part) => Number(part ?? 0));
		const date = new Date(year, month - 1, day, hour, minute, second);
		const same =
			date.getFullYear() === year &&
			date.getMonth() === month - 1 &&
			date.getDate() === day &&
			date.getHours() === hour &&
			date.getMinutes() === minute &&
			date.getSeconds() === second;
		return same ? date : null;
	}
	const date = new Date(value);
	return Number.isNaN(date.getTime()) ? null : date;
}

/**
 * Builds the API query. A preset is relative to `now`; `from`/`to` are
 * datetime-local values in the URL and are used only for the custom range.
 */
export function historyQuery(
	filters: HistoryFilters,
	cursor?: string,
	limit = 50,
	now: Date = new Date()
): HistoryQuery {
	const preset = filters.range && filters.range !== 'custom' ? filters.range : '';
	const from = preset ? new Date(now.getTime() - PRESET_MS[preset]) : validInstant(filters.from);
	const to = preset ? null : validInstant(filters.to);
	return {
		limit,
		...(filters.status ? { status: filters.status as HistoryQuery['status'] } : {}),
		...(filters.queueClass ? { class: filters.queueClass as HistoryQuery['class'] } : {}),
		...(filters.q ? { q: filters.q } : {}),
		...(filters.user ? { user_id: filters.user } : {}),
		...(filters.engine ? { engine_id: filters.engine } : {}),
		...(filters.catalog ? { catalog_id: filters.catalog } : {}),
		...(from ? { from: from.toISOString() } : {}),
		...(to ? { to: to.toISOString() } : {}),
		...(cursor ? { cursor } : {})
	};
}

/** The filters that are set, in the order the bar shows them. */
export function activeFilterKeys(filters: HistoryFilters): (keyof HistoryFilters)[] {
	const keys: (keyof HistoryFilters)[] = [];
	if (filters.status) keys.push('status');
	if (filters.queueClass) keys.push('queueClass');
	if (filters.user) keys.push('user');
	if (filters.engine) keys.push('engine');
	if (filters.catalog) keys.push('catalog');
	if (filters.range && filters.range !== 'custom') keys.push('range');
	if (filters.range === 'custom' || !filters.range) {
		// Only a bound that counts is shown as one: an ignored date filters nothing.
		if (validInstant(filters.from)) keys.push('from');
		if (validInstant(filters.to)) keys.push('to');
	}
	if (filters.q) keys.push('q');
	return keys;
}

/**
 * The URL with the given filters removed, and nothing else touched: the open
 * execution and the workspace stay. A time preset takes its custom bounds with it.
 */
export function withoutFilters(url: URL, keys: readonly (keyof HistoryFilters)[]): URL {
	const next = new URL(url);
	for (const key of keys) {
		next.searchParams.delete(FILTER_PARAMS[key]);
		if (key === 'range') {
			next.searchParams.delete(FILTER_PARAMS.from);
			next.searchParams.delete(FILTER_PARAMS.to);
		}
	}
	return next;
}

/** The URL with every filter cleared; the workspace and the open execution stay. */
export function withoutAnyFilter(url: URL): URL {
	return withoutFilters(url, Object.keys(FILTER_PARAMS) as (keyof HistoryFilters)[]);
}
