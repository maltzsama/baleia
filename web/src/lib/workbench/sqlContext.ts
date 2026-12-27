// Statement context for the workbench autocomplete (#383). sqlingo (see
// ./sqlingo.ts) tokenizes with the engine's dialect; what remains here is the
// editor glue that maps tokens to what fits at the cursor: a statement keyword,
// a table, a column or a clause keyword. It never parses SQL fully.

import { statementSpans, tokenize, usesHashComments, type Token } from './sqlingo';

export type Expect = 'statement' | 'table' | 'column' | 'keyword';

/** A table named in the statement; `path` is empty for a derived table. */
export type StatementTable = { path: string[]; alias: string };

/** The tables around a `JOIN <table> ON` at the cursor (#555). */
export type JoinOnContext = {
	/** The table the JOIN just introduced. */
	joined: StatementTable;
	/** The tables already in the statement (earlier joins included). */
	others: StatementTable[];
};

export type SqlContext = {
	expect: Expect;
	/** With `table`: the statement reads it, and does not write or define it. */
	reads: boolean;
	/** Identifiers before the dot(s) at the cursor: `n.na` -> ['n']. */
	qualifier: string[];
	/** The word being typed, and where it starts in the document. */
	prefix: string;
	from: number;
	tables: StatementTable[];
	/** Set when the cursor is right after the ON of a JOIN (#555). */
	joinOn?: JoinOnContext;
};

type Clause = 'none' | 'select' | 'from' | 'column' | 'keyword';

// Keywords that open a clause, and what the clause holds.
const CLAUSES: Record<string, Clause> = {
	SELECT: 'select',
	FROM: 'from',
	JOIN: 'from',
	UPDATE: 'from',
	INTO: 'from',
	TABLE: 'from',
	WHERE: 'column',
	ON: 'column',
	HAVING: 'column',
	BY: 'column',
	SET: 'column',
	AND: 'column',
	OR: 'column',
	WHEN: 'column',
	THEN: 'column',
	ELSE: 'column',
	LIMIT: 'keyword',
	OFFSET: 'keyword',
	FETCH: 'keyword',
	VALUES: 'keyword',
	UNION: 'none',
	INTERSECT: 'none',
	EXCEPT: 'none',
	WITH: 'none'
};

// Words that cannot be a table alias: they continue the statement instead.
const NOT_ALIAS = new Set([
	'WHERE',
	'JOIN',
	'ON',
	'USING',
	'LEFT',
	'RIGHT',
	'INNER',
	'OUTER',
	'FULL',
	'CROSS',
	'NATURAL',
	'LATERAL',
	'GROUP',
	'BY',
	'ORDER',
	'HAVING',
	'LIMIT',
	'OFFSET',
	'FETCH',
	'UNION',
	'INTERSECT',
	'EXCEPT',
	'WINDOW',
	'SET',
	'VALUES',
	'SELECT',
	'TABLESAMPLE',
	'FOR',
	'QUALIFY'
]);

const JOIN_CONDITION = new Set(['ON', 'AND', 'OR', 'WHEN', 'THEN', 'ELSE']);

const isWord = (token: Token | undefined) => token?.kind === 'word' || token?.kind === 'quoted';
const upper = (token: Token | undefined) =>
	token?.kind === 'word' ? token.value.toUpperCase() : '';

/** The tokens of the statement that holds `pos` (statements end at `;`). */
function statementAt(tokens: Token[], pos: number): Token[] {
	let begin = 0;
	for (let i = 0; i < tokens.length; i++) {
		const token = tokens[i];
		if (token.kind !== 'punct' || token.value !== ';') continue;
		if (token.end <= pos) begin = i + 1;
		else return tokens.slice(begin, i);
	}
	return tokens.slice(begin);
}

/** Reads `a.b.c` starting at `i`; returns the parts and the index after them. */
function readPath(tokens: Token[], i: number): { path: string[]; next: number } {
	const path: string[] = [];
	while (isWord(tokens[i])) {
		path.push(tokens[i].value);
		if (tokens[i + 1]?.kind === 'punct' && tokens[i + 1].value === '.') i += 2;
		else return { path, next: i + 1 };
	}
	return { path, next: i };
}

/** A table reference with where it sits, for hover (#1217). */
type TableRef = StatementTable & {
	/** Offsets of the path as written; both 0 for a derived table. */
	from: number;
	to: number;
	/** Where an explicit alias starts, or -1. */
	aliasFrom: number;
};

