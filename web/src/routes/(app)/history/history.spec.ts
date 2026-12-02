import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse, delay } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import { http, server } from '../../../test/server';
import { makeMe, makeWorkspace } from '../../../test/factories';
import { renderPage } from '../../../test/render';
import { setTestUrl, testPage } from '../../../test/nav.svelte';

vi.mock('$app/state', async () => ({ page: (await import('../../../test/nav.svelte')).testPage }));
// The mocked navigation moves the mocked URL, as the router moves the real one.
vi.mock('$app/navigation', async () => {
	const { setTestUrl } = await import('../../../test/nav.svelte');
	return {
		goto: vi.fn(async (target: string | URL) => {
			const next = new URL(String(target), 'http://localhost');
			setTestUrl(`${next.pathname}${next.search}`);
		})
	};
});

import HistoryPage from './+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const EXEC = '00000000-0000-0000-0000-0000000000e1';

function makeExecution(overrides: Record<string, unknown> = {}) {
	return {
		id: EXEC,
		workspace_id: WS,
		status: 'finished' as const,
		sql: 'SELECT * FROM orders',
		started_at: '2026-10-01T12:00:00Z',
		finished_at: '2026-10-01T12:00:01Z',
		rows_returned: 42,
		duration_ms: 120,
		user_id: '00000000-0000-0000-0000-000000000003',
		user_name: 'Ada Lovelace',
		target: {
			engine_id: '00000000-0000-0000-0000-000000000004',
			binding_id: '00000000-0000-0000-0000-0000000000b1',
			catalog_id: '00000000-0000-0000-0000-0000000000c1',
			engine_kind: 'trino',
			engine_name: 'trino',
			catalog_name: 'lake',
			engine_catalog: 'lake_t',
			schema: 'sales',
			read_only: false
		},
		...overrides
	};
}

function makeDetails(overrides: Record<string, unknown> = {}) {
	return {
		execution_id: EXEC,
		engine_kind: 'trino',
		duration_ms: 120,
		timeline: {
			queue_wait_ms: 5,
			engine_queued_ms: 10,
			planning_ms: 20,
			execution_ms: 85,
			total_ms: 120
		},
		statements: [
			{
				id: '00000000-0000-0000-0000-0000000000f1',
				position: 1,
				sql: 'SELECT 1',
				status: 'finished' as const,
				engine_query_id: 'q1',
				rows_returned: 1,
				result_bytes: 10,
				duration_ms: 12,
				profile: {
					queued_ms: 10,
					planning_ms: 20,
					execution_ms: 85,
					cpu_ms: 7,
					peak_memory_bytes: 4096,
					spilled_bytes: 0,
					input_bytes: 100,
					input_rows: 5,
					output_bytes: 10,
					output_rows: 1,
					inputs: [
						{ catalog: 'lake', schema: 'sales', table: 'orders', input_bytes: 100, input_rows: 5 }
					]
				}
			}
		],
		...overrides
	};
}

