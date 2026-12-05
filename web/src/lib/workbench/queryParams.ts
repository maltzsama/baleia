// Query parameters (#1216): `:name` placeholders in the SQL, their types and the
// values typed into the workbench. Detection mirrors the server's tokenizer
// closely enough to draw the inputs; the server is the authority and answers
// with a field error for anything the two disagree on.
import type { components } from '#lib/api/schema.js';

export type ParameterType = components['schemas']['QueryParameterType'];
export type ParameterDefinition = components['schemas']['QueryParameter'];
export type ParameterValue = components['schemas']['QueryParameterValue'];

export const PARAMETER_TYPES: ParameterType[] = ['text', 'number', 'boolean', 'date', 'timestamp'];
export const MAX_PARAMETERS = 50;

/** What a tab holds for one parameter. Never persisted: drafts, URLs and local
 *  storage carry no value (a typed value may be a secret). */
export type ParameterState = {
	type: ParameterType;
	value: string;
	isNull: boolean;
	sensitive: boolean;
	/** Save the value as the default with the query. Off for sensitive ones. */
	keepDefault: boolean;
};

const isStart = (c: string) => /[A-Za-z_]/.test(c);
const isWord = (c: string) => /[A-Za-z0-9_]/.test(c);

/**
 * The parameter names in `sql`, in order of first appearance. Strings, quoted
 * identifiers, comments, casts (`x::date`), slices (`a[1:2]`) and paths
 * (`doc:field`) are not parameters.
 */
export function findParameterNames(sql: string): string[] {
	const found: string[] = [];
	const seen = new Set<string>();
	const n = sql.length;
	let i = 0;
	while (i < n) {
		const c = sql[i];
		if (c === '$') {
			i = skipDollarQuoted(sql, i);
		} else if (c === "'" || c === '"' || c === '`') {
			i = skipQuoted(sql, i, c);
		} else if (c === '-' && sql[i + 1] === '-') {
			while (i < n && sql[i] !== '\n') i++;
		} else if (c === '/' && sql[i + 1] === '*') {
			const end = sql.indexOf('*/', i + 2);
			i = end < 0 ? n : end + 2;
		} else if (c === ':') {
			if (sql[i + 1] === ':') {
				i += 2;
				continue;
			}
			const prev = i > 0 ? sql[i - 1] : '';
			if (i + 1 < n && isStart(sql[i + 1]) && !(prev && (isWord(prev) || prev === ']'))) {
				let j = i + 1;
				while (j < n && isWord(sql[j])) j++;
				const name = sql.slice(i + 1, j);
				if (name.length <= 63 && !seen.has(name)) {
					seen.add(name);
					found.push(name);
				}
				i = j;
			} else {
				i++;
			}
		} else {
			i++;
		}
	}
	return found;
}

/** `$$ ... $$` and `$tag$ ... $tag$` are strings; `$1` and a lone `$` are not. */
function skipDollarQuoted(sql: string, start: number): number {
	const open = /^\$([A-Za-z_][A-Za-z0-9_]*)?\$/.exec(sql.slice(start, start + 66));
	if (!open) return start + 1;
	const end = sql.indexOf(open[0], start + open[0].length);
	return end < 0 ? sql.length : end + open[0].length;
}

function skipQuoted(sql: string, start: number, quote: string): number {
	let i = start + 1;
	while (i < sql.length) {
		if (sql[i] === quote) {
			if (sql[i + 1] === quote) {
				i += 2;
				continue;
			}
			return i + 1;
		}
		i++;
	}
	return sql.length;
}

export function newState(type: ParameterType = 'text'): ParameterState {
	return { type, value: '', isNull: false, sensitive: false, keepDefault: false };
}

/** The states a saved query's definitions give a tab. A default fills the value. */
export function statesFromDefinitions(
	defs: ParameterDefinition[] | undefined
): Record<string, ParameterState> {
	const out: Record<string, ParameterState> = {};
	for (const d of defs ?? []) {
		out[d.name] = {
			type: d.type,
			value: d.default ?? '',
			isNull: false,
			sensitive: d.sensitive === true,
			keepDefault: d.default != null
		};
	}
	return out;
}

/** The values a run of `text` sends: one per name in it. */
export function valuesFor(
	text: string,
	states: Record<string, ParameterState>
): ParameterValue[] | undefined {
	const names = findParameterNames(text);
	if (names.length === 0) return undefined;
	return names.map((name) => {
		const s = states[name] ?? newState();
		return { name, type: s.type, value: s.isNull ? null : s.value };
	});
}

/** The definitions a save keeps: names, types and the defaults the user kept. */
export function definitionsFor(
	sql: string,
	states: Record<string, ParameterState>
): ParameterDefinition[] {
	return findParameterNames(sql).map((name) => {
		const s = states[name] ?? newState();
		const keep = s.keepDefault && !s.sensitive && !s.isNull;
		return {
			name,
			type: s.type,
			...(keep ? { default: s.value } : {}),
			...(s.sensitive ? { sensitive: true } : {})
		};
	});
}

/** `parameters.region` → `region`. */
export function parameterOfField(field: string): string | null {
	return field.startsWith('parameters.') ? field.slice('parameters.'.length) : null;
}