/** The tables named in FROM/JOIN/UPDATE/INTO at any depth, with their alias. */
function statementTables(tokens: Token[]): StatementTable[] {
	return tableRefs(tokens).map(({ path, alias }) => ({ path, alias }));
}

function tableRefs(tokens: Token[]): TableRef[] {
	const tables: TableRef[] = [];
	// Per parenthesis depth: whether a comma there starts another table.
	const inFrom: boolean[] = [false];
	let i = 0;
	while (i < tokens.length) {
		const token = tokens[i];
		const word = upper(token);
		if (token.kind === 'punct' && token.value === '(') {
			inFrom.push(false);
			i++;
			continue;
		}
		if (token.kind === 'punct' && token.value === ')') {
			if (inFrom.length > 1) inFrom.pop();
			i++;
			// A derived table: `FROM (...) alias`.
			if (inFrom[inFrom.length - 1]) {
				const { alias, next } = readAlias(tokens, i);
				if (alias)
					tables.push({ path: [], alias, from: 0, to: 0, aliasFrom: tokens[next - 1].start });
				i = next;
			}
			continue;
		}
		const opens =
			['FROM', 'JOIN', 'UPDATE', 'INTO'].includes(word) ||
			(token.kind === 'punct' && token.value === ',' && inFrom[inFrom.length - 1]);
		// A join condition stays in the FROM clause: `JOIN b ON a.x = b.x, c`.
		if (word && CLAUSES[word] !== undefined && !JOIN_CONDITION.has(word))
			inFrom[inFrom.length - 1] = CLAUSES[word] === 'from';
		if (word === 'TABLE') inFrom[inFrom.length - 1] = false;
		if (!opens) {
			i++;
			continue;
		}
		i++;
		const first = i;
		const { path, next } = readPath(tokens, i);
		if (path.length === 0) continue;
		const { alias, next: after } = readAlias(tokens, next);
		tables.push({
			path,
			alias: alias || path[path.length - 1],
			from: tokens[first].start,
			to: tokens[next - 1].end,
			aliasFrom: alias ? tokens[after - 1].start : -1
		});
		i = after;
	}
	return tables;
}

function readAlias(tokens: Token[], i: number): { alias: string; next: number } {
	if (upper(tokens[i]) === 'AS') i++;
	const token = tokens[i];
	if (!isWord(token) || NOT_ALIAS.has(upper(token))) return { alias: '', next: i };
	return { alias: token.value, next: i + 1 };
}

/**
 * What fits at `pos` in `doc`, for the engine's dialect. Returns null inside a
 * string, a comment or a quoted identifier, and on unterminated input, where
 * nothing is suggested.
 */
export async function sqlContextAt(
	name: string | null | undefined,
	doc: string,
	pos: number
): Promise<SqlContext | null> {
	let tokens: Token[];
	try {
		tokens = await tokenize(name, doc);
	} catch {
		// An unterminated string/comment/quoted identifier anywhere breaks
		// sqlingo's whole-text tokenizer. Only the statement under the cursor
		// matters: retry with the prefix up to the cursor. If that is also
		// unterminated, the open construct is at or before the cursor and there
		// is nothing to suggest.
		try {
			tokens = await tokenize(name, doc.slice(0, pos));
		} catch {
			return null;
		}
	}

	for (const token of tokens) {
		if (token.start >= pos) break;
		if (token.kind !== 'string' && token.kind !== 'quoted') continue;
		if (pos < token.end) return null;
	}
	// sqlingo attaches comments to tokens without their spans, so the editor
	// finds comment boundaries itself (see commentSpanAt).
	if (commentSpanAt(name, tokens, doc, pos)) return null;

	const statement = statementAt(tokens, pos);
	const before = statement.filter((token) => token.end <= pos);
	let last = before.length - 1;

	// The word being typed ends at the cursor.
	let prefix = '';
	let from = pos;
	if (before[last]?.kind === 'word' && before[last].end === pos) {
		prefix = before[last].value;
		from = before[last].start;
		last--;
	} else if (before[last]?.kind === 'number' && before[last].end === pos) {
		return null;
	}

	// Qualifier: `a.b.` before the word.
	const qualifier: string[] = [];
	while (before[last]?.kind === 'punct' && before[last].value === '.' && isWord(before[last - 1])) {
		qualifier.unshift(before[last - 1].value);
		last -= 2;
	}

	const head = before.slice(0, last + 1);
	const tables = statementTables(statement);
	const expect = expectAt(head, qualifier);
	// Right after `JOIN <table> ON` with nothing typed: offer the join
	// conditions the workspace used (#555). Once a word is typed, the column
	// completion takes over.
	const joinOn =
		expect === 'column' && prefix === '' && qualifier.length === 0
			? joinOnAt(head, tables)
			: undefined;
	const reads = expect === 'table' && readsTableAt(head);
	return { expect, reads, qualifier, prefix, from, tables, joinOn };
}

