import { describe, expect, it } from 'vitest';
import type { ExecutionEvent } from '#lib/results/stream.js';
import { applyEvent, initialRunState, orderedStatements } from './reducer';

const snapshot = {
	type: 'snapshot',
	execution_id: 'e1',
	seq: 1,
	ts: '2026-01-01T00:00:00Z',
	execution: {
		id: 'e1',
		workspace_id: 'w1',
		status: 'running',
		sql: 'SELECT 1; SELECT 2',
		created_at: '2026-01-01T00:00:00Z',
		read_only: false
	},
	statements: [
		{ id: 's1', execution_id: 'e1', position: 1, sql: 'SELECT 1', status: 'running' },
		{ id: 's2', execution_id: 'e1', position: 2, sql: 'SELECT 2', status: 'pending' }
	]
} as ExecutionEvent;

describe('run reducer', () => {
	it('replaces the state from a snapshot and keeps a monotonic seq', () => {
		const state = applyEvent(initialRunState('e1'), snapshot);
		expect(state.status).toBe('running');
		expect(state.lastSeq).toBe(1);
		expect(state.statements[1].status).toBe('running');
		expect(state.statements[2].status).toBe('pending');
		expect(orderedStatements(state).map((s) => s.position)).toEqual([1, 2]);
	});

	it('accepts a snapshot with no statements', () => {
		const bare = { ...snapshot, statements: undefined } as unknown as ExecutionEvent;
		const state = applyEvent(initialRunState('e1'), bare);
		expect(state.status).toBe('running');
		expect(orderedStatements(state)).toEqual([]);
	});

	it('carries the queue through snapshot, queue_position and admitted', () => {
		const base = snapshot as Extract<ExecutionEvent, { type: 'snapshot' }>;
		const queued = {
			...base,
			execution: {
				...base.execution,
				status: 'queued',
				queue: {
					class: 'interactive',
					position: 2,
					queued_at: '2026-01-01T00:00:00Z',
					wait_ms: 0
				}
			}
		} as ExecutionEvent;
		let state = applyEvent(initialRunState('e1'), queued);
		expect(state.status).toBe('queued');
		expect(state.queue?.position).toBe(2);

		state = applyEvent(state, {
			type: 'queue_position',
			execution_id: 'e1',
			seq: 2,
			ts: '2026-01-01T00:00:01Z',
			queue: {
				class: 'interactive',
				position: 1,
				queued_at: '2026-01-01T00:00:00Z',
				wait_ms: 1000
			}
		} as ExecutionEvent);
		expect(state.queue?.position).toBe(1);
		expect(state.status).toBe('queued');

		state = applyEvent(state, {
			type: 'admitted',
			execution_id: 'e1',
			seq: 3,
			ts: '2026-01-01T00:00:02Z',
			queue: {
				class: 'interactive',
				position: 0,
				queued_at: '2026-01-01T00:00:00Z',
				wait_ms: 2000
			}
		} as ExecutionEvent);
		expect(state.status).toBe('running');
	});

	it('applies statement_status once and ignores a duplicate seq', () => {
		let state = applyEvent(initialRunState('e1'), snapshot);
		const finished = {
			type: 'statement_status',
			execution_id: 'e1',
			seq: 2,
			ts: '2026-01-01T00:00:01Z',
			position: 1,
			status: 'finished',
			rows_returned: 3,
			result_count: 1,
			truncated: false,
			duration_ms: 12
		} as ExecutionEvent;

		state = applyEvent(state, finished);
		expect(state.statements[1].status).toBe('finished');
		expect(state.statements[1].rowsReturned).toBe(3);
		expect(state.statements[1].durationMs).toBe(12);

		const again = applyEvent(state, finished);
		expect(again).toBe(state);
	});

	it('applies execution_status and an interrupted statement code', () => {
		let state = applyEvent(initialRunState('e1'), snapshot);
		state = applyEvent(state, {
			type: 'statement_status',
			execution_id: 'e1',
			seq: 2,
			ts: '2026-01-01T00:00:01Z',
			position: 1,
			status: 'failed',
			error_code: 'interrupted',
			error_message: 'worker stopped',
			result_count: 0,
			truncated: false
		} as ExecutionEvent);
		state = applyEvent(state, {
			type: 'execution_status',
			execution_id: 'e1',
			seq: 3,
			ts: '2026-01-01T00:00:02Z',
			status: 'failed'
		} as ExecutionEvent);

		expect(state.status).toBe('failed');
		expect(state.statements[1].errorCode).toBe('interrupted');
	});
	// #1209: the rows a write affected arrive with the statement's end, and zero
	// is a count while a missing one is not.
	it.each([
		['many', 12, 12],
		['zero', 0, 0],
		['missing', undefined, undefined],
		['null', null, undefined]
	])('carries the update count of a finished statement (%s)', (_, sent, shown) => {
		const state = applyEvent(applyEvent(initialRunState('e1'), snapshot), {
			type: 'statement_status',
			execution_id: 'e1',
			seq: 2,
			ts: '2026-01-01T00:00:01Z',
			position: 1,
			status: 'finished',
			update_count: sent,
			result_count: 0,
			truncated: false
		} as ExecutionEvent);
		expect(state.statements[1].updateCount).toBe(shown);
	});

	it('keeps the update count of the snapshot when a later event omits it', () => {
		const withCount = {
			...snapshot,
			statements: [
				{
					id: 's1',
					execution_id: 'e1',
					position: 1,
					sql: 'DELETE FROM t',
					status: 'finished',
					update_count: 7
				}
			]
		} as ExecutionEvent;
		let state = applyEvent(initialRunState('e1'), withCount);
		expect(state.statements[1].updateCount).toBe(7);
		state = applyEvent(state, {
			type: 'statement_progress',
			execution_id: 'e1',
			seq: 2,
			ts: '2026-01-01T00:00:01Z',
			position: 1,
			rows_so_far: 0
		} as ExecutionEvent);
		expect(state.statements[1].updateCount).toBe(7);
	});

	// #1204: the engine's position of a failure, from a live event and a snapshot.
	it('carries the error position of a failed statement', () => {
		let state = applyEvent(initialRunState('e1'), snapshot);
		state = applyEvent(state, {
			type: 'statement_status',
			execution_id: 'e1',
			seq: 2,
			ts: '2026-01-01T00:00:01Z',
			position: 1,
			status: 'failed',
			error_code: 'not_found',
			error_line: 2,
			error_column: 8,
			result_count: 0,
			truncated: false
		} as ExecutionEvent);
		expect(state.statements[1].errorLine).toBe(2);
		expect(state.statements[1].errorColumn).toBe(8);

		const reloaded = applyEvent(initialRunState('e1'), {
			...snapshot,
			seq: 5,
			statements: [
				{
					id: 's1',
					execution_id: 'e1',
					position: 1,
					sql: 'SELECT x',
					status: 'failed',
					error_line: 3,
					error_column: 1
				}
			]
		} as ExecutionEvent);
		expect(reloaded.statements[1].errorLine).toBe(3);
		expect(reloaded.statements[1].errorColumn).toBe(1);
	});
});