describe('history page', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		setTestUrl('/history');
		window.history.replaceState(null, '', '/history');
		// Every drawer open asks for the profile; a test can override it.
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/details', ({ response }) =>
				response(200).json(makeDetails())
			)
		);
	});

	it('renders the executions with user, engine and SQL', async () => {
		server.use(
			http.get('/workspaces/{id}/executions', ({ response }) =>
				response(200).json({ data: [makeExecution()], next_cursor: null })
			)
		);

		render(HistoryPage);

		expect(await screen.findByText('Ada Lovelace')).toBeTruthy();
		expect(screen.getByText('SELECT * FROM orders')).toBeTruthy();
		expect(screen.getByText('42')).toBeTruthy();
		expect(screen.getByText('lake.sales')).toBeTruthy();
	});

	it('filters by workload class and renders the queue columns', async () => {
		let seenClass = '';
		server.use(
			http.get('/workspaces/{id}/executions', ({ request, response }) => {
				seenClass = new URL(request.url).searchParams.get('class') ?? '';
				return response(200).json({
					data: [
						makeExecution({
							queue: {
								class: 'heavy',
								reason: 'rule:abc',
								position: 0,
								queued_at: '2026-10-01T11:59:58Z',
								admitted_at: null,
								wait_ms: 2000
							}
						})
					],
					next_cursor: null
				});
			})
		);

		setTestUrl('/history?class=heavy');
		renderPage(HistoryPage, { me: makeMe(), url: '/history?class=heavy' });
		await screen.findByText('Ada Lovelace');
		await waitFor(() => expect(seenClass).toBe('heavy'));
		expect(screen.getAllByText('Heavy').length).toBeGreaterThan(0);
		expect(screen.getByRole('columnheader', { name: 'Queue wait' })).toBeTruthy();
	});

	it('opens the drawer with the statements', async () => {
		server.use(
			http.get('/workspaces/{id}/executions', ({ response }) =>
				response(200).json({ data: [makeExecution()], next_cursor: null })
			),
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					{
						id: '00000000-0000-0000-0000-0000000000f1',
						execution_id: EXEC,
						position: 1,
						sql: 'SELECT 1',
						status: 'finished',
						duration_ms: 12,
						rows_returned: 1,
						result_sets: [{ result_index: 0, rows: 1, bytes: 10, truncated: false }]
					}
				])
			)
		);

		render(HistoryPage);
		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));

		expect(await screen.findByText('Execution details')).toBeTruthy();
		expect(await screen.findByText('#1')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Re-run' })).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Results' })).toBeTruthy();
		// The Trino profile: timeline and per-statement facts (#557).
		expect(await screen.findByText('Timeline')).toBeTruthy();
		expect(screen.getByText(/Engine queued/)).toBeTruthy();
		expect(screen.getByText(/CPU/)).toBeTruthy();
		expect(screen.getByText(/lake\.sales\.orders/)).toBeTruthy();
	});

	it('states that a direct engine has no profile', async () => {
		server.use(
			http.get('/workspaces/{id}/executions', ({ response }) =>
				response(200).json({ data: [makeExecution()], next_cursor: null })
			),
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					{
						id: '00000000-0000-0000-0000-0000000000f1',
						execution_id: EXEC,
						position: 1,
						sql: 'SELECT 1',
						status: 'finished',
						duration_ms: 12,
						rows_returned: 1,
						result_count: 0
					}
				])
			),
			http.get('/workspaces/{id}/executions/{execution_id}/details', ({ response }) =>
				response(200).json(
					makeDetails({
						engine_kind: 'postgresql',
						timeline: {
							queue_wait_ms: null,
							engine_queued_ms: null,
							planning_ms: null,
							execution_ms: null,
							total_ms: 120
						},
						statements: [
							{
								id: '00000000-0000-0000-0000-0000000000f1',
								position: 1,
								sql: 'SELECT 1',
								status: 'finished' as const,
								rows_returned: 1,
								result_bytes: 10,
								duration_ms: 12,
								profile: null
							}
						]
					})
				)
			)
		);

		render(HistoryPage);
		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));

		expect(
			await screen.findByText(
				'This engine reports duration and rows only; it exposes no query profile.'
			)
		).toBeTruthy();
	});

	// #405: a running execution is cancelled from the list, after a
	// confirmation; a terminal one offers no cancel.
	function mockList(executions: ReturnType<typeof makeExecution>[]) {
		server.use(
			http.get('/workspaces/{id}/executions', ({ response }) =>
				response(200).json({ data: executions, next_cursor: null })
			)
		);
	}

	// The confirmation modal is found by its heading: its <dialog> has no name.
	async function confirmDialog() {
		const heading = await screen.findByRole('heading', { name: 'Cancel this execution?' });
		return heading.closest('dialog') as HTMLElement;
	}

	it('cancels a running execution from the list', async () => {
		const running = makeExecution({ status: 'running', duration_ms: null, finished_at: null });
		mockList([running, makeExecution({ id: '00000000-0000-0000-0000-0000000000e2' })]);
		let cancelled = '';
		server.use(
			http.post('/workspaces/{id}/executions/{execution_id}/cancel', ({ params, response }) => {
				cancelled = params.execution_id;
				return response(200).json(makeExecution({ status: 'cancelled' }));
			})
		);
		renderPage(HistoryPage, { me: makeMe(), url: '/history' });

		const cancel = await screen.findByRole('button', {
			name: 'Cancel execution: SELECT * FROM orders'
		});
		// Only the running row offers it.
		expect(screen.getAllByRole('button', { name: /^Cancel execution:/ })).toHaveLength(1);
		await fireEvent.click(cancel);
		// The click does not open the details drawer.
		expect(screen.queryByText('Execution details')).toBeNull();

		const dialog = await confirmDialog();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel execution' }));

		await waitFor(() => expect(cancelled).toBe(EXEC));
		await waitFor(() =>
			expect(screen.queryByRole('button', { name: /^Cancel execution:/ })).toBeNull()
		);
	});

	it('shows the error from the catalog when the cancel fails', async () => {
		mockList([makeExecution({ status: 'running', duration_ms: null, finished_at: null })]);
		server.use(
			http.post('/workspaces/{id}/executions/{execution_id}/cancel', ({ response }) =>
				response(404).json({ code: 'not_found', message: 'execution not found' })
			)
		);
		renderPage(HistoryPage, { me: makeMe(), url: '/history' });

		await fireEvent.click(
			await screen.findByRole('button', { name: 'Cancel execution: SELECT * FROM orders' })
		);
		const dialog = await confirmDialog();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel execution' }));

		// The catalog's text, not the raw server message.
		expect(await within(dialog).findByText(/not found|could not be found/i)).toBeTruthy();
		expect(within(dialog).queryByText('execution not found')).toBeNull();
	});

	it('offers cancel in the drawer of a running execution only', async () => {
		mockList([makeExecution({ status: 'running', duration_ms: null, finished_at: null })]);
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([])
			)
		);
		renderPage(HistoryPage, { me: makeMe(), url: '/history' });

		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));
		expect(await screen.findByRole('button', { name: 'Cancel execution' })).toBeTruthy();
	});
});