/** Whether `pos` is inside a `--` line comment, a block comment, or (for MySQL
 *  and MariaDB) a `#` line comment, outside any string or quoted identifier.
 *  sqlingo attaches comments to tokens without their spans, so this scans the
 *  text, skipping the spans sqlingo located. Block comments do not nest — the
 *  same rule sqlingo's own tokenizer applies. */
function commentSpanAt(
	name: string | null | undefined,
	tokens: Token[],
	doc: string,
	pos: number
): boolean {
	const protectedSpans = tokens
		.filter((token) => token.kind === 'string' || token.kind === 'quoted')
		.sort((a, b) => a.start - b.start);
	const hashComment = usesHashComments(name);
	let i = 0;
	let spanIdx = 0;
	while (i < pos) {
		// Skip over the next string/quoted span, advancing the cursor through the
		// sorted spans instead of re-scanning them for every character.
		const span = protectedSpans[spanIdx];
		if (span && i >= span.start) {
			i = Math.max(i, span.end);
			spanIdx++;
			continue;
		}
		if (doc[i] === '-' && doc[i + 1] === '-') {
			const end = doc.indexOf('\n', i);
			if (pos <= (end < 0 ? doc.length : end)) return true;
			i = end < 0 ? doc.length : end;
		} else if (doc[i] === '/' && doc[i + 1] === '*') {
			const end = doc.indexOf('*/', i + 2);
			const stop = end < 0 ? doc.length : end + 2;
			if (pos <= stop) return true;
			i = stop;
		} else if (hashComment && doc[i] === '#') {
			const end = doc.indexOf('\n', i);
			if (pos <= (end < 0 ? doc.length : end)) return true;
			i = end < 0 ? doc.length : end;
		} else {
			i++;
		}
	}
	return false;
}

/** The JOIN being completed when `head` ends with its ON, else undefined. */
function joinOnAt(head: Token[], tables: StatementTable[]): JoinOnContext | undefined {
	if (tables.length < 2 || upper(head[head.length - 1]) !== 'ON') return undefined;
	return { joined: tables[tables.length - 1], others: tables.slice(0, -1) };
}

/** Whether the table clause open at the end of `head` is the source of a query:
 *  a FROM or a JOIN, but not that of DELETE FROM or SHOW ... FROM. */
function readsTableAt(head: Token[]): boolean {
	const reads: boolean[] = [false];
	head.forEach((token, i) => {
		const word = upper(token);
		if (token.kind === 'punct' && token.value === '(') reads.push(false);
		else if (token.kind === 'punct' && token.value === ')') {
			if (reads.length > 1) reads.pop();
		} else if (CLAUSES[word] === 'from')
			reads[reads.length - 1] =
				word === 'JOIN' ||
				(word === 'FROM' && upper(head[i - 1]) !== 'DELETE' && upper(head[0]) !== 'SHOW');
	});
	return reads[reads.length - 1];
}

function expectAt(head: Token[], qualifier: string[]): Expect {
	// The clause in effect at the cursor's depth.
	const stack: Clause[] = ['none'];
	for (const token of head) {
		if (token.kind === 'punct' && token.value === '(') {
			// Function arguments and expressions keep the column context; a
			// subquery switches it at its SELECT.
			const outer = stack[stack.length - 1];
			stack.push(outer === 'select' || outer === 'column' ? 'column' : 'none');
		} else if (token.kind === 'punct' && token.value === ')') {
			if (stack.length > 1) stack.pop();
		} else {
			const clause = CLAUSES[upper(token)];
			if (clause !== undefined) stack[stack.length - 1] = clause;
		}
	}
	const clause = stack[stack.length - 1];
	const prev = head[head.length - 1];
	const prevWord = upper(prev);

	if (clause === 'from') {
		if (qualifier.length > 0) return 'table';
		const opensTable =
			!prev ||
			['FROM', 'JOIN', 'UPDATE', 'INTO', 'TABLE'].includes(prevWord) ||
			(prev.kind === 'punct' && prev.value === ',');
		if (opensTable) return 'table';
		if (prev.kind === 'punct' && prev.value === '(') return 'statement';
		return 'keyword';
	}
	if (clause === 'select' || clause === 'column') return 'column';
	if (clause === 'keyword') return 'keyword';
	if (qualifier.length > 0) return 'column';
	// Nothing yet, or a fresh `(`: a new statement or subquery starts here.
	if (!prev || (prev.kind === 'punct' && prev.value === '(')) return 'statement';
	return 'keyword';
}

