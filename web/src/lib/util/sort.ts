// Sorting for lists (#1267): one comparison every table uses, so a column
// orders the same on every page. A missing value is last in either direction,
// text compares by the locale with numbers read as numbers (item 2 < item 10),
// and equal values keep the order they came in.
import { getLocale } from '#lib/paraglide/runtime.js';

export type SortDirection = 'asc' | 'desc';
export type SortState = { key: string; direction: SortDirection };

const missing = (value: unknown) => value === null || value === undefined || value === '';

function compareText(a: string, b: string): number {
	return a.localeCompare(b, getLocale(), { numeric: true, sensitivity: 'base' });
}

/** Three-way comparison of two cell values; the caller keeps missing ones last. */
export function compareValues(a: unknown, b: unknown): number {
	if (typeof a === 'number' && typeof b === 'number') return a - b;
	if (typeof a === 'boolean' && typeof b === 'boolean') return Number(a) - Number(b);
	if (a instanceof Date && b instanceof Date) return a.getTime() - b.getTime();
	return compareText(String(a), String(b));
}

/**
 * The rows ordered by one column. `value` reads the cell to compare (the label
 * a person sees, a timestamp, a count); it defaults to the row's own field.
 */
export function sortRows<T>(
	rows: readonly T[],
	sort: SortState | undefined,
	value: (row: T, key: string) => unknown = (row, key) => (row as Record<string, unknown>)[key]
): T[] {
	if (!sort) return [...rows];
	const sign = sort.direction === 'desc' ? -1 : 1;
	return rows
		.map((row, index) => ({ row, index, value: value(row, sort.key) }))
		.sort((a, b) => {
			const aMissing = missing(a.value);
			const bMissing = missing(b.value);
			if (aMissing || bMissing)
				return aMissing === bMissing ? a.index - b.index : aMissing ? 1 : -1;
			return sign * compareValues(a.value, b.value) || a.index - b.index;
		})
		.map((entry) => entry.row);
}

/** What a click on a column header does: sort it, then flip it. */
export function nextSort(current: SortState | undefined, key: string): SortState {
	return current?.key === key
		? { key, direction: current.direction === 'asc' ? 'desc' : 'asc' }
		: { key, direction: 'asc' };
}

/** `?sort=` and `?dir=` as a state, or none when the column is not one of `allowed`. */
export function sortFromParams(
	key: string,
	direction: string,
	allowed: readonly string[]
): SortState | undefined {
	return allowed.includes(key)
		? { key, direction: direction === 'desc' ? 'desc' : 'asc' }
		: undefined;
}
