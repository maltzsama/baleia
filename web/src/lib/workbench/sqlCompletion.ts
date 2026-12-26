// Workbench autocomplete (#383): what fits at the cursor (sqlContext.ts) decides
// the source. Tables and columns come from the stored metadata of the tab's
// catalog, never from the engine; options are matched by prefix and ranked by
// kind, so a column of a table in the statement beats a function or keyword.
import type {
	Completion,
	CompletionContext,
	CompletionResult,
	CompletionSource
} from '@codemirror/autocomplete';
import type { EditorState } from '@codemirror/state';
import type { EditorView } from '@codemirror/view';
import { keywordCompletionSource, type SQLDialect } from '@maltzsama/lang-sql';
import { m } from '#lib/paraglide/messages.js';
import { plural } from '#lib/i18n/plural.js';
import { formatRelativeTime } from '#lib/util/time.js';
import { startsWithFolded } from '#lib/search/fold.js';
import { loadBindingFunctions, type DialectFunction } from '#lib/engines/client.js';
import {
	joinSuggestions,
	loadNamespaces,
	loadTable,
	loadTables,
	popularTables,
	searchMetadata,
	type JoinSuggestion,
	type MetadataColumn,
	type MetadataTableSummary
} from '#lib/metadata/client.js';
import { sqlContextAt, type SqlContext, type StatementTable } from './sqlContext';

/** What the active tab runs against. */
export type CompletionScope = {
	workspaceId: string;
	catalogId: string;
	bindingId: string;
	/** The catalog's name on the engine, for `catalog.schema.table`. */
	engineCatalog: string;
	/** Namespace levels before a table name (Trino: 1, a flat engine: 0). */
	namespaceDepth: number;
	/** The tab's schema, dot-separated; empty when the engine default applies. */
	schema: string;
	dialect: string;
	cmDialect: SQLDialect;
	upperCase: boolean;
};

// Group order in the list, best first.
const RANK = {
	join: 0,
	column: 1,
	table: 2,
	namespace: 3,
	otherTable: 4,
	function: 5,
	keyword: 6
} as const;
type Group = keyof typeof RANK;
type Option = Completion & { group: Group; popularity?: number };

const STATEMENT_KEYWORDS = new Set([
	'SELECT',
	'WITH',
	'INSERT',
	'UPDATE',
	'DELETE',
	'MERGE',
	'CREATE',
	'ALTER',
	'DROP',
	'SHOW',
	'DESCRIBE',
	'EXPLAIN',
	'VALUES',
	'CALL',
	'USE',
	'SET',
	'GRANT',
	'REVOKE'
]);

// Where an engine's keywords differ from those of its CodeMirror base, keyed by
// dialect: `add` is what the engine reads and the base lacks, `drop` starts
// statements the engine refuses.
const KEYWORD_CHANGES: Record<string, { statements: string[]; add: string[]; drop: string[] }> = {
	sqe: {
		statements: ['TRUNCATE', 'ANALYZE', 'COMMENT'],
		add: [
			...['BRANCH', 'CATALOGS', 'COLUMNS', 'FIELD', 'FIELDS', 'FUNCTIONS', 'IDENTIFIER'],
			...['INCREMENTAL', 'MATCHED', 'MSCK', 'PARTITIONED', 'PARTITIONS', 'PROPERTIES', 'REPAIR'],
			...['SCHEMAS', 'SNAPSHOT', 'STATS', 'SYSTEM_TIME', 'TABLES', 'TAG', 'TBLPROPERTIES'],
			'VIEWS'
		],
		drop: [
			...['ATTACH', 'COPY', 'DETACH', 'FORCE', 'GRANT', 'INSTALL', 'LOAD', 'PIVOT_WIDER'],
			...['PRAGMA', 'REVOKE', 'SUMMARIZE', 'VACUUM']
		]
	}
};

// Names that must be quoted to be read as identifiers.
const RESERVED = new Set([
	...STATEMENT_KEYWORDS,
	'ALL',
	'AND',
	'AS',
	'BY',
	'CASE',
	'DISTINCT',
	'ELSE',
	'END',
	'FROM',
	'GROUP',
	'HAVING',
	'IN',
	'IS',
	'JOIN',
	'LIMIT',
	'NOT',
	'NULL',
	'ON',
	'OR',
	'ORDER',
	'TABLE',
	'THEN',
	'UNION',
	'WHEN',
	'WHERE'
]);