/**
 * The statement at `pos` as [start, end) offsets, split at `;` with the engine's
 * dialect rules (#395, #756). A cursor after the last statement picks that
 * statement; null when no statement is non-empty.
 */
export async function statementSpanAt(
	name: string | null | undefined,
	doc: string,
	pos: number
): Promise<{ start: number; end: number } | null> {
	const spans = await statementSpans(name, doc);
	if (spans.length === 0) return null;
	return (
		spans.find((span) => span.start <= pos && pos < span.end) ??
		[...spans].reverse().find((span) => span.end <= pos) ??
		spans[0]
	);
}

// ── What the identifier under the cursor refers to (#1217) ─────────────

/** What a hover or the keyboard asks the metadata about. */
export type SymbolRef =
	| { kind: 'table'; table: StatementTable; from: number; to: number }
	| {
			kind: 'column';
			name: string;
			/** The tables the column may belong to. Qualified: one. Unqualified:
			 *  every table of the statement; the column must be in exactly one. */
			tables: StatementTable[];
			qualified: boolean;
			from: number;
			to: number;
	  };

/** `"a""b"`, `` `a` `` and `[a]` as the name they spell. */
export function unquoteIdentifier(value: string): string {
	const open = value[0];
	const close = open === '[' ? ']' : open;
	if (
		value.length >= 2 &&
		(open === '"' || open === '`' || open === '[') &&
		value.endsWith(close)
	) {
		return value
			.slice(1, -1)
			.split(close + close)
			.join(close);
	}
	return value;
}

// Words that are never a column or a table in a hover.
const NOT_A_NAME = new Set([
	...Object.keys(CLAUSES),
	...NOT_ALIAS,
	'AS',
	'NOT',
	'NULL',
	'IN',
	'IS',
	'LIKE',
	'BETWEEN',
	'CASE',
	'END',
	'DISTINCT',
	'ASC',
	'DESC',
	'TRUE',
	'FALSE',
	'EXISTS',
	'ALL',
	'ANY',
	'INTERVAL',
	'CAST',
	'OVER',
	'PARTITION'
]);

/** Names a `WITH name [(columns)] AS (` defines in the statement. */
function cteNames(tokens: Token[]): Set<string> {
	const names = new Set<string>();
	const punct = (t: Token | undefined, value: string) => t?.kind === 'punct' && t.value === value;
	let depth = 0;
	for (let i = 0; i < tokens.length; i++) {
		const t = tokens[i];
		if (punct(t, '(')) depth++;
		else if (punct(t, ')')) depth = Math.max(0, depth - 1);
		else if (depth === 0 && isWord(t)) {
			let after = i + 1;
			// The optional column list: `name (a, b) AS (`.
			if (punct(tokens[after], '(')) {
				let level = 0;
				for (; after < tokens.length; after++) {
					if (punct(tokens[after], '(')) level++;
					else if (punct(tokens[after], ')') && --level === 0) {
						after++;
						break;
					}
				}
			}
			if (upper(tokens[after]) === 'AS' && punct(tokens[after + 1], '(')) {
				names.add(unquoteIdentifier(t.value).toLowerCase());
			}
		}
	}
	return names;
}

/** Names the statement gives with `AS`, other than a table's alias: select-list
 *  aliases (and the type of a cast, which is just as unlikely to be a column). */
function asNames(tokens: Token[], tableAliasStarts: Set<number>): Set<string> {
	const names = new Set<string>();
	for (let i = 1; i < tokens.length; i++) {
		if (
			upper(tokens[i - 1]) === 'AS' &&
			isWord(tokens[i]) &&
			!tableAliasStarts.has(tokens[i].start)
		) {
			names.add(unquoteIdentifier(tokens[i].value).toLowerCase());
		}
	}
	return names;
}

const sameName = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();
const samePathOf = (a: string[], b: string[]) =>
	a.length === b.length && a.every((part, i) => sameName(part, b[i]));

/**
 * The table or column the identifier at `pos` names, or null. It resolves only
 * what the statement says for certain: a quoted or qualified name, an alias, a
 * column of the one table that has it. Anything a CTE, a subquery, a repeated
 * alias or a select-list alias could change is left without an answer.
 */
