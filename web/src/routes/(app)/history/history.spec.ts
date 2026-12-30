import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse, delay } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { authStore } from '#lib/stores/auth.svelte.js';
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

import { goto } from '$app/navigation';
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

	it("shows someone else's run without asking for its rows", async () => {
		server.use(
			http.get('/workspaces/{id}/executions', ({ response }) =>
				response(200).json({
					data: [makeExecution({ allowed_actions: [] })],
					next_cursor: null
				})
			),
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					{
						id: '00000000-0000-0000-0000-0000000000f1',
						execution_id: EXEC,
						position: 1,
						sql: 'SELECT 1',
						status: 'finished',
						rows_returned: 1,
						result_sets: [{ result_index: 0, rows: 1, bytes: 10, truncated: false }]
					},
					{
						id: '00000000-0000-0000-0000-0000000000f2',
						execution_id: EXEC,
						position: 2,
						sql: 'SELECT boom',
						status: 'failed',
						error_code: 'internal'
					}
				])
			)
		);
		const fetched = vi.spyOn(globalThis, 'fetch');

		render(HistoryPage);
		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));
		// The failure is told by its code alone.
		expect(await screen.findByText('Statement failed')).toBeTruthy();
		expect(screen.queryByText('Read the engine message below.')).toBeNull();

		await fireEvent.click(screen.getByRole('button', { name: 'Results' }));
		expect(await screen.findByText('Only who ran the query can see its rows')).toBeTruthy();
		const urls = fetched.mock.calls.map(([input]) =>
			input instanceof Request ? input.url : String(input)
		);
		expect(urls.filter((url) => url.includes('/results'))).toEqual([]);
		fetched.mockRestore();

		const opens = screen.getAllByRole('button', { name: 'Open in editor' });
		await fireEvent.click(opens[opens.length - 1]);
		await waitFor(() => expect(goto).toHaveBeenCalledWith('/sql'));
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

