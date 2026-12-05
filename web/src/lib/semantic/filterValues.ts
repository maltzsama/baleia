// Values of an Explore filter (#1272): one entry per value, typed by the field.
// A list is never split on commas, so a value may contain one; the wire format
// is the plain JSON array the share link has always carried, so existing links
// open unchanged.
import type { FieldNode, FilterOp } from './explore';

export type ValueKind =
	'text' | 'integer' | 'number' | 'boolean' | 'date' | 'timestamp' | 'timestamptz';

/** The kind of input a field's values are entered with. */
export function kindOf(field: FieldNode | undefined): ValueKind {
	// Metrics and calculated fields are measures: numbers, whatever they count.
	if (!field || field.kind !== 'dimension') return 'number';
	switch (field.type) {
		case 'int64':
			return 'integer';
		case 'float64':
			return 'number';
		case 'boolean':
			return 'boolean';
		case 'date':
			return 'date';
		case 'timestamp':
			return 'timestamp';
		case 'timestamptz':
			return 'timestamptz';
		default:
			return 'text';
	}
}

export function isListOp(op: FilterOp): boolean {
	return op === 'in' || op === 'not_in';
}

export function takesValues(op: FilterOp): boolean {
	return op !== 'is_null' && op !== 'is_not_null';
}

/** Date.parse rolls 2026-02-31 over to March; a real day reads back as itself. */
function isCalendarDay(day: string): boolean {
	const date = new Date(`${day}T00:00:00Z`);
	return !Number.isNaN(date.getTime()) && date.toISOString().slice(0, 10) === day;
}

function validClock(text: string): boolean {
	const [h, min, sec] = [text.slice(11, 13), text.slice(14, 16), text.slice(17, 19)];
	return Number(h) < 24 && Number(min) < 60 && (sec === '' || Number(sec) < 60);
}

export type Parsed = { ok: true; value: unknown } | { ok: false };

const INTEGER = /^[+-]?\d+$/;
const DATE = /^\d{4}-\d{2}-\d{2}$/;
const WALL = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d{1,6})?)?$/;

/**
 * One typed value from what was entered. An integer a JavaScript number cannot
 * hold is kept as its digits, which the compiler reads back as a 64-bit integer.
 */
export function parseEntry(kind: ValueKind, raw: string): Parsed {
	const text = kind === 'text' ? raw : raw.trim();
	switch (kind) {
		case 'text':
			return { ok: true, value: text };
		case 'integer': {
			if (!INTEGER.test(text)) return { ok: false };
			const digits = text.replace(/^\+/, '');
			const n = Number(digits);
			return {
				ok: true,
				value: Number.isSafeInteger(n) ? n : digits.replace(/^(-?)0+(?=\d)/, '$1')
			};
		}
		case 'number': {
			if (text === '') return { ok: false };
			const n = Number(text);
			return Number.isFinite(n) ? { ok: true, value: n } : { ok: false };
		}
		case 'boolean':
			return text === 'true' || text === 'false'
				? { ok: true, value: text === 'true' }
				: { ok: false };
		case 'date':
			return isCalendarDay(text.slice(0, 10)) && DATE.test(text)
				? { ok: true, value: text }
				: { ok: false };
		case 'timestamp':
			return WALL.test(text) && isCalendarDay(text.slice(0, 10)) && validClock(text)
				? { ok: true, value: text }
				: { ok: false };
		case 'timestamptz': {
			if (!WALL.test(text) || !isCalendarDay(text.slice(0, 10)) || !validClock(text))
				return { ok: false };
			// A time zone is explicit on the wire: what is typed is UTC.
			const withSeconds = text.length === 16 ? `${text}:00` : text;
			return { ok: true, value: `${withSeconds}Z` };
		}
	}
}

const OFFSET = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(\.\d+)?([+-]\d{2}:?\d{2})$/;

/** A timestamp with an offset, as the same instant in UTC (a link may carry one). */
function toUtc(value: string): string {
	const match = OFFSET.exec(value);
	if (!match) return value;
	const offset = match[3].includes(':') ? match[3] : `${match[3].slice(0, 3)}:${match[3].slice(3)}`;
	const ms = Date.parse(`${match[1]}${offset}`);
	if (Number.isNaN(ms)) return value;
	return `${new Date(ms).toISOString().slice(0, 19)}${match[2] ?? ''}Z`;
}

/** What an input shows for a value that is in the query (a link, a suggestion). */
export function entryText(kind: ValueKind, value: unknown): string {
	if (value === null || value === undefined) return '';
	if (kind === 'timestamptz' && typeof value === 'string') value = toUtc(value);
	if ((kind === 'timestamp' || kind === 'timestamptz') && typeof value === 'string') {
		// The input holds the wall time; the wire holds timestamptz with a Z.
		return value
			.replace(/Z$/, '')
			.replace(' ', 'T')
			.replace(/\.0+$/, '')
			.replace(/^(.{16}):00$/, '$1');
	}
	return String(value);
}

/** How a value reads in a chip or a list, where the empty string and NULL are visible. */
export type ValueLabel = { text: string; special: 'empty' | 'null' | null };

export function labelOf(value: unknown): ValueLabel {
	if (value === null || value === undefined) return { text: '', special: 'null' };
	if (value === '') return { text: '', special: 'empty' };
	return { text: String(value), special: null };
}

/** A stable identity for a value, so 1 and "1" stay two suggestions and two chips. */
export function valueKey(value: unknown): string {
	return JSON.stringify(value === undefined ? null : value) ?? 'null';
}

/** The values a filter keeps when its operator changes. */
export function reconcileValues(values: unknown[], op: FilterOp): unknown[] {
	if (!takesValues(op)) return [];
	if (isListOp(op)) return values;
	return values.slice(0, 1);
}

/** Adds a value to a list unless it is already there. */
export function addValue(values: unknown[], value: unknown): unknown[] {
	const key = valueKey(value);
	return values.some((v) => valueKey(v) === key) ? values : [...values, value];
}

export function removeValue(values: unknown[], value: unknown): unknown[] {
	const key = valueKey(value);
	return values.filter((v) => valueKey(v) !== key);
}

/** The operator a NULL suggestion stands for. */
export function nullOp(op: FilterOp): FilterOp {
	return op === '!=' || op === 'not_in' ? 'is_not_null' : 'is_null';
}
