import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { http as mswHttp, HttpResponse } from 'msw';
import { tableFromArrays, tableToIPC } from 'apache-arrow';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import { makeWorkspace } from '../../test/factories';
import MetricPreview from './MetricPreview.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const EXEC = '00000000-0000-0000-0000-0000000000e9';
const BINDING = '00000000-0000-0000-0000-0000000000b1';

type Status = 'queued' | 'running' | 'finished' | 'failed' | 'cancelled';

function execution(status: Status) {
	return { id: EXEC, workspace_id: WS, status, sql: 'SELECT 1', read_only: true } as never;
}

type Serve = {
	/** What the run reports on each poll, the last one repeating. */
	statuses?: Status[];
	rows?: number;
	columns?: Record<string, unknown[]>;
	failure?: { code: string; message: string };
	started?: () => void;
	cancelled?: () => void;
	cancelStatus?: number;
	/** The run is refused before it has a statement. */
	noStatement?: boolean;
	/** Reading the statements answers an HTTP error. */
	statementsError?: boolean;
	/** The first polls answer an HTTP error. */
	statusErrors?: number;
	/** The cancel answers only once this resolves. */
	cancelGate?: Promise<void>;
	executionErrorCode?: string;
};

function serve({
	statuses = ['finished'],
	rows = 1,
	columns = { metric: [42] },
	failure,
	started,
	cancelled,
	cancelStatus = 200,
	noStatement = false,
	statementsError = false,
	statusErrors = 0,
	cancelGate,
	executionErrorCode
}: Serve = {}) {
	let polls = 0;
	let failedPolls = 0;
	const ipc = tableToIPC(tableFromArrays(columns), 'stream');
	const body = new Uint8Array(ipc.byteLength);
	body.set(ipc);
	server.use(
		http.post('/workspaces/{id}/executions', ({ response }) => {
			started?.();
			return response(202).json(execution('queued'));
		}),
		http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) => {
			if (failedPolls < statusErrors) {
				failedPolls++;
				return HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never;
			}
			const status = statuses[Math.min(polls++, statuses.length - 1)];
			return response(200).json({
				...(execution(status) as object),
				error_code: status === 'failed' ? executionErrorCode : undefined
			} as never);
		}),
		http.post('/workspaces/{id}/executions/{execution_id}/cancel', async () => {
			await cancelGate;
			cancelled?.();
			return cancelStatus === 200
				? HttpResponse.json(execution('cancelled'))
				: HttpResponse.json({ code: 'internal', message: 'no' }, { status: cancelStatus });
		}),
		http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) => {
			if (statementsError) {
				return HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never;
			}
			if (noStatement) return response(200).json([]);
			return response(200).json([
				{
					id: '00000000-0000-0000-0000-0000000000f1',
					execution_id: EXEC,
					position: 1,
					sql: 'SELECT 1',
					status: failure ? 'failed' : 'finished',
					error_code: failure?.code,
					error_message: failure?.message,
					result_sets: failure ? [] : [{ result_index: 0, rows, bytes: 10, truncated: false }]
				} as never
			]);
		}),
		mswHttp.get(
			'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
			() =>
				new HttpResponse(body.buffer as ArrayBuffer, {
					status: 200,
					headers: { 'Content-Type': 'application/vnd.apache.arrow.stream' }
				})
		)
	);
}

function props(overrides: Record<string, unknown> = {}) {
	return {
		target: { binding_id: BINDING },
		engine: 'lake (trino)',
		definitionKey: 'v1',
		filters: ['`status` = paid'],
		grains: ['day', 'month'],
		render: vi.fn(async () => 'SELECT sum(x) FROM t'),
		...overrides
	};
}

