// Engine and dialect reads for the workbench (#24). Nothing here hard-codes an
// engine name: the dialect, formatter language and CodeMirror base all come
// from the API.
import { apiErrorMessage, client } from '#lib/api/client.js';
import { m } from '#lib/paraglide/messages.js';
import type { components } from '#lib/api/schema.js';
import {
	Cassandra,
	ClickHouse,
	Doris,
	Dremio,
	DuckDB,
	MariaSQL,
	MSSQL,
	MySQL,
	Oracle,
	PLSQL,
	PostgreSQL,
	Presto,
	SQLite,
	StarRocks,
	StandardSQL,
	Trino,
	type SQLDialect
} from '@maltzsama/lang-sql';

export type Engine = components['schemas']['Engine'];
export type WorkspaceEngine = components['schemas']['WorkspaceEngine'];
export type EngineDialect = components['schemas']['EngineDialect'];
export type EngineCapabilities = components['schemas']['EngineCapabilities'];
export type Dialect = components['schemas']['Dialect'];
export type DialectFunction = components['schemas']['DialectFunction'];
export type WorkspaceTarget = components['schemas']['WorkspaceTarget'];

export class EngineRequestError extends Error {
	constructor(
		message: string,
		readonly status?: number
	) {
		super(message);
		this.name = 'EngineRequestError';
	}
}

const enginesCache = new Map<string, Promise<Engine[]>>();
const dialectCache = new Map<string, Promise<Dialect>>();
const bindingFunctionsCache = new Map<
	string,
	{ at: number; promise: Promise<DialectFunction[] | null> }
>();
// An engine's catalog changes rarely; five minutes keeps the editor from
// missing functions added after the first lookup without hammering the API.
const BINDING_FUNCTIONS_TTL = 5 * 60_000;

export function clearEnginesCache(): void {
	enginesCache.clear();
	dialectCache.clear();
	bindingFunctionsCache.clear();
}

function fail(error: unknown, status: number | undefined, fallback: string): never {
	throw new EngineRequestError(apiErrorMessage(error, fallback), status);
}

/** Engines the caller may see, ordered by name. */
export function loadEngines(): Promise<Engine[]> {
	const key = 'engines';
	const hit = enginesCache.get(key);
	if (hit) return hit;
	const pending = client
		.GET('/engines')
		.then(({ data, error, response }) => {
			if (error || !data) fail(error, response?.status, 'Failed to load engines');
			return data;
		})
		.catch((error) => {
			enginesCache.delete(key);
			throw error;
		});
	enginesCache.set(key, pending);
	return pending;
}

/**
 * The engines of a workspace's targets, for its members: `GET /engines` lists
 * only the caller's own. Not cached, like the targets they belong to.
 */
export async function loadWorkspaceEngines(workspaceId: string): Promise<WorkspaceEngine[]> {
	const { data, error, response } = await client.GET('/workspaces/{id}/engines', {
		params: { path: { id: workspaceId } }
	});
	if (error || !data) fail(error, response?.status, 'Failed to load engines');
	return data;
}

/**
 * The connected engine's own function catalog for a binding, introspected at
 * runtime and cached per binding (#788). Resolves to null when it is
 * unavailable (an engine with no catalog, or the engine is down).
 */
export function loadBindingFunctions(
	workspaceId: string,
	catalogId: string,
	bindingId: string,
	options: { signal?: AbortSignal } = {}
): Promise<DialectFunction[] | null> {
	const key = `${workspaceId}:${catalogId}:${bindingId}`;
	if (!options.signal) {
		const hit = bindingFunctionsCache.get(key);
		if (hit && Date.now() - hit.at < BINDING_FUNCTIONS_TTL) return hit.promise;
	}
	const pending = client
		.GET('/workspaces/{id}/metadata/functions', {
			params: {
				path: { id: workspaceId },
				query: { catalog_id: catalogId, binding_id: bindingId || undefined }
			},
			signal: options.signal
		})
		.then(({ data, error }) => {
			if (error || !data) {
				throw new EngineRequestError(apiErrorMessage(error, m.functions_panel_failed()));
			}
			return data;
		})
		.catch((error) => {
			// Do not evict a newer retry when an older request settles late.
			if (bindingFunctionsCache.get(key)?.promise === pending) bindingFunctionsCache.delete(key);
			throw error;
		});
	if (!options.signal) bindingFunctionsCache.set(key, { at: Date.now(), promise: pending });
	return pending;
}

/** Forces the next function lookup for a binding to issue a new request. */
export function invalidateBindingFunctions(
	workspaceId: string,
	catalogId: string,
	bindingId: string
): void {
	bindingFunctionsCache.delete(`${workspaceId}:${catalogId}:${bindingId}`);
}

export function loadDialect(name: string): Promise<Dialect> {
	const hit = dialectCache.get(name);
	if (hit) return hit;
	const pending = client
		.GET('/dialects/{name}', { params: { path: { name } } })
		.then(({ data, error, response }) => {
			if (error || !data) fail(error, response?.status, 'Failed to load the dialect');
			return data;
		})
		.catch((error) => {
			dialectCache.delete(name);
			throw error;
		});
	dialectCache.set(name, pending);
	return pending;
}

// `codemirror_base` is the @maltzsama/lang-sql dialect name reported by the
// engine adapter. Unknown values fall back to StandardSQL.
const CODEMIRROR_DIALECTS: Record<string, SQLDialect> = {
	StandardSQL,
	PostgreSQL,
	MySQL,
	MariaSQL,
	MSSQL,
	PLSQL,
	SQLite,
	Cassandra,
	Trino,
	ClickHouse,
	Oracle,
	Presto,
	StarRocks,
	Doris,
	Dremio,
	DuckDB
};

export function codemirrorDialect(name: string | undefined | null): SQLDialect {
	if (!name) return StandardSQL;
	return CODEMIRROR_DIALECTS[name] ?? StandardSQL;
}
