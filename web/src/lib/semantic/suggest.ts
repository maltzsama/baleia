// Suggested values for an Explore filter (#1272). A lookup is a real query: the
// API compiles the field on its own into a distinct, ordered, limited query, and
// it runs as an ordinary execution, so it uses the caller's own access (row
// filters and column masks included), follows the workload rules, appears in
// History and can be cancelled. Nothing is cached: an answer is only ever shown
// to the user whose lookup produced it.
import { apiErrorMessage } from '#lib/api/errors.js';
import { poll, type PollController } from '#lib/util/poll.js';
import { ResultsStore } from '#lib/results/store.svelte.js';
import { cellText, type ColumnMeta } from '#lib/results/format.js';
import {
	cancelRun,
	readStatement,
	runFailure,
	runStatus,
	startRun,
	TERMINAL,
	type ExecutionStatus
} from '#lib/metrics/previewRun.js';
import { compileExplore, type FieldNode } from './explore';
import { kindOf, type ValueKind } from './filterValues';

/** Values a lookup returns; the query asks for one more to know there are others. */
export const SUGGEST_LIMIT = 50;

export type Suggestions = {
	/** The distinct values, typed as the filter carries them. NULL is `hasNull`. */
	values: unknown[];
	hasNull: boolean;
	/** The field has more values than were looked up. */
	incomplete: boolean;
};

export class SuggestError extends Error {
	constructor(
		message: string,
		readonly code: string
	) {
		super(message);
		this.name = 'SuggestError';
	}
}

/** A value read from an Arrow cell, as the filter carries it on the wire. */
export function wireValue(kind: ValueKind, value: unknown, column: ColumnMeta): unknown {
	switch (kind) {
		case 'integer':
			if (typeof value === 'bigint') {
				const n = Number(value);
				return Number.isSafeInteger(n) ? n : value.toString();
			}
			return typeof value === 'number' ? value : Number(value);
		case 'number':
			return typeof value === 'bigint' ? Number(value) : Number(value);
		case 'boolean':
			return Boolean(value);
		case 'date':
		case 'timestamp':
		case 'timestamptz': {
			// Arrow hands dates and timestamps over as epoch milliseconds; the filter
			// carries them as text.
			const text = cellText(value, column);
			if (kind === 'timestamp') return text.replace(/\.000Z$/, '').replace(/Z$/, '');
			return text.replace(/\.000Z$/, 'Z');
		}
		default:
			return String(value);
	}
}

export type Lookup = {
	done: Promise<Suggestions>;
	/**
	 * Stops the lookup, and the run on the engine. It rejects when the engine could
	 * not be asked, and may be called again.
	 */
	cancel: () => Promise<void>;
};

/**
 * Starts a lookup of a dimension's values. The caller shows it as loading until
 * `done` settles, and may `cancel()` it: the run is stopped on the engine too.
 */
export function suggestValues(args: {
	workspaceId: string;
	model: string;
	field: FieldNode;
	bindingId: string;
}): Lookup {
	let cancelled = false;
	let runId = '';
	let poller: PollController<ExecutionStatus> | undefined;
	// Settles once the run has been started or has failed to start: a cancel that
	// comes in while it starts waits for the id it has to stop.
	let startSettled!: () => void;
	const started = new Promise<void>((resolve) => (startSettled = resolve));
	const { workspaceId: ws, field } = args;
	const kind = kindOf(field);

	async function run(): Promise<Suggestions> {
		if (!args.bindingId) throw new SuggestError('no engine', 'target_required');
		const compiled = await compileExplore(
			ws,
			{
				model: args.model,
				dimensions: [field.name],
				sorts: [{ field: field.name }],
				limit: SUGGEST_LIMIT + 1
			},
			args.bindingId
		).catch((e) => {
			throw new SuggestError(apiErrorMessage(e), (e as { code?: string }).code ?? 'internal');
		});
		if (cancelled) throw new SuggestError('cancelled', 'cancelled');
		runId = await startRun(ws, compiled.sql, { binding_id: args.bindingId });
		// Cancelled while it started: cancel() stops the run now that it has an id.
		if (cancelled) throw new SuggestError('cancelled', 'cancelled');
		const id = runId;
		poller = poll(() => runStatus(ws, id), { until: (status) => TERMINAL.has(status) });
		const final = (await poller.done) as ExecutionStatus | 'timeout' | 'stopped';
		if (cancelled || final === 'stopped') throw new SuggestError('cancelled', 'cancelled');
		if (final === 'timeout') throw new SuggestError('timeout', 'timeout');
		if (final === 'cancelled') throw new SuggestError('cancelled', 'cancelled');
		const statement = await readStatement(ws, id);
		if (final === 'failed' || statement?.failure) {
			const failure = statement?.failure ?? (await runFailure(ws, id));
			throw new SuggestError(failure.error_native ?? failure.code, failure.code);
		}
		const rows = statement?.rows ?? 0;
		if (rows === 0) return { values: [], hasNull: false, incomplete: false };
		const store = new ResultsStore();
		await store.load(
			`/workspaces/${ws}/executions/${id}/statements/${statement?.position ?? 1}/results?result_index=0`,
			rows
		);
		if (cancelled) throw new SuggestError('cancelled', 'cancelled');
		if (store.error) throw new SuggestError(store.error, store.refusal || 'internal');
		const column = store.columns[0];
		const values: unknown[] = [];
		let hasNull = false;
		for (let row = 0; row < Math.min(rows, SUGGEST_LIMIT); row++) {
			const cell = store.cell(row, 0);
			if (cell === null || cell === undefined) hasNull = true;
			else values.push(wireValue(kind, cell, column));
		}
		return { values, hasNull, incomplete: rows > SUGGEST_LIMIT };
	}

	return {
		done: run().finally(startSettled),
		async cancel() {
			cancelled = true;
			poller?.stop();
			await started;
			if (runId) await cancelRun(ws, runId);
		}
	};
}