/** `name` as an identifier in SQL, quoted when it has to be. */
export function identifier(name: string, dialect: SQLDialect): string {
	if (/^[A-Za-z_][\w$]*$/.test(name) && !RESERVED.has(name.toUpperCase())) return name;
	const open = dialect.spec.identifierQuotes?.[0] ?? '"';
	const close = open === '[' ? ']' : open;
	return `${open}${name.split(close).join(close + close)}${close}`;
}

const lower = (value: string) => value.toLowerCase();
const samePath = (a: string[], b: string[]) =>
	a.length === b.length && a.every((part, i) => lower(part) === lower(b[i]));

/** Every table of a namespace (bounded), from the cached metadata pages. */
async function tablesIn(scope: CompletionScope, namespace: string[]) {
	const out: MetadataTableSummary[] = [];
	let cursor: string | undefined;
	for (let page = 0; page < 10; page++) {
		const result = await loadTables(scope.workspaceId, scope.catalogId, namespace, cursor, 500);
		out.push(...result.items);
		if (!result.next_cursor) break;
		cursor = result.next_cursor;
	}
	return out;
}

const schemaPath = (scope: CompletionScope) =>
	scope.namespaceDepth > 0 && scope.schema ? scope.schema.split('.') : [];

/** Table id -> popularity score in the workspace, best effort (#562). */
async function popularScores(workspaceId: string): Promise<Map<string, number>> {
	const out = new Map<string, number>();
	try {
		for (const row of await popularTables(workspaceId, 50)) out.set(row.table_id, row.score);
	} catch {
		// Ranking only: the metadata list still works without it.
	}
	return out;
}

/** Drops a leading engine catalog name from a qualified path. */
function withoutCatalog(scope: CompletionScope, path: string[]): string[] | null {
	if (path.length <= scope.namespaceDepth) return path;
	if (path.length === scope.namespaceDepth + 1 && lower(path[0]) === lower(scope.engineCatalog))
		return path.slice(1);
	return null;
}

/** The metadata of a table named in the statement, or null if unknown. */
export async function resolveTable(scope: CompletionScope, table: StatementTable) {
	if (table.path.length === 0) return null;
	const name = table.path[table.path.length - 1];
	const qualifier = withoutCatalog(scope, table.path.slice(0, -1));
	if (!qualifier) return null;
	const namespace = qualifier.length > 0 ? qualifier : schemaPath(scope);
	if (namespace.length !== scope.namespaceDepth) return null;
	const tables = await tablesIn(scope, namespace);
	const hit =
		tables.find((t) => t.name === name) ?? tables.find((t) => lower(t.name) === lower(name));
	return hit ? { summary: hit, namespace } : null;
}

async function columnsOf(scope: CompletionScope, table: StatementTable) {
	const resolved = await resolveTable(scope, table);
	if (!resolved) return null;
	const detail = await loadTable(
		scope.workspaceId,
		resolved.summary.id,
		scope.bindingId || undefined
	);
	return { name: resolved.summary.name, namespace: resolved.namespace, columns: detail.columns };
}

function info(title: string, type: string, lines: string[]): () => Node {
	return () => {
		const root = document.createElement('div');
		root.className = 'cm-baleia-info';
		const head = document.createElement('div');
		head.className = 'cm-baleia-info-head';
		const name = document.createElement('strong');
		name.textContent = title;
		head.append(name);
		if (type) {
			const kind = document.createElement('span');
			kind.className = 'cm-baleia-info-type';
			kind.textContent = type;
			head.append(kind);
		}
		root.append(head);
		for (const line of lines.filter(Boolean)) {
			const p = document.createElement('p');
			p.textContent = line;
			root.append(p);
		}
		return root;
	};
}

const columnType = (column: MetadataColumn) => column.display_type || column.native_type;

function columnOption(
	scope: CompletionScope,
	column: MetadataColumn,
	tables: string[],
	group: Group = 'column'
): Option {
	return {
		label: column.name,
		apply: identifier(column.name, scope.cmDialect),
		type: 'property',
		detail: columnType(column),
		info: info(column.name, columnType(column), [
			m.workbench_completion_column_of({ tables: tables.join(', ') }),
			column.doc?.description || column.comment || ''
		]),
		group
	};
}

function tableKind(kind: MetadataTableSummary['kind']): string {
	if (kind === 'view') return m.workbench_completion_view();
	if (kind === 'materialized_view') return m.workbench_completion_materialized_view();
	return m.workbench_completion_table();
}

