// Pure helpers of the governance screens (ADR 0028, #1146): which policies
// name a subject, how a table's policies combine for writes, and the mask
// templates that only fill in an expression.
import type {
	DataPolicy,
	DataPolicySubject,
	DataPolicyTemplate,
	DataPolicyWriteEffect,
	DataPolicyWrites
} from './api';

/** A stable key of one subject reference: `user:<id>`, `group:<name>`, `everyone`. */
export function subjectKey(subject: DataPolicySubject): string {
	if (subject.everyone) return 'everyone';
	if (subject.user) return `user:${subject.user}`;
	if (subject.team) return `team:${subject.team}`;
	if (subject.service_account) return `service_account:${subject.service_account}`;
	if (subject.group !== undefined) return `group:${subject.group}`;
	return '';
}

/** The subject reference a key names (the inverse of subjectKey). */
export function subjectFromKey(key: string): DataPolicySubject | null {
	if (key === 'everyone') return { everyone: true };
	const at = key.indexOf(':');
	if (at < 1) return null;
	const kind = key.slice(0, at);
	const value = key.slice(at + 1);
	if (!value) return null;
	switch (kind) {
		case 'user':
			return { user: value };
		case 'team':
			return { team: value };
		case 'service_account':
			return { service_account: value };
		case 'group':
			return { group: value };
		default:
			return null;
	}
}

/** `schema.table`, how the screens name a table. */
export function tableLabel(policy: Pick<DataPolicy, 'schema' | 'table'>): string {
	return `${policy.schema}.${policy.table}`;
}

/**
 * A key that keeps schema and table apart: names may hold dots, so schema
 * `a.b` with table `c` and schema `a` with table `b.c` stay two tables.
 */
export function tableKey(policy: Pick<DataPolicy, 'schema' | 'table'>): string {
	return JSON.stringify([policy.schema, policy.table]);
}

/** One table's policies: filters before masks, then by column and priority. */
export type TableGroup = {
	key: string;
	label: string;
	schema: string;
	table: string;
	policies: DataPolicy[];
};

/** Policies grouped by table, tables sorted by name. */
export function groupByTable(policies: readonly DataPolicy[]): TableGroup[] {
	const groups = new Map<string, DataPolicy[]>();
	for (const policy of policies) {
		const key = tableKey(policy);
		groups.set(key, [...(groups.get(key) ?? []), policy]);
	}
	const kindOrder = (p: DataPolicy) => (p.kind === 'row_filter' ? 0 : 1);
	return [...groups.entries()]
		.map(([key, list]) => ({
			key,
			label: tableLabel(list[0]),
			schema: list[0].schema,
			table: list[0].table,
			policies: [...list].sort(
				(a, b) =>
					kindOrder(a) - kindOrder(b) ||
					(a.column ?? '').localeCompare(b.column ?? '') ||
					b.priority - a.priority ||
					a.name.localeCompare(b.name)
			)
		}))
		.sort((a, b) => a.label.localeCompare(b.label) || a.key.localeCompare(b.key));
}

const effectRank: Record<DataPolicyWriteEffect, number> = {
	checked: 0,
	visible_rows: 1,
	refused: 2
};

/**
 * What writes do on a table once several of its policies apply: each write
 * takes the most restrictive effect (ADR 0028, "Writes on policied tables").
 */
export function combineWrites(policies: readonly DataPolicy[]): DataPolicyWrites | null {
	if (policies.length === 0) return null;
	const ops = ['insert', 'update', 'delete', 'merge'] as const;
	const out = { ...policies[0].writes };
	for (const policy of policies.slice(1)) {
		for (const op of ops) {
			if (effectRank[policy.writes[op]] > effectRank[out[op]]) out[op] = policy.writes[op];
		}
	}
	return out;
}

/** Templates the mask editor offers; custom leaves the expression as typed. */
export const maskTemplates = ['null_value', 'constant', 'partial', 'sha256', 'custom'] as const;

export type MaskOptions = {
	/** The column's SQL type, for the null template. */
	type?: string;
	/** The constant template's value, as text. */
	value?: string;
	/** The partial template: how many characters stay. */
	keep?: number;
	/** The partial template: keep the first or the last characters. */
	from?: 'start' | 'end';
};

// Always quoted: a column may be named after a reserved word (`order`).
function quoteIdentifier(column: string): string {
	return `"${column.replaceAll('"', '""')}"`;
}

function quoteString(value: string): string {
	return `'${value.replaceAll("'", "''")}'`;
}

/**
 * Only a type written as words, numbers, commas and balanced parentheses is put
 * into CAST (`decimal(10, 2)`, `array(varchar)`, `row(a bigint, b varchar)`);
 * anything else falls back. No quote, operator or statement separator can get
 * through, and the parentheses never close before they open, so the type
 * stays inside the CAST call.
 */
function safeType(type: string | undefined): string {
	const trimmed = (type ?? '').trim();
	if (!/^[a-zA-Z][a-zA-Z0-9_ ,()]*$/.test(trimmed) || /\(\s*\)/.test(trimmed)) return 'VARCHAR';
	let depth = 0;
	for (const char of trimmed) {
		if (char === '(') depth++;
		if (char === ')' && --depth < 0) return 'VARCHAR';
	}
	return depth === 0 ? trimmed.toUpperCase() : 'VARCHAR';
}

/**
 * The expression a mask template fills in for a column. The result is an
 * ordinary expression in the restricted language: the server checks it like
 * any other, and the column's type must match (the partial and sha256
 * templates are for character columns).
 */
export function maskExpression(
	template: Exclude<DataPolicyTemplate, 'custom'>,
	column: string,
	options: MaskOptions = {}
): string {
	const col = quoteIdentifier(column);
	switch (template) {
		case 'null_value':
			return `CAST(NULL AS ${safeType(options.type)})`;
		case 'constant':
			return quoteString(options.value ?? '***');
		case 'partial': {
			const keep = Math.max(1, Math.floor(options.keep ?? 4));
			return options.from === 'end'
				? `concat('***', substr(${col}, -${keep}))`
				: `concat(substr(${col}, 1, ${keep}), '***')`;
		}
		case 'sha256':
			return `to_hex(sha256(to_utf8(${col})))`;
	}
}

/**
 * The options a saved mask expression was generated with, when it is exactly
 * what `template` generates for `column`; null when it was written by hand or
 * edited since. Regenerating and comparing is the test, so a look-alike never
 * passes.
 */
export function matchMaskTemplate(
	template: Exclude<DataPolicyTemplate, 'custom'>,
	column: string,
	expression: string
): MaskOptions | null {
	const text = expression.trim();
	let options: MaskOptions | null = null;
	switch (template) {
		case 'sha256':
			options = {};
			break;
		case 'null_value': {
			const found = /^CAST\(NULL AS (.+)\)$/.exec(text);
			if (found) options = { type: found[1] };
			break;
		}
		case 'constant': {
			const found = /^'((?:[^']|'')*)'$/.exec(text);
			if (found) options = { value: found[1].replaceAll("''", "'") };
			break;
		}
		case 'partial': {
			const end = /^concat\('\*\*\*', substr\(.+, -(\d+)\)\)$/.exec(text);
			const start = /^concat\(substr\(.+, 1, (\d+)\), '\*\*\*'\)$/.exec(text);
			if (end) options = { keep: Number(end[1]), from: 'end' };
			else if (start) options = { keep: Number(start[1]), from: 'start' };
			break;
		}
	}
	return options && maskExpression(template, column, options) === text ? options : null;
}