// #1207: filters by name, kept in the URL, visible and clearable.
describe('history filters', () => {
	const ADA = '00000000-0000-0000-0000-000000000003';
	const GRACE = '00000000-0000-0000-0000-000000000009';
	const TRINO = '00000000-0000-0000-0000-000000000004';
	const PG = '00000000-0000-0000-0000-000000000014';
	const LAKE = '00000000-0000-0000-0000-0000000000c1';
	const WAREHOUSE = '00000000-0000-0000-0000-0000000000c2';

	let queries: URLSearchParams[] = [];
	let membersAsked = 0;

	const target = (engine: string, engineName: string, catalog: string, catalogName: string) => ({
		binding_id: `${engine}-${catalog}`,
		catalog_id: catalog,
		catalog_name: catalogName,
		engine_id: engine,
		engine_name: engineName,
		engine_kind: 'trino',
		engine_catalog_name: catalogName,
		mode: 'adopted' as const,
		is_default: false
	});

	function user(id: string, name: string) {
		return {
			id,
			name,
			email: `${name}@example.com`,
			role: 'member',
			auth_provider: 'local',
			kind: 'human',
			status: 'active',
			created_at: '2026-01-01T00:00:00Z'
		};
	}

	function serve(executions: unknown[] = [makeExecution()], next: string | null = null) {
		queries = [];
		membersAsked = 0;
		server.use(
			http.get('/workspaces/{id}/executions', ({ request, response }) => {
				const params = new URL(request.url).searchParams;
				queries.push(params);
				// The page after the cursor is empty and last: the same row twice would
				// repeat a key in the table.
				return params.get('cursor')
					? response(200).json({ data: [], next_cursor: null })
					: response(200).json({ data: executions as never, next_cursor: next });
			}),
			http.get('/workspaces/{id}/targets', ({ response }) =>
				response(200).json([
					target(TRINO, 'trino', LAKE, 'lake'),
					target(PG, 'pg', WAREHOUSE, 'warehouse'),
					target(TRINO, 'trino', WAREHOUSE, 'warehouse')
				])
			),
			http.get('/workspaces/{id}/members', ({ response }) => {
				membersAsked++;
				return response(200).json([
					{ user: user(ADA, 'Ada Lovelace'), role: 'admin', source: 'direct', role_set: true },
					{ user: user(GRACE, 'Grace Hopper'), role: 'member', source: 'direct', role_set: true }
				] as never);
			})
		);
	}

	const options = (label: string) =>
		within(screen.getByLabelText(label))
			.getAllByRole('option')
			.map((o) => o.textContent);

	beforeEach(() => {
		// A workspace admin: the one who sees everyone's runs may pick a member.
		workspaceStore.select(
			makeWorkspace({ id: WS, allowed_actions: ['view', 'run', 'manage_members'] })
		);
		authStore.set(makeMe());
		setTestUrl('/history');
		window.history.replaceState(null, '', '/history');
		vi.mocked(goto).mockClear();
	});

	it('offers names, not ids, for the users, engines and catalogs it can reach', async () => {
		serve();
		render(HistoryPage);
		await screen.findByText('Ada Lovelace');

		await waitFor(() => expect(options('User')).toEqual(['Everyone', 'Me', 'Grace Hopper']));
		expect(options('Engine')).toEqual(['All', 'trino', 'pg']);
		expect(options('Catalog')).toEqual(['All', 'lake', 'warehouse']);
		expect(options('Time range')).toEqual([
			'Any time',
			'Last hour',
			'Last 24 hours',
			'Last 7 days',
			'Custom range'
		]);
	});

	it('does not list other people for someone who only sees their own runs', async () => {
		serve();
		workspaceStore.select(makeWorkspace({ id: WS, allowed_actions: ['view', 'run'] }));
		authStore.set(makeMe({ global_actions: [] }));
		render(HistoryPage);
		await screen.findByText('Ada Lovelace');

		await waitFor(() => expect(options('Engine')).toContain('trino'));
		expect(options('User')).toEqual(['Everyone', 'Me']);
		expect(membersAsked).toBe(0);
	});

	it('sends what the URL holds to the API, and shows it as filters that can be cleared', async () => {
		serve();
		const url = `/history?user=me&engine=${TRINO}&catalog=${LAKE}&range=24h&status=failed`;
		setTestUrl(url);
		render(HistoryPage);
		await screen.findByText('Ada Lovelace');

		const sent = queries[queries.length - 1];
		expect(sent.get('user_id')).toBe('me');
		expect(sent.get('engine_id')).toBe(TRINO);
		expect(sent.get('catalog_id')).toBe(LAKE);
		expect(sent.get('status')).toBe('failed');
		const since = new Date(sent.get('from')!).getTime();
		expect(Math.abs(Date.now() - 24 * 3600 * 1000 - since)).toBeLessThan(60_000);

		const group = screen.getByRole('group', { name: 'Active filters' });
		await waitFor(() => expect(within(group).getByText('Engine: trino')).toBeTruthy());
		for (const chip of [
			'Status: Failed',
			'User: Me',
			'Engine: trino',
			'Catalog: lake',
			'Time range: Last 24 hours'
		]) {
			expect(within(group).getByText(chip)).toBeTruthy();
		}
	});

	it('puts a chosen filter in the URL and reads the list again', async () => {
		serve();
		render(HistoryPage);
		await screen.findByText('Ada Lovelace');
		await waitFor(() => expect(options('User')).toContain('Grace Hopper'));

		await fireEvent.change(screen.getByLabelText('User'), { target: { value: GRACE } });
		await waitFor(() => expect(testPage.url.searchParams.get('user')).toBe(GRACE));
		await waitFor(() => expect(queries[queries.length - 1].get('user_id')).toBe(GRACE));

		await fireEvent.change(screen.getByLabelText('Time range'), { target: { value: '1h' } });
		await waitFor(() => expect(testPage.url.searchParams.get('range')).toBe('1h'));
		expect(screen.queryByLabelText('From')).toBeNull();
	});

	it('shows the date fields only for a custom range, and a preset drops them', async () => {
		serve();
		setTestUrl('/history?from=2026-10-01T10%3A00');
		render(HistoryPage);
		await screen.findByText('Ada Lovelace');
		expect((screen.getByLabelText('Time range') as HTMLSelectElement).value).toBe('custom');
		expect(screen.getByLabelText('From')).toBeTruthy();

		await fireEvent.change(screen.getByLabelText('Time range'), { target: { value: '7d' } });
		await waitFor(() => expect(testPage.url.searchParams.get('range')).toBe('7d'));
		expect(testPage.url.searchParams.has('from')).toBe(false);
		expect(screen.queryByLabelText('From')).toBeNull();
	});

	it('removes one filter, or all of them, and keeps the workspace and the open execution', async () => {
		serve();
		setTestUrl(
			`/history?ws=${WS}&execution=${EXEC}&status=failed&engine=${TRINO}&q=orders&range=custom&from=2026-10-01T10%3A00`
		);
		render(HistoryPage);
		await screen.findByText('Ada Lovelace');

		await fireEvent.click(screen.getByRole('button', { name: 'Remove filter Status: Failed' }));
		await waitFor(() => expect(testPage.url.searchParams.has('status')).toBe(false));
		expect(testPage.url.searchParams.get('engine')).toBe(TRINO);

		await fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
		await waitFor(() => expect(testPage.url.search).toBe(`?ws=${WS}&execution=${EXEC}`));
		expect(screen.queryByRole('group', { name: 'Active filters' })).toBeNull();
	});

	it('keeps a filter that is not among the options visible, so it can be cleared', async () => {
		serve();
		setTestUrl('/history?engine=00000000-0000-0000-0000-00000000ffff');
		render(HistoryPage);
		await screen.findByText('Ada Lovelace');

		const group = screen.getByRole('group', { name: 'Active filters' });
		await waitFor(() => expect(within(group).getByText('Engine: Unavailable')).toBeTruthy());
		expect(options('Engine')).toContain('Unavailable');
	});

	it('does not call a filter unavailable while the options are still on their way', async () => {
		serve();
		server.use(
			http.get('/workspaces/{id}/targets', async ({ response }) => {
				await delay(200);
				return response(200).json([target(TRINO, 'trino', LAKE, 'lake')]);
			})
		);
		setTestUrl(`/history?engine=${TRINO}`);
		render(HistoryPage);

		const group = await screen.findByRole('group', { name: 'Active filters' });
		expect(within(group).getByText('Engine: Loading…')).toBeTruthy();
		await waitFor(() => expect(within(group).getByText('Engine: trino')).toBeTruthy());
	});

	it('keeps the filters when it loads more', async () => {
		serve([makeExecution()], 'more');
		setTestUrl('/history?user=me&status=finished&range=24h');
		render(HistoryPage);
		await fireEvent.click(await screen.findByRole('button', { name: 'Load more' }));

		await waitFor(() => expect(queries.length).toBe(2));
		expect(queries[1].get('cursor')).toBe('more');
		expect(queries[1].get('user_id')).toBe('me');
		expect(queries[1].get('status')).toBe('finished');
		// A preset is relative to now, and every page of one listing shares the instant.
		expect(queries[1].get('from')).toBe(queries[0].get('from'));
	});

	it('keeps the loaded pages when a row is opened', async () => {
		serve([makeExecution()], 'more');
		setTestUrl('/history?status=finished&range=24h');
		render(HistoryPage);
		await fireEvent.click(await screen.findByRole('button', { name: 'Load more' }));
		await waitFor(() => expect(queries.length).toBe(2));

		// Opening a row changes the URL, not the filters: the listing stays as it is.
		await fireEvent.click(screen.getByText('SELECT * FROM orders'));
		await screen.findByRole('dialog', { name: 'Execution details' });
		await new Promise((resolve) => setTimeout(resolve, 100));

		expect(queries.length).toBe(2);
		expect(screen.getByText('SELECT * FROM orders')).toBeTruthy();
	});

	it('says the options could not load, and loads them again', async () => {
		serve();
		let failing = true;
		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				failing
					? (HttpResponse.json({ code: 'internal', message: 'x' }, { status: 500 }) as never)
					: response(200).json([target(TRINO, 'trino', LAKE, 'lake')])
			)
		);
		render(HistoryPage);
		expect(await screen.findByText('Could not load the filter options.')).toBeTruthy();

		failing = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
		await waitFor(() => expect(options('Engine')).toEqual(['All', 'trino']));
		expect(screen.queryByText('Could not load the filter options.')).toBeNull();
	});

	it('shows where each run came from, and an origin it does not know as it came', async () => {
		serve([
			makeExecution({ id: '00000000-0000-0000-0000-0000000000a1', origin: 'bi', sql: 'SELECT 1' }),
			makeExecution({
				id: '00000000-0000-0000-0000-0000000000a2',
				origin: 'time_machine',
				sql: 'SELECT 2'
			}),
			makeExecution({ id: '00000000-0000-0000-0000-0000000000a3', sql: 'SELECT 3' })
		]);
		render(HistoryPage);
		await screen.findByText('SELECT 1');

		expect(screen.getByRole('columnheader', { name: 'Origin' })).toBeTruthy();
		expect(screen.getByText('BI')).toBeTruthy();
		expect(screen.getByText('time_machine')).toBeTruthy();

		await fireEvent.click(screen.getByText('SELECT 1'));
		const drawer = await screen.findByRole('dialog', { name: 'Execution details' });
		expect(within(drawer).getByText('Origin: BI')).toBeTruthy();
	});
});