export async function symbolAt(
	name: string | null | undefined,
	doc: string,
	pos: number
): Promise<SymbolRef | null> {
	let tokens: Token[];
	try {
		tokens = await tokenize(name, doc);
	} catch {
		return null;
	}
	if (commentSpanAt(name, tokens, doc, pos)) return null;
	const statement = statementAt(tokens, pos);
	const at = statement.findIndex((t) => isWord(t) && t.start <= pos && pos < t.end);
	if (at < 0) return null;
	const hovered = statement[at];
	if (hovered.kind === 'word' && NOT_A_NAME.has(hovered.value.toUpperCase())) return null;

	// The chain `a.b.c` around the hovered part.
	let first = at;
	while (
		first >= 2 &&
		statement[first - 1].kind === 'punct' &&
		statement[first - 1].value === '.' &&
		isWord(statement[first - 2])
	)
		first -= 2;
	let last = at;
	while (
		last + 2 < statement.length &&
		statement[last + 1].kind === 'punct' &&
		statement[last + 1].value === '.' &&
		isWord(statement[last + 2])
	)
		last += 2;
	const chain = [];
	for (let i = first; i <= last; i += 2) chain.push(unquoteIdentifier(statement[i].value));
	const k = (at - first) / 2;
	const from = hovered.start;
	const to = hovered.end;

	const ctes = cteNames(statement);
	// A reference to a CTE or a derived table is not a table of the catalog.
	const refs = tableRefs(statement)
		.map((r) => ({
			...r,
			path: r.path.map(unquoteIdentifier),
			alias: unquoteIdentifier(r.alias)
		}))
		.map((r) => ({
			...r,
			cte: r.path.length === 1 && ctes.has(r.path[0].toLowerCase()),
			derived: r.path.length === 0
		}));

	// Hovering the table name where it is written, or its alias.
	for (const r of refs) {
		const atName = r.from <= hovered.start && hovered.end === r.to && last === at;
		if (atName || (r.aliasFrom >= 0 && r.aliasFrom === hovered.start)) {
			if (r.cte || r.derived) return null;
			return { kind: 'table', table: { path: r.path, alias: r.alias }, from, to };
		}
		if (r.from <= hovered.start && hovered.end <= r.to) return null; // a schema part
	}
	// The name after `AS` or before `(` is an alias or a function.
	if (upper(statement[first - 1]) === 'AS') return null;
	if (statement[last + 1]?.kind === 'punct' && statement[last + 1].value === '(') return null;
	if (refs.some((r) => r.aliasFrom >= 0 && r.aliasFrom === statement[first].start)) return null;

	const real = refs.filter((r) => !r.derived);
	const plain = (r: (typeof refs)[number]): StatementTable => ({ path: r.path, alias: r.alias });

	if (chain.length >= 2 && k <= chain.length - 1) {
		const qualifier = chain.slice(0, k === chain.length - 1 ? -1 : k + 1);
		if (k < chain.length - 1) {
			// `alias.col` hovered on the alias, or `orders.id` on the table.
			if (qualifier.length !== 1) return null;
			const hits = refs.filter((r) => sameName(r.alias, qualifier[0]));
			if (hits.length !== 1 || hits[0].cte || hits[0].derived) return null;
			return { kind: 'table', table: plain(hits[0]), from, to };
		}
		let hits = qualifier.length === 1 ? refs.filter((r) => sameName(r.alias, qualifier[0])) : [];
		if (hits.length === 0) hits = refs.filter((r) => samePathOf(r.path, qualifier));
		if (hits.length === 0 && qualifier.length === 1 && ctes.has(qualifier[0].toLowerCase()))
			return null;
		// One table, however many times the statement names it by that path.
		if (
			hits.length === 0 ||
			hits.some((r) => r.cte || r.derived) ||
			!hits.every((r) => samePathOf(r.path, hits[0].path))
		)
			return null;
		return { kind: 'column', name: chain[k], tables: [plain(hits[0])], qualified: true, from, to };
	}

	if (chain.length !== 1) return null;
	// A name the select list gave (`price AS amount ... ORDER BY amount`).
	const tableAliasStarts = new Set(refs.filter((r) => r.aliasFrom >= 0).map((r) => r.aliasFrom));
	if (asNames(statement, tableAliasStarts).has(chain[0].toLowerCase())) return null;
	// An unqualified column: only in a statement with one SELECT, no CTE and no
	// derived table, where the names it could mean are all in the catalog.
	const selects = statement.filter((t) => upper(t) === 'SELECT').length;
	if (selects !== 1 || ctes.size > 0 || refs.some((r) => r.derived || r.cte) || real.length === 0)
		return null;
	return {
		kind: 'column',
		name: chain[0],
		tables: real.map(plain),
		qualified: false,
		from,
		to
	};
}