function tableOption(
	scope: CompletionScope,
	table: MetadataTableSummary,
	namespace: string[],
	qualify: boolean,
	popularity: Map<string, number>
): Option {
	const schema = namespace.join('.');
	const name = identifier(table.name, scope.cmDialect);
	return {
		label: table.name,
		apply: qualify
			? [...namespace.map((part) => identifier(part, scope.cmDialect)), name].join('.')
			: name,
		type: table.kind === 'table' ? 'class' : 'interface',
		detail: schema,
		info: info(table.name, tableKind(table.kind), [
			schema ? m.workbench_completion_in_schema({ schema }) : '',
			table.comment ?? ''
		]),
		group: qualify ? 'otherTable' : 'table',
		popularity: popularity.get(table.id) ?? 0
	};
}

function namespaceOption(scope: CompletionScope, path: string[]): Option {
	const name = path[path.length - 1];
	return {
		label: name,
		apply: identifier(name, scope.cmDialect),
		type: 'namespace',
		detail: m.workbench_completion_schema(),
		group: 'namespace'
	};
}

/** The engine's functions: those used as a table, or all the others. */
async function functionOptions(scope: CompletionScope, asTable = false): Promise<Option[]> {
	// The connected engine's own catalog (introspected at runtime, #788).
	let refs: DialectFunction[] = [];
	try {
		refs = (await loadBindingFunctions(scope.workspaceId, scope.catalogId, scope.bindingId)) ?? [];
	} catch {
		// Function metadata is best effort for autocomplete; other completion
		// sources must remain available when the engine catalog is unavailable.
	}
	const seen = new Set<string>();
	const out: Option[] = [];
	const wanted = refs.filter((ref) => (ref.kind === 'table') === asTable);
	for (const ref of wanted.sort((a, b) => lower(a.name).localeCompare(lower(b.name)))) {
		if (seen.has(lower(ref.name))) continue;
		seen.add(lower(ref.name));
		const label = scope.upperCase ? ref.name.toUpperCase() : ref.name;
		out.push({
			label,
			type: 'function',
			// The signature is the inline detail (#790); the kind is the fallback
			// when the engine exposes no signature.
			detail: ref.signature || functionKind(ref.kind),
			apply: applyCall(label, ref.call ?? true),
			info: info(label, ref.signature ?? functionKind(ref.kind), [ref.description ?? '']),
			group: 'function'
		});
	}
	return out;
}

/** The API kind as user-facing text; API values stay for comparisons. */
function functionKind(kind: string | undefined): string {
	if (kind === 'aggregate') return m.workbench_completion_kind_aggregate();
	if (kind === 'window') return m.workbench_completion_kind_window();
	if (kind === 'operator') return m.workbench_completion_kind_operator();
	if (kind === 'table') return m.workbench_completion_kind_table();
	return m.workbench_completion_function();
}

/** Inserts `name()` with the cursor between the parentheses. */
function applyCall(name: string, call = true) {
	return (view: EditorView, _completion: Completion, from: number, to: number) => {
		if (!call) {
			view.dispatch({
				changes: { from, to, insert: name },
				selection: { anchor: from + name.length },
				userEvent: 'input.complete'
			});
			return;
		}
		const hasParen = view.state.sliceDoc(to, to + 1) === '(';
		const insert = hasParen ? name : `${name}()`;
		view.dispatch({
			changes: { from, to, insert },
			selection: { anchor: from + name.length + 1 },
			userEvent: 'input.complete'
		});
	};
}

async function keywordOptions(
	scope: CompletionScope,
	context: CompletionContext,
	statementStart: boolean
): Promise<Option[]> {
	// Keywords come from the CodeMirror dialect (the language mode owns them,
	// not the API): no per-engine keyword list is shipped anymore.
	const result = await keywordCompletionSource(scope.cmDialect, scope.upperCase)(context);
	const words: Completion[] = result?.options ? [...result.options] : [];
	const changes = KEYWORD_CHANGES[scope.dialect];
	const statements = new Set([...STATEMENT_KEYWORDS, ...(changes?.statements ?? [])]);
	// Every statement keyword, also those the dialect's list lacks (SHOW on StandardSQL).
	const have = new Set(words.map((word) => word.label.toUpperCase()));
	for (const keyword of [...(statementStart ? statements : []), ...(changes?.add ?? [])]) {
		if (!have.has(keyword))
			words.push({ label: scope.upperCase ? keyword : lower(keyword), type: 'keyword' });
	}
	const dropped = new Set(changes?.drop);
	return words
		.filter((word) => !dropped.has(word.label.toUpperCase()))
		.filter((word) => !statementStart || statements.has(word.label.toUpperCase()))
		.map((word) => ({ label: word.label, type: word.type, group: 'keyword' as const }));
}