// #1233: ?execution=<id> opens that execution's details, wherever it is in the list.
describe('history execution link', () => {
	const LINKED = '00000000-0000-0000-0000-0000000000e9';

	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		window.history.replaceState(null, '', `/history?execution=${LINKED}`);
		setTestUrl(`/history?execution=${LINKED}`);
		server.use(
			http.get('/workspaces/{id}/executions', ({ response }) =>
				response(200).json({ data: [makeExecution()], next_cursor: 'more' })
			),
			http.get('/workspaces/{id}/executions/{execution_id}/details', ({ response }) =>
				response(200).json(makeDetails())
			),
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([])
			)
		);
	});

	it('opens an execution that is not on the first page', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
				response(200).json(makeExecution({ id: LINKED, user_name: 'Grace Hopper' }))
			)
		);
		render(HistoryPage);

		expect(await screen.findByText('Execution details')).toBeTruthy();
		const drawer = screen.getByRole('dialog', { name: 'Execution details' });
		expect(await within(drawer).findByText(/Grace Hopper/)).toBeTruthy();
	});

	it('says so when the execution is missing or not accessible', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', () =>
				HttpResponse.json({ code: 'not_found', message: 'gone' }, { status: 404 })
			)
		);
		render(HistoryPage);

		expect(await screen.findByText('Execution not found')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Show the history' })).toBeTruthy();
		expect(
			screen.queryByRole('dialog', { name: 'Execution details' })?.hasAttribute('open')
		).toBeFalsy();
	});

	it('shows a failed lookup and retries it', async () => {
		let failing = true;
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
				failing
					? (HttpResponse.json(
							{ code: 'service_unavailable', message: 'down' },
							{ status: 503 }
						) as never)
					: response(200).json(makeExecution({ id: LINKED, user_name: 'Grace Hopper' }))
			)
		);
		render(HistoryPage);
		expect(await screen.findByText('Could not load the execution')).toBeTruthy();

		failing = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		const drawer = await screen.findByRole('dialog', { name: 'Execution details' });
		expect(await within(drawer).findByText(/Grace Hopper/)).toBeTruthy();
	});

	it('retires the open details when the URL names another execution that is missing', async () => {
		setTestUrl(`/history?execution=${EXEC}`);
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', ({ params, response }) =>
				params.execution_id === EXEC
					? response(200).json(makeExecution())
					: (HttpResponse.json({ code: 'not_found', message: 'gone' }, { status: 404 }) as never)
			)
		);
		render(HistoryPage);
		const drawer = await screen.findByRole('dialog', { name: 'Execution details' });
		expect(await within(drawer).findByText(/Ada Lovelace/)).toBeTruthy();

		setTestUrl(`/history?execution=${LINKED}`);

		expect(await screen.findByText('Execution not found')).toBeTruthy();
		await waitFor(() =>
			expect(screen.queryByRole('dialog', { name: 'Execution details' })).toBeNull()
		);
		// The parameter of the new execution stays.
		expect(new URL(testPage.url.href).searchParams.get('execution')).toBe(LINKED);
	});

	it('lets a clicked row win over a link lookup still in flight', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', async ({ response }) => {
				await delay(150);
				return response(200).json(makeExecution({ id: LINKED, user_name: 'Grace Hopper' }));
			})
		);
		render(HistoryPage);
		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));
		const drawer = await screen.findByRole('dialog', { name: 'Execution details' });
		expect(await within(drawer).findByText(/Ada Lovelace/)).toBeTruthy();

		await delay(300);

		expect(within(drawer).queryByText(/Grace Hopper/)).toBeNull();
		expect(new URL(testPage.url.href).searchParams.get('execution')).toBe(EXEC);
	});

	it('clears the not-found state when a row is opened', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', () =>
				HttpResponse.json({ code: 'not_found', message: 'gone' }, { status: 404 })
			)
		);
		render(HistoryPage);
		expect(await screen.findByText('Execution not found')).toBeTruthy();

		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));

		await screen.findByRole('dialog', { name: 'Execution details' });
		expect(screen.queryByText('Execution not found')).toBeNull();
	});

	it("does not show the previous execution's statements under the next one", async () => {
		const SECOND = '00000000-0000-0000-0000-0000000000e2';
		setTestUrl(`/history?execution=${EXEC}`);
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', ({ params, response }) =>
				response(200).json(
					makeExecution({ id: String(params.execution_id), user_name: 'Ada Lovelace' })
				)
			),
			http.get(
				'/workspaces/{id}/executions/{execution_id}/statements',
				async ({ params, response }) => {
					const first = params.execution_id === EXEC;
					if (first) await delay(250);
					return response(200).json([
						{
							id: '00000000-0000-0000-0000-0000000000f1',
							execution_id: String(params.execution_id),
							position: 1,
							sql: first ? 'SELECT from_first' : 'SELECT from_second',
							status: 'finished',
							duration_ms: 1,
							rows_returned: 1,
							result_sets: []
						}
					]);
				}
			)
		);
		render(HistoryPage);
		await screen.findByRole('dialog', { name: 'Execution details' });

		setTestUrl(`/history?execution=${SECOND}`);
		expect(await screen.findByText('SELECT from_second')).toBeTruthy();
		await delay(400);

		expect(screen.queryByText('SELECT from_first')).toBeNull();
		expect(screen.getByText('SELECT from_second')).toBeTruthy();
	});
});