// #1208: one address per run.
describe('history execution address', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		authStore.set(makeMe());
		setTestUrl('/history?status=failed');
		window.history.replaceState(null, '', '/history?status=failed');
		vi.mocked(goto).mockClear();
		server.use(
			http.get('/workspaces/{id}/executions', ({ response }) =>
				response(200).json({ data: [makeExecution()], next_cursor: null })
			),
			http.get('/workspaces/{id}/targets', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/members', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/executions/{execution_id}/details', ({ response }) =>
				response(200).json(makeDetails())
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
	});

	it('names the workspace and the run when a row is opened, as a new entry, and keeps the filters', async () => {
		render(HistoryPage);
		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));
		await screen.findByRole('dialog', { name: 'Execution details' });

		expect(testPage.url.searchParams.get('ws')).toBe(WS);
		expect(testPage.url.searchParams.get('execution')).toBe(EXEC);
		expect(testPage.url.searchParams.get('status')).toBe('failed');
		const opened = vi
			.mocked(goto)
			.mock.calls.find(([target]) => String(target).includes(`execution=${EXEC}`));
		expect(opened?.[1]).toMatchObject({ replace: false });
	});

	// #1212: the stages of a Trino run, read only when asked for.
	it('offers the stages of a Trino statement and reads them only when asked', async () => {
		let reads = 0;
		server.use(
			http.get(
				'/workspaces/{id}/executions/{execution_id}/statements/{position}/plan',
				({ response }) => {
					reads++;
					return response(200).json({
						availability: 'available',
						basis: 'measured',
						reason: null,
						stages_truncated: false,
						stages: [
							{
								id: 'q.0',
								state: 'FINISHED',
								tasks: 1,
								parent_id: null,
								operators: [],
								operators_truncated: false,
								measured: { cpu_ms: 120 }
							}
						]
					});
				}
			)
		);
		render(HistoryPage);
		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));
		await screen.findByRole('dialog', { name: 'Execution details' });
		const show = await screen.findByRole('button', { name: 'Show stage performance' });
		expect(reads).toBe(0);

		await fireEvent.click(show);

		expect(await screen.findByText('Measured')).toBeTruthy();
		expect(reads).toBe(1);
	});

	it('copies a link that carries the workspace and the run and nothing else', async () => {
		const writeText = vi.fn(async () => {});
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		render(HistoryPage);
		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));
		await screen.findByRole('dialog', { name: 'Execution details' });

		await fireEvent.click(screen.getByRole('button', { name: 'Copy execution link' }));

		expect(writeText).toHaveBeenCalledWith(`http://localhost/history?ws=${WS}&execution=${EXEC}`);
	});

	it('closes the details when Back returns to an address without the run', async () => {
		render(HistoryPage);
		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));
		await screen.findByRole('dialog', { name: 'Execution details' });

		setTestUrl('/history?status=failed');

		await waitFor(() =>
			expect(
				screen.queryByRole('dialog', { name: 'Execution details' })?.hasAttribute('open')
			).toBeFalsy()
		);
	});

	it('says the same for a run that does not exist and one that may not be seen', async () => {
		for (const status of [404, 403]) {
			setTestUrl(`/history?ws=${WS}&execution=${EXEC}`);
			server.use(
				http.get('/workspaces/{id}/executions/{execution_id}', () =>
					HttpResponse.json({ code: 'not_found', message: 'x' }, { status })
				)
			);
			const view = render(HistoryPage);
			expect(await screen.findByText('Execution not found')).toBeTruthy();
			view.unmount();
		}
	});

	it('keeps the other details of a run whose results are gone', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements/{position}/results', () =>
				HttpResponse.json({ code: 'not_found', message: 'gone' }, { status: 404 })
			)
		);
		render(HistoryPage);
		await fireEvent.click(await screen.findByText('SELECT * FROM orders'));
		await fireEvent.click(await screen.findByRole('button', { name: 'Results' }));

		expect(await screen.findByText('These results are no longer stored')).toBeTruthy();
		// The statement list, the timeline and the actions are still there.
		expect(screen.getByText('#1')).toBeTruthy();
		expect(await screen.findByText('Timeline')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Re-run' })).toBeTruthy();
	});
});