describe('MetricPreview (#1270)', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
	});
	afterEach(() => cleanup());

	it('runs nothing until asked, then shows the value with where it came from', async () => {
		let starts = 0;
		serve({ started: () => starts++ });
		const p = props();
		render(MetricPreview, { props: p });
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(starts).toBe(0);
		expect(p.render).not.toHaveBeenCalled();

		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByTestId('preview-value')).toBeTruthy();
		expect(screen.getByTestId('preview-value').textContent?.trim()).toBe('42');
		expect(starts).toBe(1);
		expect(p.render).toHaveBeenCalledWith({
			grain: '',
			from: undefined,
			to: undefined,
			limit: 100
		});
		expect(screen.getByText('lake (trino)')).toBeTruthy();
		expect(screen.getByText('`status` = paid')).toBeTruthy();
		expect(screen.getByText('All time')).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Open History' })).toBeTruthy();
	});

	it('says why the value is not shown when the policies changed', async () => {
		let starts = 0;
		serve({ started: () => starts++ });
		server.use(
			mswHttp.get(
				'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
				() => HttpResponse.json({ code: 'results_policy_changed', message: 'no' }, { status: 403 })
			)
		);
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByText('Data policies changed since this query ran')).toBeTruthy();
		expect(screen.queryByTestId('preview-value')).toBeNull();
		expect(starts).toBe(1);
		await fireEvent.click(screen.getByRole('button', { name: 'Run again' }));
		await waitFor(() => expect(starts).toBe(2));
	});

	it('keeps a 64-bit value exact', async () => {
		serve({ columns: { metric: [9007199254740993n] } });
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect((await screen.findByTestId('preview-value')).textContent?.trim()).toBe(
			'9007199254740993'
		);
	});

	it('tells zero, NULL, no rows and a failure apart', async () => {
		serve({ columns: { metric: [0] } });
		const zero = render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect((await screen.findByTestId('preview-value')).textContent?.trim()).toBe('0');
		zero.unmount();

		serve({ columns: { metric: [null] } });
		const nul = render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect((await screen.findByTestId('preview-null')).textContent?.trim()).toBe('NULL');
		expect(screen.queryByTestId('preview-value')).toBeNull();
		nul.unmount();

		serve({ rows: 0 });
		const empty = render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByTestId('preview-empty')).toBeTruthy();
		expect(screen.queryByTestId('preview-null')).toBeNull();
		empty.unmount();

		serve({ statuses: ['failed'], failure: { code: 'query_failed', message: 'column nope' } });
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByTestId('preview-value')).toBeNull();
		expect(screen.queryByTestId('preview-null')).toBeNull();
		expect(screen.queryByTestId('preview-empty')).toBeNull();
	});

	it('shows a run refused before it had a statement as failed, not as empty', async () => {
		serve({ statuses: ['failed'], noStatement: true, executionErrorCode: 'queue_full' });
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByTestId('preview-empty')).toBeNull();
		expect(screen.queryByTestId('preview-value')).toBeNull();
	});

	it('does not show "no rows" when the statements could not be read', async () => {
		serve({ statementsError: true });
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByTestId('preview-empty')).toBeNull();
	});

	it('keeps watching a run whose first status read failed', async () => {
		serve({ statusErrors: 1 });
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByText('Running on the engine…')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Cancel preview' })).toBeTruthy();
		expect(await screen.findByTestId('preview-value', {}, { timeout: 4000 })).toBeTruthy();
	});

	it('does not let a late cancel answer change a run that already ended', async () => {
		let release!: () => void;
		const gate = new Promise<void>((resolve) => (release = resolve));
		serve({ statuses: ['running', 'finished'], cancelGate: gate });
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		await screen.findByText('Running on the engine…');
		await fireEvent.click(screen.getByRole('button', { name: 'Cancel preview' }));

		// The run finishes while the cancel is still on its way.
		expect(await screen.findByTestId('preview-value', {}, { timeout: 4000 })).toBeTruthy();
		release();
		await new Promise((resolve) => setTimeout(resolve, 100));
		expect(screen.getByTestId('preview-value')).toBeTruthy();
		expect(screen.queryByText('Cancelled. No value was produced.')).toBeNull();
	});

	it('says when the SQL could not even be prepared', async () => {
		serve();
		const p = props({
			render: vi.fn(async () => {
				throw Object.assign(new Error('bad definition'), { code: 'invalid_definition' });
			})
		});
		render(MetricPreview, { props: p });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByRole('alert')).toBeTruthy();
	});

	it('asks for a series with its range and cap when a grain is picked', async () => {
		serve({ rows: 2, columns: { period: [1, 2], metric: [3, 4] } });
		const p = props();
		render(MetricPreview, { props: p });
		await fireEvent.change(screen.getByLabelText('Group by'), { target: { value: 'month' } });
		await fireEvent.input(screen.getByLabelText('From (UTC)'), { target: { value: '2026-01-01' } });
		await fireEvent.input(screen.getByLabelText('Before (UTC)'), {
			target: { value: '2026-03-01' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));

		expect(await screen.findByTestId('results-panel')).toBeTruthy();
		expect(p.render).toHaveBeenCalledWith({
			grain: 'month',
			from: '2026-01-01T00:00:00Z',
			to: '2026-03-01T00:00:00Z',
			limit: 100
		});
		expect(screen.getByText('2026-01-01 up to 2026-03-01 (UTC)')).toBeTruthy();
		expect(screen.getByText('Grouped by').nextElementSibling?.textContent).toBe('month');
	});

	it('does not run an inverted range', async () => {
		serve();
		const p = props();
		render(MetricPreview, { props: p });
		await fireEvent.change(screen.getByLabelText('Group by'), { target: { value: 'day' } });
		await fireEvent.input(screen.getByLabelText('From (UTC)'), { target: { value: '2026-03-01' } });
		await fireEvent.input(screen.getByLabelText('Before (UTC)'), {
			target: { value: '2026-01-01' }
		});
		expect(screen.getByText('The start must be before the end.')).toBeTruthy();
		expect(
			(screen.getByRole('button', { name: 'Run preview' }) as HTMLButtonElement).disabled
		).toBe(true);
	});

	it('marks a result out of date when the definition changes, without running again', async () => {
		let starts = 0;
		serve({ started: () => starts++ });
		const p = props();
		const view = render(MetricPreview, { props: p });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		await screen.findByTestId('preview-value');
		expect(screen.queryByText('Out of date')).toBeNull();

		await view.rerender({ ...p, definitionKey: 'v2' });
		expect(await screen.findByText('Out of date')).toBeTruthy();
		expect(screen.getByTestId('preview-value').textContent?.trim()).toBe('42');

		await view.rerender({ ...p, definitionKey: 'v1', target: { binding_id: 'other-engine' } });
		expect(await screen.findByText('Out of date')).toBeTruthy();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(starts).toBe(1);

		await view.rerender({ ...p, definitionKey: 'v1' });
		await waitFor(() => expect(screen.queryByText('Out of date')).toBeNull());
	});

	it('shows a queued run as queued, and the answer when it gets its turn', async () => {
		serve({ statuses: ['queued', 'finished'] });
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByText(/Queued: waiting for a free slot/)).toBeTruthy();
		expect(await screen.findByTestId('preview-value', {}, { timeout: 4000 })).toBeTruthy();
		expect(screen.queryByText(/Queued: waiting/)).toBeNull();
	});

	it('cancels a run that is going and reports it as cancelled', async () => {
		let cancels = 0;
		serve({ statuses: ['running'], cancelled: () => cancels++ });
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByText('Running on the engine…')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Cancel preview' }));
		expect(await screen.findByText('Cancelled. No value was produced.')).toBeTruthy();
		expect(cancels).toBe(1);
		expect(screen.getByRole('button', { name: 'Run preview' })).toBeTruthy();
		expect(screen.queryByTestId('preview-value')).toBeNull();
	});

	it('keeps the run going when the cancel itself fails', async () => {
		serve({ statuses: ['running'], cancelStatus: 500 });
		render(MetricPreview, { props: props() });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		await screen.findByText('Running on the engine…');
		await fireEvent.click(screen.getByRole('button', { name: 'Cancel preview' }));
		await waitFor(() =>
			expect(
				(screen.getByRole('button', { name: 'Cancel preview' }) as HTMLButtonElement).disabled
			).toBe(false)
		);
		expect(screen.getByText('Running on the engine…')).toBeTruthy();
		expect(screen.queryByText('Cancelled. No value was produced.')).toBeNull();
	});

	it('stops a run that is still being prepared and starts nothing', async () => {
		let starts = 0;
		serve({ started: () => starts++ });
		let release!: (sql: string) => void;
		const p = props({
			render: vi.fn(() => new Promise<string>((resolve) => (release = resolve)))
		});
		render(MetricPreview, { props: p });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect(await screen.findByText('Preparing the query…')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Cancel preview' }));
		expect(await screen.findByText('Cancelled. No value was produced.')).toBeTruthy();

		release('SELECT 1');
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(starts).toBe(0);
		expect(screen.getByText('Cancelled. No value was produced.')).toBeTruthy();
	});

	it('marks the answer out of date when the definition changed while it ran', async () => {
		serve({ statuses: ['running', 'finished'] });
		const p = props();
		const view = render(MetricPreview, { props: p });
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		await screen.findByText('Running on the engine…');

		await view.rerender({ ...p, definitionKey: 'v2' });
		expect(await screen.findByTestId('preview-value', {}, { timeout: 4000 })).toBeTruthy();
		expect(screen.getByText('Out of date')).toBeTruthy();
	});

	it('cannot run without a target or a table', async () => {
		serve();
		render(MetricPreview, { props: props({ target: null }) });
		expect(screen.getByText('Choose a table to preview the metric.')).toBeTruthy();
		expect(
			(screen.getByRole('button', { name: 'Run preview' }) as HTMLButtonElement).disabled
		).toBe(true);
	});
});