/** Options for a table position: `FROM |`, `JOIN sch|`, `FROM schema.|`, from
 *  the tab's catalog alone. The cross-schema matches are a second, delayed
 *  source (#1186) so they never hold these back. */
async function localTableOptions(
	scope: CompletionScope,
	ctx: SqlContext,
	popularity: Promise<Map<string, number>>
): Promise<Option[]> {
	const qualifier = withoutCatalog(scope, ctx.qualifier);
	// `catalog.` lists that catalog's top-level namespaces.
	if (
		ctx.qualifier.length === 1 &&
		scope.namespaceDepth > 0 &&
		lower(ctx.qualifier[0]) === lower(scope.engineCatalog)
	) {
		const list = await loadNamespaces(scope.workspaceId, scope.catalogId, []);
		return list.items.map((item) => namespaceOption(scope, item.path));
	}
	if (!qualifier) return [];
	if (qualifier.length > 0) {
		if (qualifier.length < scope.namespaceDepth) {
			const list = await loadNamespaces(scope.workspaceId, scope.catalogId, qualifier);
			return list.items.map((item) => namespaceOption(scope, item.path));
		}
		const tables = await tablesIn(scope, qualifier);
		const popular = await popularity;
		return tables.map((table) => tableOption(scope, table, qualifier, false, popular));
	}

	const home = schemaPath(scope);
	const [popular, tables] = await Promise.all([
		popularity,
		home.length === scope.namespaceDepth
			? tablesIn(scope, home)
			: Promise.resolve<MetadataTableSummary[]>([])
	]);
	const out: Option[] = tables.map((table) => tableOption(scope, table, home, false, popular));
	if (scope.namespaceDepth > 0) {
		const list = await loadNamespaces(scope.workspaceId, scope.catalogId, []);
		out.push(...list.items.map((item) => namespaceOption(scope, item.path)));
	}
	return out;
}

/** Tables of other schemas whose names start with the prefix, inserted
 *  qualified. They arrive after the debounce and the remote search (#1186). */
async function crossSchemaTableOptions(
	scope: CompletionScope,
	ctx: SqlContext,
	signal: AbortSignal,
	popularity: Promise<Map<string, number>>
): Promise<Option[]> {
	// Only names that start with the prefix are used below, so the server is
	// asked for just those: it skips typo matching, which is the costly part.
	const hits = await searchMetadata(scope.workspaceId, ctx.prefix, {
		kind: 'table',
		catalogId: scope.catalogId,
		match: 'prefix',
		limit: 50,
		signal
	});
	const popular = await popularity;
	const home = schemaPath(scope);
	const byName = (a: string[], b: string[]) =>
		a.join('.').localeCompare(b.join('.'), undefined, { numeric: true });
	const others = hits
		.filter((hit) => startsWithFolded(hit.table, ctx.prefix) && !samePath(hit.namespace, home))
		.sort((a, b) => a.table.localeCompare(b.table) || byName(a.namespace, b.namespace));
	return others.map((hit) =>
		tableOption(
			scope,
			{ id: hit.table_id, name: hit.table, kind: 'table' },
			hit.namespace,
			true,
			popular
		)
	);
}

/** Options for a column position; a qualifier picks one table of the statement. */
async function columnOptions(scope: CompletionScope, ctx: SqlContext): Promise<Option[] | null> {
	if (ctx.qualifier.length > 0) {
		const q = ctx.qualifier;
		const table =
			q.length === 1
				? (ctx.tables.find((t) => lower(t.alias) === lower(q[0])) ??
					ctx.tables.find(
						(t) => t.path.length > 0 && lower(t.path[t.path.length - 1]) === lower(q[0])
					))
				: ctx.tables.find((t) => t.path.length >= q.length && samePath(t.path.slice(-q.length), q));
		// An unknown qualifier gets nothing rather than some other table's columns.
		if (!table) return null;
		const resolved = await columnsOf(scope, table).catch(() => null);
		if (!resolved) return null;
		return resolved.columns.map((column) => columnOption(scope, column, [resolved.name]));
	}

	const byName = new Map<string, { column: MetadataColumn; tables: string[] }>();
	const resolved = await Promise.all(
		ctx.tables.map((table) => columnsOf(scope, table).catch(() => null))
	);
	for (const table of resolved) {
		if (!table) continue;
		for (const column of table.columns) {
			const entry = byName.get(lower(column.name));
			if (entry) entry.tables.push(table.name);
			else byName.set(lower(column.name), { column, tables: [table.name] });
		}
	}
	return [...byName.values()].map(({ column, tables }) => columnOption(scope, column, tables));
}

