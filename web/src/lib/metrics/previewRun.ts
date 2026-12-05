// The run behind a metric preview (#1270). The preview is an ordinary
// execution: it runs with the caller's own access, follows the workload rules,
// can be cancelled and is listed in History. This module only starts, watches
// and reads it.
import { apiErrorMessage, client } from '#lib/api/client.js';
import { m } from '#lib/paraglide/messages.js';
import type { components } from '#lib/api/schema.js';

export type ExecutionStatus = components['schemas']['Execution']['status'];
export type PreviewTarget = { binding_id: string } | { catalog_id: string };

/** Rows a preview reads: one value, or the first periods of a series. */
export const PREVIEW_ROWS = 100;

export const TERMINAL: ReadonlySet<string> = new Set(['finished', 'failed', 'cancelled']);

export class PreviewRunError extends Error {
	constructor(
		message: string,
		readonly code: string
	) {
		super(message);
		this.name = 'PreviewRunError';
	}
}

/** Starts the run; the answer is the execution id, whatever state it is in. */
export async function startRun(
	workspaceId: string,
	sql: string,
	target: PreviewTarget
): Promise<string> {
	const { data, error } = await client.POST('/workspaces/{id}/executions', {
		params: { path: { id: workspaceId } },
		body: { workspace_id: workspaceId, sql, target }
	});
	if (error || !data) {
		const body = error as { code?: string } | undefined;
		throw new PreviewRunError(
			apiErrorMessage(error, m.metrics_preview_start_failed()),
			body?.code ?? 'internal'
		);
	}
	return data.id;
}

export async function runStatus(workspaceId: string, id: string): Promise<ExecutionStatus> {
	const { data, error } = await client.GET('/workspaces/{id}/executions/{execution_id}', {
		params: { path: { id: workspaceId, execution_id: id } }
	});
	if (error || !data) throw new Error('poll');
	return data.status;
}

/**
 * Why a run failed without a statement to say so: admission refuses a run (a
 * full queue, a wait that timed out) before any statement exists.
 */
export async function runFailure(
	workspaceId: string,
	id: string
): Promise<{ code: string; error_native?: string }> {
	const { data } = await client.GET('/workspaces/{id}/executions/{execution_id}', {
		params: { path: { id: workspaceId, execution_id: id } }
	});
	return { code: data?.error_code ?? 'query_failed' };
}

/** Asks the engine to stop the run. A run that already ended answers anyway. */
export async function cancelRun(workspaceId: string, id: string): Promise<void> {
	const { error } = await client.POST('/workspaces/{id}/executions/{execution_id}/cancel', {
		params: { path: { id: workspaceId, execution_id: id } }
	});
	if (error) throw new Error(apiErrorMessage(error, m.metrics_preview_cancel_failed()));
}

export type RunStatement = {
	position: number;
	rows: number;
	/** The engine's own words and the stable code of a failed statement. */
	failure?: { code: string; error_native?: string };
};

/** The first statement of a run: its row count, or why it failed. */
export async function readStatement(workspaceId: string, id: string): Promise<RunStatement | null> {
	const { data, error } = await client.GET(
		'/workspaces/{id}/executions/{execution_id}/statements',
		{ params: { path: { id: workspaceId, execution_id: id } } }
	);
	// A failed read is not an empty result.
	if (error || !data) throw new Error(apiErrorMessage(error, m.metrics_preview_read_failed()));
	const statement = data[0];
	if (!statement) return null;
	if (statement.status === 'failed') {
		return {
			position: statement.position,
			rows: 0,
			failure: {
				code: statement.error_code ?? 'query_failed',
				error_native: statement.error_message ?? undefined
			}
		};
	}
	return {
		position: statement.position,
		rows: statement.result_sets?.[0]?.rows ?? 0
	};
}

/** `2026-01-31` (a date input) as the UTC moment that starts that day. */
export function dayStart(day: string): string | undefined {
	return /^\d{4}-\d{2}-\d{2}$/.test(day) ? `${day}T00:00:00Z` : undefined;
}
