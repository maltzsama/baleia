// Data policy administration (ADR 0028, #1146): a catalog's row filters and
// column masks, publishing them, the revisions and each engine's OPA state.
import { client } from '#lib/api/client.js';
import { listCatalogs, type CatalogSummary } from '#lib/catalogs/admin.js';
import { loadEngines } from '#lib/engines/client.js';
import type { components } from '#lib/api/schema.js';

export type DataPolicy = components['schemas']['DataPolicy'];
export type DataPolicySubject = components['schemas']['DataPolicySubject'];
export type DataPolicyKind = components['schemas']['DataPolicyKind'];
export type DataPolicyMode = components['schemas']['DataPolicyMode'];
export type DataPolicyTemplate = components['schemas']['DataPolicyTemplate'];
export type DataPolicyWrites = components['schemas']['DataPolicyWrites'];
export type DataPolicyWriteEffect = components['schemas']['DataPolicyWriteEffect'];
export type CatalogDataPolicies = components['schemas']['CatalogDataPolicies'];
export type DataPolicySharedWarehouse = components['schemas']['DataPolicySharedWarehouse'];
export type CreateDataPolicyRequest = components['schemas']['CreateDataPolicyRequest'];
export type DataPolicyDefinerView = components['schemas']['DataPolicyDefinerView'];
export type DataPolicyRevision = components['schemas']['DataPolicyRevision'];
export type DataPolicyProblem = components['schemas']['DataPolicyProblem'];
export type DataPolicyChanges = components['schemas']['DataPolicyChanges'];
export type DataPolicyCatalogChanges = components['schemas']['DataPolicyCatalogChanges'];
export type DataPolicyChange = components['schemas']['DataPolicyChange'];
export type DataPolicyPublished = components['schemas']['DataPolicyPublished'];
export type DataPolicyRevisionDetail = components['schemas']['DataPolicyRevisionDetail'];
export type DataPolicyStatus = components['schemas']['DataPolicyStatus'];
export type DataPolicyEngineState = components['schemas']['DataPolicyEngineState'];
export type DataPolicyPreview = components['schemas']['DataPolicyPreview'];
export type DataPolicyPreviewEffect = components['schemas']['DataPolicyPreviewEffect'];

type Result<T> = { data?: T; error?: unknown; response?: Response };

/**
 * A failed call. `body` is the API error body, so the page renders it through
 * the error catalog (FD7); `problems` lists why a publish was refused.
 */
export class DataPolicyError extends Error {
	constructor(
		readonly body: unknown,
		readonly status?: number
	) {
		super('data policy request failed');
		this.name = 'DataPolicyError';
	}

	get code(): string | undefined {
		return (this.body as { code?: string } | undefined)?.code;
	}

	get problems(): DataPolicyProblem[] {
		return (this.body as { problems?: DataPolicyProblem[] } | undefined)?.problems ?? [];
	}
}

function ok<T>(result: Result<T>): T {
	if (result.error !== undefined || result.data === undefined) {
		throw new DataPolicyError(result.error, result.response?.status);
	}
	return result.data;
}

// An empty error body leaves result.error undefined on a failed response, so
// the status decides too.
function done(result: Result<unknown>): void {
	if (result.error !== undefined || !result.response?.ok) {
		throw new DataPolicyError(result.error, result.response?.status);
	}
}

export async function listCatalogPolicies(catalogId: string): Promise<CatalogDataPolicies> {
	return ok(
		await client.GET('/catalogs/{id}/data-policies', { params: { path: { id: catalogId } } })
	);
}

/**
 * What the catalog's policies do for one subject, draft and published. It reads
 * no data (ADR 0031). `assumedGroups` are identity-provider groups to treat the
 * subject as a member of: their real membership is not read.
 */
export async function previewPolicies(
	catalogId: string,
	subject: DataPolicySubject,
	assumedGroups: readonly string[]
): Promise<DataPolicyPreview> {
	return ok(
		await client.POST('/catalogs/{id}/data-policies/preview', {
			params: { path: { id: catalogId } },
			body: { subject, assumed_groups: [...assumedGroups] }
		})
	);
}