/** The join conditions the workspace used between the JOINed table and the
 * ones already in the statement (#555), inserted with the statement's current
 * aliases. */
async function joinOptions(
	scope: CompletionScope,
	ctx: SqlContext,
	signal: AbortSignal
): Promise<Option[]> {
	const joinOn = ctx.joinOn;
	if (!joinOn) return [];
	const joined = await resolveTable(scope, joinOn.joined).catch(() => null);
	if (!joined) return [];
	const out: Option[] = [];
	for (const other of joinOn.others) {
		const left = await resolveTable(scope, other).catch(() => null);
		if (!left) continue;
		const suggestions = await joinSuggestions(
			scope.workspaceId,
			left.summary.id,
			joined.summary.id,
			signal
		).catch(() => []);
		for (const suggestion of suggestions) {
			const text =
				`${identifier(other.alias, scope.cmDialect)}.${identifier(suggestion.left_column, scope.cmDialect)}` +
				` = ${identifier(joinOn.joined.alias, scope.cmDialect)}.${identifier(suggestion.right_column, scope.cmDialect)}`;
			out.push({
				label: text,
				apply: text,
				type: suggestion.source === 'foreign_key' ? 'text' : 'property',
				detail: joinDetail(suggestion),
				info: joinInfo(suggestion),
				group: 'join'
			});
		}
	}
	return out;
}

function joinDetail(suggestion: JoinSuggestion): string {
	if (suggestion.source === 'foreign_key') return m.workbench_completion_join_foreign_key();
	return plural(
		suggestion.use_count,
		m.workbench_completion_join_used_one,
		m.workbench_completion_join_used_other
	);
}

function joinInfo(suggestion: JoinSuggestion): () => Node {
	return info(m.workbench_completion_join_condition(), joinDetail(suggestion), [
		suggestion.last_used_at
			? m.workbench_completion_join_last_used({
					time: formatRelativeTime(suggestion.last_used_at)
				})
			: ''
	]);
}

/** Prefix match (ignoring case and accents), then group rank; exact matches first inside a group. */
function rank(options: Option[], prefix: string): Completion[] {
	const p = lower(prefix);
	const seen = new Set<string>();
	return options
		.filter((option) => startsWithFolded(option.label, prefix))
		.map((option, index) => ({ option, index }))
		.sort(
			(a, b) =>
				RANK[a.option.group] - RANK[b.option.group] ||
				Number(lower(b.option.label) === p) - Number(lower(a.option.label) === p) ||
				(b.option.popularity ?? 0) - (a.option.popularity ?? 0) ||
				a.index - b.index
		)
		.filter(({ option }) => {
			// One entry per label and detail. A keyword that is also a function
			// (COUNT) is offered once, as the function, which ranks first.
			const label = lower(option.label);
			const key = `${option.group}:${label}:${option.detail ?? ''}`;
			if (seen.has(key) || (option.group === 'keyword' && seen.has(`function:${label}`)))
				return false;
			seen.add(key);
			if (option.group === 'function') seen.add(`function:${label}`);
			return true;
		})
		.map(({ option }) => {
			const { group, ...completion } = option;
			void group;
			return completion;
		});
}

/** A delay that a newer keystroke can cut short. */
function debounce(ms: number, signal: AbortSignal): Promise<void> {
	return new Promise((resolve) => {
		const timer = setTimeout(resolve, ms);
		signal.addEventListener(
			'abort',
			() => {
				clearTimeout(timer);
				resolve();
			},
			{ once: true }
		);
	});
}

/** The ranked completion result, or null when nothing is left. */
function completionResult(ctx: SqlContext, options: Option[]): CompletionResult | null {
	const ranked = rank(options, ctx.prefix);
	if (ranked.length === 0) return null;
	return {
		from: ctx.from,
		options: ranked,
		filter: false,
		getMatch: () => (ctx.prefix ? [0, ctx.prefix.length] : [])
	};
}

/** What one completion event shares between its sources: the tokenized context
 *  and the popularity ranking, so neither is computed twice. */
type CompletionEvent = {
	state: EditorState;
	pos: number;
	dialect: string;
	context: Promise<SqlContext | null>;
	popularity?: Promise<Map<string, number>>;
};

/**
 * The workbench completion sources (#383), in the order the list shows them:
 * the local one answers from the tab's catalog alone, the cross-schema one
 * waits for the debounce and the remote search. CodeMirror renders the first
 * result while the second is in flight, so typing a table name never waits on
 * the remote search (#1186). `scope` reads the active tab's target.
 */
export function sqlCompletionSources(scope: () => CompletionScope | null): CompletionSource[] {
	let shared: CompletionEvent | null = null;

	function eventFor(current: CompletionScope, context: CompletionContext): CompletionEvent {
		if (
			shared &&
			shared.state === context.state &&
			shared.pos === context.pos &&
			shared.dialect === current.dialect
		)
			return shared;
		const event: CompletionEvent = {
			state: context.state,
			pos: context.pos,
			dialect: current.dialect,
			context: sqlContextAt(current.dialect, context.state.doc.toString(), context.pos)
		};
		shared = event;
		return event;
	}

	const popularityOf = (event: CompletionEvent, current: CompletionScope) =>
		(event.popularity ??= popularScores(current.workspaceId));

	const local: CompletionSource = async (context) => {
		const current = scope();
		if (!current?.workspaceId) return null;
		const controller = new AbortController();
		context.addEventListener('abort', () => controller.abort(), { onDocChange: true });

		const event = eventFor(current, context);
		const ctx = await event.context;
		if (!ctx || context.aborted) return null;
		const typing = ctx.prefix.length > 0 || ctx.qualifier.length > 0;
		if (!typing && !context.explicit && !ctx.joinOn) return null;

		let options: Option[] = [];
		try {
			switch (ctx.expect) {
				case 'statement':
					options = await keywordOptions(current, context, true);
					break;
				case 'keyword':
					options = await keywordOptions(current, context, false);
					break;
				case 'table':
					options = await localTableOptions(current, ctx, popularityOf(event, current));
					break;
				case 'column': {
					const columns = await columnOptions(current, ctx);
					if (ctx.qualifier.length > 0) {
						options = columns ?? [];
						break;
					}
					options = [
						...(await joinOptions(current, ctx, controller.signal)),
						...(columns ?? []),
						...(await functionOptions(current)),
						...(await keywordOptions(current, context, false))
					];
					break;
				}
			}
		} catch {
			// Aborted or the metadata is unavailable: nothing to suggest.
			return null;
		}
		if (context.aborted) return null;
		return completionResult(ctx, options);
	};

	const crossSchema: CompletionSource = async (context) => {
		const current = scope();
		if (!current?.workspaceId) return null;
		const controller = new AbortController();
		context.addEventListener('abort', () => controller.abort(), { onDocChange: true });

		const event = eventFor(current, context);
		const ctx = await event.context;
		if (!ctx || context.aborted) return null;
		if (ctx.expect !== 'table' || ctx.qualifier.length > 0 || ctx.prefix.length < 2) return null;
		if (current.namespaceDepth <= 0) return null;

		// Only the cross-schema matches pay the debounce (#1186).
		await debounce(200, controller.signal);
		if (controller.signal.aborted || context.aborted) return null;
		try {
			const options = await crossSchemaTableOptions(
				current,
				ctx,
				controller.signal,
				popularityOf(event, current)
			);
			return completionResult(ctx, options);
		} catch {
			// Aborted or the metadata is unavailable: the local options stand.
			return null;
		}
	};

	// Apart from the local source: the engine's catalog must not hold tables back.
	const tableFunctions: CompletionSource = async (context) => {
		const current = scope();
		if (!current?.workspaceId) return null;
		const ctx = await eventFor(current, context).context;
		if (!ctx || context.aborted) return null;
		if (ctx.expect !== 'table' || ctx.qualifier.length > 0) return null;
		if (!ctx.prefix && !context.explicit) return null;
		const options = await functionOptions(current, true);
		return context.aborted ? null : completionResult(ctx, options);
	};

	return [local, crossSchema, tableFunctions];
}