export async function createPolicy(
	catalogId: string,
	body: CreateDataPolicyRequest
): Promise<DataPolicy> {
	return ok(
		await client.POST('/catalogs/{id}/data-policies', {
			params: { path: { id: catalogId } },
			body
		})
	);
}

export async function updatePolicy(
	id: string,
	body: CreateDataPolicyRequest & { version: number }
): Promise<DataPolicy> {
	return ok(await client.PUT('/data-policies/{id}', { params: { path: { id } }, body }));
}

export async function deletePolicy(id: string): Promise<void> {
	done(await client.DELETE('/data-policies/{id}', { params: { path: { id } } }));
}

/**
 * Publishes the catalog's draft. `review` is the one of the changes the person
 * read: the server refuses (concurrent_change) when the draft is no longer
 * those changes.
 */
export async function publishCatalog(
	catalogId: string,
	review?: string
): Promise<DataPolicyRevision> {
	return ok(
		await client.POST('/catalogs/{id}/data-policies/publish', {
			params: { path: { id: catalogId } },
			...(review === undefined ? {} : { body: { review } })
		})
	);
}

/** What publishing the catalog's draft would change. */
export async function getCatalogChanges(catalogId: string): Promise<DataPolicyChanges> {
	return ok(
		await client.GET('/catalogs/{id}/data-policies/changes', {
			params: { path: { id: catalogId } }
		})
	);
}

export async function listDefinerViews(catalogId: string): Promise<DataPolicyDefinerView[]> {
	return ok(
		await client.GET('/catalogs/{id}/data-policies/definer-views', {
			params: { path: { id: catalogId } }
		})
	);
}

export async function listRevisions(limit = 50): Promise<DataPolicyRevision[]> {
	return ok(await client.GET('/data-policies/revisions', { params: { query: { limit } } }));
}

export async function rollbackRevision(id: string, review?: string): Promise<DataPolicyRevision> {
	return ok(
		await client.POST('/data-policies/revisions/{id}/rollback', {
			params: { path: { id } },
			...(review === undefined ? {} : { body: { review } })
		})
	);
}

/** What a revision published, by catalog. */
export async function getRevision(id: string): Promise<DataPolicyRevisionDetail> {
	return ok(await client.GET('/data-policies/revisions/{id}', { params: { path: { id } } }));
}

/** What a revision changes against another one (the published one by default). */
export async function compareRevisions(id: string, against?: string): Promise<DataPolicyChanges> {
	return ok(
		await client.GET('/data-policies/revisions/{id}/changes', {
			params: { path: { id }, query: against ? { against } : {} }
		})
	);
}

/** Every catalog and policy a rollback to the revision would change. */
export async function previewRollback(id: string): Promise<DataPolicyChanges> {
	return ok(
		await client.GET('/data-policies/revisions/{id}/rollback-preview', {
			params: { path: { id } }
		})
	);
}

export async function getStatus(): Promise<DataPolicyStatus> {
	return ok(await client.GET('/data-policies/status'));
}

/** Catalogs per page; the API's maximum. */
const catalogPage = 200;

/**
 * Every catalog whose data policies the caller manages (FD9): the server
 * filters on the same `manage_data_policies` action the screens check, page
 * after page, so none past the first page is missed.
 */
export async function listManageableCatalogs(): Promise<CatalogSummary[]> {
	const out: CatalogSummary[] = [];
	for (let offset = 0; ; offset += catalogPage) {
		const page = await listCatalogs({
			action: 'manage_data_policies',
			limit: catalogPage,
			offset
		});
		out.push(...page.filter((c) => c.id));
		if (page.length < catalogPage) return out;
	}
}

/**
 * The CodeMirror base of the engine that enforces a catalog's policies (one
 * with data policies on among the catalog's bindings), for showing policy
 * SQL; null when it cannot be told, which highlights as standard SQL.
 */
export async function policyDialect(catalog: CatalogSummary | null): Promise<string | null> {
	if (!catalog) return null;
	try {
		const engines = await loadEngines();
		const bound = new Set((catalog.bindings ?? []).map((b) => b.engine.id));
		const candidates = engines.filter((engine) => bound.has(engine.id));
		const engine = candidates.find((e) => e.data_policies) ?? candidates[0];
		return engine?.dialect?.codemirror_base ?? null;
	} catch {
		return null;
	}
}
