import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse, delay, http as mswHttp } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({ goto: nav.goto }));
vi.mock('$app/state', async () => ({ page: (await import('../../../test/nav.svelte')).testPage }));
import { http, server } from '../../../test/server';
import {
	makeMaintenancePlan,
	makeMaintenanceRun,
	makeMe,
	makeMetadataCatalog,
	makeTableHealth,
	makeTableMaintenance,
	makeWorkspace
} from '../../../test/factories';
import { renderPage } from '../../../test/render';
import { clearMetadataCache } from '#lib/metadata/client.js';
import { authStore } from '#lib/stores/auth.svelte.js';
import { toasts } from '#lib/ui/toasts.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { setTestUrl } from '../../../test/nav.svelte';
import MonitoringPage from './+page.svelte';
import type { TableHealth } from '#lib/monitoring/client.js';

const ENGINE = '00000000-0000-0000-0000-0000000000e1';
const WORKSPACE = '00000000-0000-0000-0000-000000000001';

/** The Load more button, once it can be used (a refresh is not under way). */
async function loadMoreButton() {
	const button = await screen.findByRole<HTMLButtonElement>('button', { name: 'Load more' });
	await waitFor(() => expect(button.disabled).toBe(false));
	return button;
}

describe('monitoring page', () => {
	beforeEach(() => {
		setTestUrl('/monitoring');
		clearMetadataCache();
		authStore.set(makeMe());
		workspaceStore.select(makeWorkspace({ id: WORKSPACE }));
		// Downloads in jsdom: object URLs and anchor navigation are stubs.
		Object.defineProperty(URL, 'createObjectURL', {
			value: vi.fn(() => 'blob:test'),
			configurable: true
		});
		Object.defineProperty(URL, 'revokeObjectURL', { value: vi.fn(), configurable: true });
		vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
		server.use(
			http.get('/workspaces', ({ response }) =>
				response(200).json([makeWorkspace({ id: WORKSPACE })])
			),
			http.get('/monitoring/engines', ({ response }) =>
				response(200).json([{ id: ENGINE, name: 'trino', kind: 'trino', class: 'federated' }])
			),
			http.get('/engines/{id}/monitoring/workers', ({ response }) =>
				response(200).json({ reported: false, items: [] })
			),
			http.get('/engines/{id}/monitoring/cluster', ({ response }) =>
				response(200).json({
					latest: {
						captured_at: new Date().toISOString(),
						active_workers: 3,
						running_queries: 2,
						queued_queries: 0,
						blocked_queries: 0,
						total_memory_bytes: 100,
						free_memory_bytes: 40
					},
					series: [
						{
							captured_at: new Date().toISOString(),
							active_workers: 3,
							running_queries: 2,
							queued_queries: 0,
							blocked_queries: 0
						}
					]
				})
			),
			// The live push stream (#733): stays open until the page aborts it.
			mswHttp.get(
				'/api/v1/engines/:id/monitoring/events',
				() =>
					new HttpResponse(new ReadableStream({ start() {} }), {
						status: 200,
						headers: { 'Content-Type': 'text/event-stream' }
					})
			)
		);
	});

	it('renders the cluster tiles and hides the engine selector with one engine', async () => {
		render(MonitoringPage);

		expect(await screen.findByText('Workers')).toBeTruthy();
		// The tile and, now that a single snapshot is drawn, the chart legend.
		expect(screen.getAllByText('Running').length).toBeGreaterThan(0);
		// The tile and the workers chart's axis both read 3.
		await waitFor(() => expect(screen.getAllByText('3').length).toBeGreaterThan(0));
		expect(screen.queryByLabelText('Engine')).toBeNull();
	});

	// #1239: Retry after a failed engine list runs the page's whole loading sequence.
	it('loads the cluster after a failed engine list is retried', async () => {
		let failing = true;
		server.use(
			http.get('/monitoring/engines', ({ response }) =>
				failing
					? (HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never)
					: response(200).json([{ id: ENGINE, name: 'trino', kind: 'trino', class: 'federated' }])
			)
		);
		render(MonitoringPage);

		await screen.findByRole('button', { name: 'Try again' });
		expect(screen.queryByText('Workers')).toBeNull();
		failing = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));

		expect(await screen.findByText('Workers')).toBeTruthy();
		expect(screen.queryByText('No cluster snapshot')).toBeNull();
	});

	it('offers a five-minute window and pauses live updates', async () => {
		render(MonitoringPage);
		expect(await screen.findByText('Workers')).toBeTruthy();

		const window = screen.getByLabelText('Window');
		expect(within(window).getByRole('option', { name: 'Last 5 minutes' })).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Pause live updates' }));
		expect(screen.getByRole('button', { name: 'Resume live updates' })).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Resume live updates' }));
		expect(await screen.findByRole('button', { name: 'Pause live updates' })).toBeTruthy();
	});

	it('shows a health card per engine and selects one', async () => {
		const other = '00000000-0000-0000-0000-0000000000e2';
		server.use(
			http.get('/monitoring/engines', ({ response }) =>
				response(200).json([
					{ id: ENGINE, name: 'trino', kind: 'trino', class: 'federated' },
					{ id: other, name: 'trino-b', kind: 'trino', class: 'federated' }
				])
			),
			http.get('/engines/{id}/queues', ({ params, response }) =>
				response(200).json({
					engine_id: params.id,
					classes: [
						{
							class: 'interactive',
							max_running: 5,
							max_queued: 10,
							queue_timeout_ms: 1000,
							runtime_timeout_ms: 2000,
							running: 2,
							queued: 1,
							oldest_wait_ms: null
						}
					]
				})
			)
		);
		render(MonitoringPage);

		expect(await screen.findByRole('heading', { name: 'Engines' })).toBeTruthy();
		const second = await screen.findByRole('button', { name: /trino-b/ });
		expect(within(second).getByText('Healthy')).toBeTruthy();
		expect(within(second).getByText('Interactive: 2 running · 1 queued')).toBeTruthy();

		await fireEvent.click(second);
		await waitFor(() => expect(second.getAttribute('aria-pressed')).toBe('true'));
	});

	// #1233: the execution link of a query opens that execution in History.
	it('links a query to its execution in History', async () => {
		const EXECUTION = '00000000-0000-0000-0000-0000000000e9';
		const query = {
			trino_query_id: 'q-linked',
			execution_id: EXECUTION,
			state: 'finished',
			user: 'ada',
			sql_first_line: 'SELECT linked',
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z',
			elapsed_ms: 100
		};
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ response }) =>
				response(200).json({ items: [query] })
			),
			http.get('/engines/{id}/monitoring/queries/{query_id}', ({ response }) =>
				response(200).json({ ...query, sql: 'SELECT linked' })
			)
		);
		render(MonitoringPage);

		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await fireEvent.click(await screen.findByText('SELECT linked'));
		await fireEvent.click(await screen.findByRole('button', { name: EXECUTION }));

		expect(nav.goto).toHaveBeenCalledWith(`/history?execution=${EXECUTION}`);
	});

	// The API sends the engine's message only to who ran the query.
	it.each([
		['failed', undefined, true],
		['failed', 'Column secret not found', false],
		['finished', undefined, false]
	] as const)('explains a %s query without the message', async (state, message, explained) => {
		const query = {
			trino_query_id: 'q-failed',
			state,
			user: 'ada',
			sql_first_line: 'SELECT broken',
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z',
			elapsed_ms: 100
		};
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ response }) =>
				response(200).json({ items: [query] })
			),
			http.get('/engines/{id}/monitoring/queries/{query_id}', ({ response }) =>
				response(200).json({ ...query, sql: 'SELECT broken', error_message: message })
			)
		);
		render(MonitoringPage);

		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await fireEvent.click(await screen.findByText('SELECT broken'));
		await screen.findByText('Query id');

		const hidden = "This query failed. Only who ran it sees the engine's message.";
		expect(screen.queryByText(hidden) !== null).toBe(explained);
	});

	// #1238: duration and CPU are ordered by the server across every page, and a
	// costly query that is not on the first page can be loaded.
	it('asks the server to sort by duration and shows its order', async () => {
		const base = {
			state: 'finished',
			user: 'ada',
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z'
		};
		const sorts: (string | null)[] = [];
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ request, response }) => {
				const sort = new URL(request.url).searchParams.get('sort');
				sorts.push(sort);
				const fast = {
					...base,
					trino_query_id: 'fast',
					sql_first_line: 'SELECT fast',
					elapsed_ms: 100
				};
				const slow = {
					...base,
					trino_query_id: 'slow',
					sql_first_line: 'SELECT slow',
					elapsed_ms: 5000
				};
				return response(200).json({ items: sort === 'elapsed_ms' ? [slow, fast] : [fast, slow] });
			})
		);
		render(MonitoringPage);

		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await screen.findByText('SELECT fast');
		await fireEvent.change(screen.getByLabelText('Sort by'), { target: { value: 'elapsed' } });

		await waitFor(() => expect(sorts).toContain('elapsed_ms'));
		await waitFor(() =>
			expect(within(screen.getAllByRole('row')[1]).getByText('SELECT slow')).toBeTruthy()
		);
	});

	it('loads more queries, including a costly one beyond the first page', async () => {
		const row = (id: string, elapsed: number) => ({
			trino_query_id: id,
			state: 'finished',
			user: 'ada',
			sql_first_line: `SELECT ${id}`,
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z',
			elapsed_ms: elapsed
		});
		const offsets: string[] = [];
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ request, response }) => {
				const params = new URL(request.url).searchParams;
				offsets.push(params.get('offset') ?? '');
				return Number(params.get('offset')) > 0
					? response(200).json({ items: [row('costly', 90_000)], next_offset: null })
					: response(200).json({ items: [row('cheap', 5)], next_offset: 1 });
			})
		);
		render(MonitoringPage);

		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await screen.findByText('SELECT cheap');
		expect(screen.queryByText('SELECT costly')).toBeNull();

		await fireEvent.click(await loadMoreButton());

		expect(await screen.findByText('SELECT costly')).toBeTruthy();
		expect(offsets).toContain('1');
		expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull();
	});

	describe('long lists (#1238)', () => {
		const row = (id: string) => ({
			trino_query_id: id,
			state: 'finished',
			user: 'ada',
			sql_first_line: `SELECT ${id}`,
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z',
			elapsed_ms: 10
		});
		const ids = (from: number, to: number) =>
			Array.from({ length: to - from }, (_, i) => row(`q${from + i}`));

		it('counts one query in the singular', async () => {
			server.use(
				http.get('/engines/{id}/monitoring/queries', ({ response }) =>
					response(200).json({ items: [row('only')] })
				)
			);
			render(MonitoringPage);

			await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
			expect(await screen.findByText('1 query shown')).toBeTruthy();
		});

		it('continues with the filters the list was read with, not the ones typed since', async () => {
			const asked: (string | null)[] = [];
			server.use(
				http.get('/engines/{id}/monitoring/queries', ({ request, response }) => {
					const params = new URL(request.url).searchParams;
					asked.push(params.get('q'));
					return Number(params.get('offset')) > 0
						? response(200).json({ items: [row('second')], next_offset: null })
						: response(200).json({ items: [row('first')], next_offset: 1 });
				})
			);
			render(MonitoringPage);
			await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
			await screen.findByText('SELECT first');

			await fireEvent.input(screen.getByLabelText('SQL contains'), {
				target: { value: 'customers' }
			});
			await fireEvent.click(await loadMoreButton());

			expect(await screen.findByText('SELECT second')).toBeTruthy();
			expect(asked.at(-1)).toBeNull();
		});

		it('does not offer more while the list is being read again', async () => {
			let slow = false;
			server.use(
				http.get('/engines/{id}/monitoring/queries', async ({ request, response }) => {
					if (slow && new URL(request.url).searchParams.get('sort') === 'cpu_ms') await delay(300);
					return response(200).json({ items: [row('first')], next_offset: 1 });
				})
			);
			render(MonitoringPage);
			await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
			await screen.findByText('SELECT first');
			await loadMoreButton();

			slow = true;
			await fireEvent.change(screen.getByLabelText('Sort by'), { target: { value: 'cpu' } });

			await waitFor(() =>
				expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Load more' }).disabled).toBe(
					true
				)
			);
			await waitFor(() =>
				expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Load more' }).disabled).toBe(
					false
				)
			);
		});

		it('does not carry a slow Load more over to another engine', async () => {
			const B = '00000000-0000-0000-0000-0000000000e2';
			server.use(
				http.get('/monitoring/engines', ({ response }) =>
					response(200).json([
						{ id: ENGINE, name: 'trino', kind: 'trino', class: 'federated' },
						{ id: B, name: 'trino-b', kind: 'trino', class: 'federated' }
					])
				),
				http.get('/engines/{id}/queues', ({ params, response }) =>
					response(200).json({ engine_id: params.id, classes: [] })
				),
				http.get('/engines/{id}/monitoring/queries', async ({ params, request, response }) => {
					const offset = Number(new URL(request.url).searchParams.get('offset'));
					if (offset > 0) await delay(params.id === ENGINE ? 300 : 900);
					return response(200).json({ items: [row(`of-${params.id}`)], next_offset: 1 });
				})
			);
			render(MonitoringPage);
			await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
			await screen.findByText(`SELECT of-${ENGINE}`);
			// Engine A's Load more is slow; the user moves on to engine B.
			await fireEvent.click(await loadMoreButton());
			await fireEvent.change(await screen.findByLabelText('Engine'), { target: { value: B } });
			await screen.findByText(`SELECT of-${B}`);

			// B can load more right away, not when A answers...
			await fireEvent.click(await loadMoreButton());
			expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Load more' }).disabled).toBe(
				true
			);
			// ...and A answering must not release B's own request in progress.
			await new Promise((resolve) => setTimeout(resolve, 450));
			expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Load more' }).disabled).toBe(
				true
			);
			await waitFor(() =>
				expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Load more' }).disabled).toBe(
					false
				)
			);
		});

		it('stops reading pages once another engine has taken over', async () => {
			const B = '00000000-0000-0000-0000-0000000000e2';
			let slowRefresh = false;
			const reads: string[] = [];
			server.use(
				http.get('/monitoring/engines', ({ response }) =>
					response(200).json([
						{ id: ENGINE, name: 'trino', kind: 'trino', class: 'federated' },
						{ id: B, name: 'trino-b', kind: 'trino', class: 'federated' }
					])
				),
				http.get('/engines/{id}/queues', ({ params, response }) =>
					response(200).json({ engine_id: params.id, classes: [] })
				),
				http.get('/engines/{id}/monitoring/queries', async ({ params, request, response }) => {
					const query = new URL(request.url).searchParams;
					const offset = Number(query.get('offset'));
					const limit = Number(query.get('limit'));
					if (slowRefresh && params.id === ENGINE) {
						reads.push(`${params.id}:${offset}`);
						await delay(300);
					}
					return response(200).json({
						items: ids(offset, offset + limit),
						next_offset: offset + limit
					});
				})
			);
			render(MonitoringPage);
			await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
			await screen.findByText('SELECT q0');
			await fireEvent.click(await loadMoreButton());
			await screen.findByText('100 queries shown');
			await fireEvent.click(await loadMoreButton());
			await screen.findByText('150 queries shown');

			// A refresh of engine A reads three pages of 50; the user leaves after the first.
			slowRefresh = true;
			await fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
			await waitFor(() => expect(reads).toHaveLength(1));
			await fireEvent.change(await screen.findByLabelText('Engine'), { target: { value: B } });
			await new Promise((resolve) => setTimeout(resolve, 800));

			expect(reads).toHaveLength(1);
		});

		it('lists a query once when a refresh reads it on two pages', async () => {
			let refreshing = false;
			let refreshReads = 0;
			server.use(
				http.get('/engines/{id}/monitoring/queries', ({ request, response }) => {
					const offset = Number(new URL(request.url).searchParams.get('offset'));
					if (!refreshing) {
						return offset === 0
							? response(200).json({ items: ids(0, 50), next_offset: 50 })
							: response(200).json({ items: ids(50, 110), next_offset: null });
					}
					refreshReads++;
					// A running query moved up between the two reads: q99 is at the end of
					// the first page and at the start of the next one.
					return offset === 0
						? response(200).json({ items: ids(0, 100), next_offset: 100 })
						: response(200).json({ items: ids(99, 110), next_offset: null });
				})
			);
			render(MonitoringPage);
			await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
			await screen.findByText('SELECT q0');
			await fireEvent.click(await loadMoreButton());
			expect(await screen.findByText('110 queries shown')).toBeTruthy();

			refreshing = true;
			await fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));

			await waitFor(() => expect(refreshReads).toBe(2));
			await new Promise((resolve) => setTimeout(resolve, 50));
			expect(screen.getAllByText('SELECT q99')).toHaveLength(1);
			expect(screen.getByText('110 queries shown')).toBeTruthy();
		});
	});

	it('says that a peak memory sort only covers the loaded queries', async () => {
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ response }) =>
				response(200).json({
					items: [
						{
							trino_query_id: 'q1',
							state: 'finished',
							user: 'ada',
							sql_first_line: 'SELECT one',
							catalog: 'lake',
							created_at: '2026-10-01T12:00:00Z'
						}
					],
					next_offset: 1
				})
			)
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await screen.findByText('SELECT one');
		expect(screen.queryByText(/loaded so far/)).toBeNull();

		await fireEvent.change(screen.getByLabelText('Sort by'), { target: { value: 'memory' } });

		expect(await screen.findByText(/loaded so far/)).toBeTruthy();
	});

	// #1230: everyone's queries follow view_all_queries, never the role.
	it.each([
		['view_all_queries', true],
		['create_connection', false]
	])('offers Everyone with %s: %s, whatever the role says', async (action, offered) => {
		authStore.set(makeMe({ role: 'admin', global_actions: [action] as never }));
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ response }) =>
				response(200).json({ items: [] })
			)
		);
		render(MonitoringPage);

		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		const scope = (await screen.findByLabelText('Scope')) as HTMLSelectElement;

		expect([...scope.options].some((option) => option.text === 'Everyone')).toBe(offered);
	});

	it('marks a read-only catalog and disables its maintenance buttons (#996)', async () => {
		const RO = '00000000-0000-0000-0000-0000000000a1';
		const RW = '00000000-0000-0000-0000-0000000000b1';
		const row = (catalog: string, name: string, mode?: 'managed') => ({
			catalog_id: catalog,
			catalog_name: name,
			namespace: 'sales',
			table_name: 'orders',
			health_score: 40,
			needs_compaction: true,
			needs_snapshot_expiry: false,
			maintenance_mode: mode,
			due_operations: [] as TableHealth['due_operations']
		});
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({
						id: RO,
						name: 'sumeh_demo',
						origin: 'source',
						provider_kind: 'unity',
						table_health: true,
						read_only: true
					}),
					makeMetadataCatalog({ id: RW, name: 'Lake', origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', ({ params, response }) =>
				response(200).json([
					params.catalog_id === RO ? row(RO, 'sumeh_demo') : row(RW, 'Lake', 'managed')
				])
			),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([]))
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));

		// The first catalog (sorted as returned) is the read-only one.
		await screen.findByText('sales.orders');
		expect(screen.getByRole('note').textContent).toContain('read-only');
		const runMaintenance = screen.getByRole('button', { name: 'Run maintenance…' });
		expect((runMaintenance as HTMLButtonElement).disabled).toBe(true);
		expect((screen.getByRole('button', { name: 'Configure' }) as HTMLButtonElement).disabled).toBe(
			false
		);

		// A writable catalog keeps its button and shows no note.
		await fireEvent.change(screen.getByLabelText('Catalog'), { target: { value: RW } });
		const runNow = await screen.findByRole('button', { name: 'Run now' });
		expect((runNow as HTMLButtonElement).disabled).toBe(false);
		expect(screen.queryByRole('note')).toBeNull();
	});

	it('filters Iceberg health by schema and opens the maintenance editor', async () => {
		const CATALOG = '00000000-0000-0000-0000-0000000000c1';
		const healthQueries: URLSearchParams[] = [];
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: CATALOG, origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', ({ request, response }) => {
				healthQueries.push(new URL(request.url).searchParams);
				return response(200).json([
					{
						catalog_id: CATALOG,
						catalog_name: 'lake',
						namespace: 'sales',
						table_name: 'orders',
						health_score: 80,
						needs_compaction: false,
						needs_snapshot_expiry: false,
						due_operations: []
					}
				]);
			}),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([])),
			http.get('/catalogs/{catalog_id}/tables/{namespace}/{table}/maintenance', ({ response }) =>
				response(200).json(makeTableMaintenance({ properties: {} }))
			)
		);
		render(MonitoringPage);

		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		await screen.findByText('sales.orders');

		await fireEvent.input(screen.getByLabelText('Schema'), { target: { value: 'sales' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
		await waitFor(() => expect(healthQueries.at(-1)?.get('ns')).toBe('sales'));

		await fireEvent.click(screen.getByRole('button', { name: 'Configure' }));
		const dialog = await screen.findByRole('dialog');
		expect(await within(dialog).findByText(/has no maintenance parameters/)).toBeTruthy();
		expect(within(dialog).getByText('Optimize')).toBeTruthy();
	});

	// #1236: the maintenance drawer asks before Escape or the close button throws
	// away an edited policy, and not when nothing was changed.
	it('asks before the maintenance drawer closes with edits', async () => {
		const CATALOG = '00000000-0000-0000-0000-0000000000c1';
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: CATALOG, origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', ({ response }) =>
				response(200).json([
					{
						catalog_id: CATALOG,
						catalog_name: 'lake',
						namespace: 'sales',
						table_name: 'orders',
						health_score: 80,
						needs_compaction: false,
						needs_snapshot_expiry: false,
						due_operations: []
					}
				])
			),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([])),
			http.get('/catalogs/{catalog_id}/tables/{namespace}/{table}/maintenance', ({ response }) =>
				response(200).json(makeTableMaintenance({ properties: {} }))
			)
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		await screen.findByText('sales.orders');
		await fireEvent.click(screen.getByRole('button', { name: 'Configure' }));
		const drawer = await screen.findByRole('dialog');
		const form = within(drawer);
		await form.findByLabelText('Writer commit interval (seconds)');
		const cancel = () => {
			const event = new Event('cancel', { cancelable: true });
			drawer.dispatchEvent(event);
			return event;
		};

		// Untouched: Escape closes the drawer.
		await waitFor(() => expect(cancel().defaultPrevented).toBe(false));
	});

	it('keeps the maintenance drawer open and asks once the policy was edited', async () => {
		const CATALOG = '00000000-0000-0000-0000-0000000000c1';
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: CATALOG, origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', ({ response }) =>
				response(200).json([
					{
						catalog_id: CATALOG,
						catalog_name: 'lake',
						namespace: 'sales',
						table_name: 'orders',
						health_score: 80,
						needs_compaction: false,
						needs_snapshot_expiry: false,
						due_operations: []
					}
				])
			),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([])),
			http.get('/catalogs/{catalog_id}/tables/{namespace}/{table}/maintenance', ({ response }) =>
				response(200).json(makeTableMaintenance({ properties: {} }))
			)
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		await screen.findByText('sales.orders');
		await fireEvent.click(screen.getByRole('button', { name: 'Configure' }));
		const drawer = await screen.findByRole('dialog');
		const form = within(drawer);
		const interval = (await form.findByLabelText(
			'Writer commit interval (seconds)'
		)) as HTMLInputElement;

		await fireEvent.input(interval, { target: { value: '120' } });
		const event = new Event('cancel', { cancelable: true });
		drawer.dispatchEvent(event);
		expect(event.defaultPrevented).toBe(true);
		expect(await form.findByRole('alertdialog', { name: 'Discard unsaved changes?' })).toBeTruthy();
		expect(interval.value).toBe('120');
	});

	// #1025: the cluster chart is part of the page whatever the window holds.
	// #1220: Run now starts the next due operation, which can expire snapshots or
	// delete files, so it asks first and sends nothing until confirmed.
	const DUE_CATALOG = '00000000-0000-0000-0000-0000000000c1';
	const MAINTENANCE = '/catalogs/{catalog_id}/tables/{namespace}/{table}/maintenance';

	function dueTablePage(plan: 'due' | 'none' | 'fails') {
		const runs: { operation?: string }[] = [];
		let failRun = false;
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: DUE_CATALOG, origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', ({ response }) =>
				response(200).json([
					{
						catalog_id: DUE_CATALOG,
						catalog_name: 'lake',
						namespace: 'sales',
						table_name: 'orders',
						health_score: 80,
						needs_compaction: false,
						needs_snapshot_expiry: true,
						due_operations: ['expire_snapshots'],
						maintenance_mode: 'managed'
					}
				])
			),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([])),
			http.post(`${MAINTENANCE}/dry-run`, ({ response }) =>
				plan === 'fails'
					? HttpResponse.json({ code: 'service_unavailable', message: 'down' }, { status: 503 })
					: response(200).json(
							plan === 'none'
								? makeMaintenancePlan({
										plan: makeMaintenancePlan().plan.map((step) => ({
											...step,
											would_run: false
										}))
									})
								: makeMaintenancePlan()
						)
			),
			http.post(`${MAINTENANCE}/runs`, async ({ request, response }) => {
				runs.push((await request.json()) as { operation?: string });
				return failRun
					? HttpResponse.json({ code: 'service_unavailable', message: 'down' }, { status: 503 })
					: response(202).json(makeMaintenanceRun());
			})
		);
		return {
			runs,
			failRuns() {
				failRun = true;
			}
		};
	}

	async function openRunNow() {
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		await screen.findByText('sales.orders');
		await fireEvent.click(screen.getByRole('button', { name: 'Run now' }));
		return within(await screen.findByRole('dialog', { name: 'Run now' }));
	}

	it('names the table and the due operation before Run now starts it (#1220)', async () => {
		const page = dueTablePage('due');
		const dialog = await openRunNow();

		expect(dialog.getByText('lake.sales.orders')).toBeTruthy();
		expect(await dialog.findByText(/This starts Expire snapshots on the table now/)).toBeTruthy();
		expect(dialog.getByText(/time travel to them stops working/)).toBeTruthy();
		expect(page.runs).toEqual([]);

		await fireEvent.click(dialog.getByRole('button', { name: 'Run now' }));
		await waitFor(() => expect(page.runs).toEqual([{ operation: 'expire_snapshots' }]));
	});

	// CodeRabbit on #1283: a plan that answers late, after another table's dialog
	// opened, must not choose that table's operation or lock its confirmation.
	it('ignores a plan that answers after another table was opened (#1220)', async () => {
		const runs: { path: string; operation?: string }[] = [];
		const row = (table: string) =>
			makeTableHealth({
				catalog_id: DUE_CATALOG,
				table_name: table,
				needs_snapshot_expiry: true,
				due_operations: ['expire_snapshots'],
				maintenance_mode: 'managed'
			});
		const nothingDue = makeMaintenancePlan({
			plan: makeMaintenancePlan().plan.map((step) => ({ ...step, would_run: false }))
		});
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: DUE_CATALOG, origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', ({ response }) =>
				response(200).json([row('orders'), row('payments')])
			),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([])),
			http.post(`${MAINTENANCE}/dry-run`, async ({ params, response }) => {
				// The first table answers late, and with "nothing due".
				if (params.table === 'orders') {
					await delay(300);
					return response(200).json(nothingDue);
				}
				return response(200).json(makeMaintenancePlan());
			}),
			http.post(`${MAINTENANCE}/runs`, async ({ params, request, response }) => {
				runs.push({
					path: String(params.table),
					...((await request.json()) as { operation?: string })
				});
				return response(202).json(makeMaintenanceRun());
			})
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		await screen.findByText('sales.payments');

		const [ordersRun, paymentsRun] = screen.getAllByRole('button', { name: 'Run now' });
		await fireEvent.click(ordersRun);
		await fireEvent.click(
			within(await screen.findByRole('dialog', { name: 'Run now' })).getByRole('button', {
				name: 'Cancel'
			})
		);
		await fireEvent.click(paymentsRun);
		const dialog = within(await screen.findByRole('dialog', { name: 'Run now' }));
		await dialog.findByText(/This starts Expire snapshots/);

		// The first answer lands now and changes nothing.
		await delay(400);
		expect(dialog.queryByText(/No operation is due/)).toBeNull();
		await fireEvent.click(dialog.getByRole('button', { name: 'Run now' }));
		await waitFor(() =>
			expect(runs).toEqual([{ path: 'payments', operation: 'expire_snapshots' }])
		);
	});

	it('sends nothing when Run now is cancelled (#1220)', async () => {
		const page = dueTablePage('due');
		const dialog = await openRunNow();
		await dialog.findByText(/This starts Expire snapshots/);

		await fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }));
		expect(page.runs).toEqual([]);
	});

	it('says the operation is unknown and lists what could start (#1220)', async () => {
		const page = dueTablePage('fails');
		const dialog = await openRunNow();

		expect(
			await dialog.findByText(/could not tell in advance which operation is due/)
		).toBeTruthy();
		expect(dialog.getByText(/Optimize rewrites the table's small data files/)).toBeTruthy();
		expect(dialog.getByText(/Expire snapshots permanently removes/)).toBeTruthy();
		expect(dialog.getByText(/Remove orphan files permanently deletes/)).toBeTruthy();

		await fireEvent.click(dialog.getByRole('button', { name: 'Run now' }));
		await waitFor(() => expect(page.runs).toEqual([{ operation: 'next_due' }]));
	});

	it('blocks Run now when nothing is due (#1220)', async () => {
		const page = dueTablePage('none');
		const dialog = await openRunNow();

		expect(await dialog.findByText(/No operation is due on this table now/)).toBeTruthy();
		expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Run now' }).disabled).toBe(true);
		expect(page.runs).toEqual([]);
	});

	it('keeps the dialog open with the error when the run is refused (#1220)', async () => {
		const page = dueTablePage('due');
		page.failRuns();
		const dialog = await openRunNow();
		await dialog.findByText(/This starts Expire snapshots/);

		await fireEvent.click(dialog.getByRole('button', { name: 'Run now' }));
		expect(await dialog.findByText('The service is unavailable.')).toBeTruthy();
		expect(screen.getByRole('dialog', { name: 'Run now' })).toBeTruthy();
	});

	it('draws the cluster chart for a window with a single snapshot', async () => {
		render(MonitoringPage);

		expect(await screen.findByRole('slider', { name: 'Queries' })).toBeTruthy();
	});

	// #1266: memory and workers have their own charts over the queries chart's time axis.
	describe('memory and worker history (#1266)', () => {
		const at = (minute: number) => `2026-10-28T12:0${minute}:00Z`;
		const point = (minute: number, extra: Record<string, unknown> = {}) => ({
			captured_at: at(minute),
			active_workers: 3,
			running_queries: 1,
			queued_queries: 0,
			blocked_queries: 0,
			total_memory_bytes: 100,
			free_memory_bytes: 40,
			...extra
		});
		const cluster = (series: ReturnType<typeof point>[]) =>
			server.use(
				http.get('/engines/{id}/monitoring/cluster', ({ response }) =>
					response(200).json({ latest: series[series.length - 1] ?? null, series })
				)
			);

		it('draws memory used and active workers beside the queries chart', async () => {
			cluster([point(0), point(1, { free_memory_bytes: 0, active_workers: 4 }), point(2)]);
			render(MonitoringPage);

			const memory = await screen.findByRole('slider', { name: 'Memory used over time' });
			expect(memory.getAttribute('aria-valuetext')).toContain('Memory used 60 %');
			const workers = await screen.findByRole('slider', { name: 'Active workers over time' });
			expect(workers.getAttribute('aria-valuetext')).toContain('Workers 3 workers');
			// A full engine is 100%, not a missing value.
			await fireEvent.keyDown(memory, { key: 'Home' });
			await fireEvent.keyDown(memory, { key: 'ArrowRight' });
			expect(memory.getAttribute('aria-valuetext')).toContain('Memory used 100 %');
			// All three charts span the same instants.
			const spans = ['Queries', 'Memory used over time', 'Active workers over time'].map((name) =>
				screen.getByRole('slider', { name }).getAttribute('aria-valuemax')
			);
			expect(new Set(spans)).toEqual(new Set(['2']));
		});

		it('reads a full engine as 100% used on the tile, not as missing', async () => {
			cluster([point(0, { free_memory_bytes: 0 })]);
			render(MonitoringPage);

			await screen.findByRole('slider', { name: 'Memory used over time' });
			expect(screen.getByText('100%')).toBeTruthy();
		});

		it('shows a missing memory sample as a gap and keeps the time axis', async () => {
			cluster([
				point(0),
				point(1, { total_memory_bytes: null, free_memory_bytes: null }),
				point(2)
			]);
			render(MonitoringPage);

			const memory = await screen.findByRole('slider', { name: 'Memory used over time' });
			// Three instants, the middle one without a value.
			expect(memory.getAttribute('aria-valuemax')).toBe('2');
			await fireEvent.keyDown(memory, { key: 'Home' });
			await fireEvent.keyDown(memory, { key: 'ArrowRight' });
			expect(memory.getAttribute('aria-valuetext')).not.toContain('0 %');
			// The two samples either side are lone dots, not joined across the gap.
			expect(memory.querySelectorAll('circle').length).toBe(2);
			expect(memory.querySelectorAll('path').length).toBe(1);
			expect(memory.querySelector('path')?.getAttribute('d')?.match(/M/g)).toHaveLength(2);
		});

		it('says when the engine reports no memory at all', async () => {
			cluster([
				point(0, { total_memory_bytes: null, free_memory_bytes: null }),
				point(1, { total_memory_bytes: null, free_memory_bytes: null })
			]);
			render(MonitoringPage);

			expect(await screen.findByRole('img', { name: 'Memory used over time' })).toBeTruthy();
			expect(
				screen.getAllByText('This engine did not report memory in this window.').length
			).toBeGreaterThan(0);
			// Workers are still drawn.
			expect(screen.getByRole('slider', { name: 'Active workers over time' })).toBeTruthy();
		});

		it('names one worker in the singular', async () => {
			cluster([point(0, { active_workers: 1 })]);
			render(MonitoringPage);

			const workers = await screen.findByRole('slider', { name: 'Active workers over time' });
			expect(workers.getAttribute('aria-valuetext')).toContain('Workers 1 worker.');
		});

		it('draws one sample as a dot', async () => {
			cluster([point(0)]);
			render(MonitoringPage);

			const memory = await screen.findByRole('slider', { name: 'Memory used over time' });
			expect(memory.querySelectorAll('circle').length).toBe(1);
		});
	});

	describe('what the coordinator UI reports (#1336)', () => {
		const at = (n: number) => new Date(Date.UTC(2026, 11, 6, 10, 0, n)).toISOString();
		const base = (n: number, extra = {}) => ({
			captured_at: at(n),
			active_workers: 2,
			running_queries: 1,
			queued_queries: 0,
			blocked_queries: 0,
			total_memory_bytes: 1000,
			free_memory_bytes: 600,
			...extra
		});

		it('shows drivers, reserved memory and the rates, and draws them when they move', async () => {
			const series = [
				base(0),
				base(10, { rows_per_second: 10, cpu_seconds_per_second: 0.5 }),
				base(20, {
					running_drivers: 12,
					total_processors: 32,
					reserved_memory_bytes: 2048,
					rows_per_second: 40,
					cpu_seconds_per_second: 1.5
				})
			];
			server.use(
				http.get('/engines/{id}/monitoring/cluster', ({ response }) =>
					response(200).json({ latest: series[2], series })
				)
			);
			render(MonitoringPage);

			expect(await screen.findByText('Drivers')).toBeTruthy();
			expect(screen.getByText('12')).toBeTruthy();
			expect(screen.getByText('2.0 KiB')).toBeTruthy();
			expect(
				await screen.findByRole('slider', { name: 'Rows read per second over time' })
			).toBeTruthy();
			expect(screen.getByRole('slider', { name: 'CPU cores busy over time' })).toBeTruthy();
		});

		it('says there are no queries, instead of a flat chart, when every rate is zero', async () => {
			const series = [
				base(0),
				base(10, { running_drivers: 0, rows_per_second: 0, cpu_seconds_per_second: 0 }),
				base(20, { running_drivers: 0, rows_per_second: 0, cpu_seconds_per_second: 0 })
			];
			server.use(
				http.get('/engines/{id}/monitoring/cluster', ({ response }) =>
					response(200).json({ latest: series[2], series })
				)
			);
			render(MonitoringPage);

			expect(await screen.findByText('No queries in this window.')).toBeTruthy();
			expect(screen.queryByRole('slider', { name: 'Rows read per second over time' })).toBeNull();
		});

		it('keeps the rate charts when only the latest sample came from the REST fallback', async () => {
			const series = [
				base(0, { rows_per_second: 5, cpu_seconds_per_second: 0.5 }),
				base(10, { rows_per_second: 40, cpu_seconds_per_second: 1.5 }),
				base(20) // the UI failed once: no UI fields at all
			];
			server.use(
				http.get('/engines/{id}/monitoring/cluster', ({ response }) =>
					response(200).json({ latest: series[2], series })
				)
			);
			render(MonitoringPage);
			expect(
				await screen.findByRole('slider', { name: 'Rows read per second over time' })
			).toBeTruthy();
		});

		it('says nothing about activity before there is a rate', async () => {
			const series = [base(0, { running_drivers: 0 })];
			server.use(
				http.get('/engines/{id}/monitoring/cluster', ({ response }) =>
					response(200).json({ latest: series[0], series })
				)
			);
			render(MonitoringPage);
			expect(await screen.findByText('Drivers')).toBeTruthy();
			expect(screen.queryByText('No queries in this window.')).toBeNull();
		});

		it('lists the nodes, and says so when they are not reported', async () => {
			render(MonitoringPage);
			expect(await screen.findByText('The nodes are not reported')).toBeTruthy();

			server.use(
				http.get('/engines/{id}/monitoring/workers', ({ response }) =>
					response(200).json({
						reported: true,
						captured_at: new Date().toISOString(),
						items: [
							{
								node_id: 'w1',
								node_ip: '10.0.0.7',
								version: '484',
								state: 'active',
								reported: true,
								process_cpu_load: 0.25,
								heap_used_bytes: 1048576,
								heap_available_bytes: 2097152,
								pool_reserved_bytes: 0,
								pool_max_bytes: 1048576,
								non_heap_used_bytes: 524288
							},
							{ node_id: 'w2', node_ip: '10.0.0.8', state: 'active', reported: false }
						]
					})
				)
			);
			await fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
			expect(await screen.findByText('10.0.0.7')).toBeTruthy();
			expect(screen.getByText('25%')).toBeTruthy();
			expect(screen.getByText("The node's status could not be read.")).toBeTruthy();
		});
	});

	it('keeps the cluster chart, with a note, for a window with no snapshot', async () => {
		server.use(
			http.get('/engines/{id}/monitoring/cluster', ({ response }) =>
				// The latest snapshot is older than the window, as when the poller was off.
				response(200).json({
					latest: {
						captured_at: '2026-01-01T00:00:00Z',
						active_workers: 1,
						running_queries: 0,
						queued_queries: 0,
						blocked_queries: 0,
						total_memory_bytes: 100,
						free_memory_bytes: 40
					},
					series: []
				})
			)
		);
		render(MonitoringPage);

		expect(await screen.findByRole('img', { name: 'Queries' })).toBeTruthy();
		expect(screen.getAllByText('No snapshots in this window yet.').length).toBeGreaterThan(0);
	});

	it('has no separate Maintenance tab: Iceberg health carries it (#1014)', async () => {
		render(MonitoringPage);

		await screen.findByRole('tab', { name: 'Iceberg health' });

		expect(screen.getAllByRole('tab').map((tab) => tab.textContent?.trim())).toEqual([
			'Cluster',
			'Queries',
			'Iceberg health'
		]);
	});

	it('exports every query page with the current filters', async () => {
		const row = (id: string) => ({
			trino_query_id: id,
			state: 'finished',
			user: 'ada',
			sql_first_line: `SELECT ${id}`,
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z'
		});
		const requests: URLSearchParams[] = [];
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ request, response }) => {
				const params = new URL(request.url).searchParams;
				requests.push(params);
				const offset = Number(params.get('offset') ?? 0);
				return response(200).json(
					offset === 0
						? { items: [row('q1')], next_offset: 1 }
						: { items: [row('q2')], next_offset: null }
				);
			})
		);
		render(MonitoringPage);

		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await screen.findByText('SELECT q1');
		await fireEvent.input(screen.getByLabelText('SQL contains'), {
			target: { value: 'orders' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Export CSV' }));

		await waitFor(() => expect(requests.some((params) => params.get('offset') === '1')).toBe(true));
		const exported = requests.filter((params) => params.get('q') === 'orders');
		expect(exported.map((params) => params.get('offset'))).toEqual(['0', '1']);
		expect(exported[0]?.get('limit')).toBe('100');
	});

	it('loads a custom cluster window', async () => {
		const windows: string[] = [];
		server.use(
			http.get('/engines/{id}/monitoring/cluster', ({ request, response }) => {
				windows.push(new URL(request.url).searchParams.get('window') ?? '');
				return response(200).json({
					latest: {
						captured_at: new Date().toISOString(),
						active_workers: 1,
						running_queries: 1,
						queued_queries: 0,
						blocked_queries: 0,
						total_memory_bytes: 100,
						free_memory_bytes: 50
					},
					series: []
				});
			})
		);
		render(MonitoringPage);
		await screen.findByText('Workers');

		await fireEvent.change(screen.getByLabelText('Window'), { target: { value: 'custom' } });
		const input = screen.getByLabelText('Window (e.g. 90m)');
		await fireEvent.input(input, { target: { value: '90m' } });
		await fireEvent.keyDown(input, { key: 'Enter' });

		await waitFor(() => expect(windows).toContain('90m'));
	});

	it('shows and sorts queries by peak memory', async () => {
		const base = {
			state: 'finished',
			user: 'ada',
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z'
		};
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ response }) =>
				response(200).json({
					items: [
						{
							...base,
							trino_query_id: 'small',
							sql_first_line: 'SELECT small',
							peak_memory_bytes: 1024
						},
						{
							...base,
							trino_query_id: 'big',
							sql_first_line: 'SELECT big',
							queue_class: 'heavy',
							peak_memory_bytes: 5 * 1024 * 1024
						}
					]
				})
			)
		);
		render(MonitoringPage);

		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await screen.findByText('SELECT small');
		await fireEvent.change(screen.getByLabelText('Sort by'), { target: { value: 'memory' } });

		const rows = screen.getAllByRole('row');
		expect(within(rows[1]).getByText('SELECT big')).toBeTruthy();
		expect(within(rows[1]).getByText('5.0 MiB')).toBeTruthy();
		expect(within(rows[1]).getByText('Heavy')).toBeTruthy();
	});

	// #733: the server pushes a "changed" signal; the page re-fetches the data
	// instead of polling on a fixed timer.
	it('re-fetches the cluster when the push stream reports a change', async () => {
		let clusterCalls = 0;
		let push: ((chunk: string) => void) | undefined;
		server.use(
			http.get('/engines/{id}/monitoring/cluster', ({ response }) => {
				clusterCalls++;
				return response(200).json({
					latest: {
						captured_at: new Date().toISOString(),
						active_workers: 3,
						running_queries: 2,
						queued_queries: 0,
						blocked_queries: 0,
						total_memory_bytes: 100,
						free_memory_bytes: 40
					},
					series: []
				});
			}),
			mswHttp.get('/api/v1/engines/:id/monitoring/events', () => {
				const body = new ReadableStream({
					start(controller) {
						const enc = new TextEncoder();
						push = (chunk) => controller.enqueue(enc.encode(chunk));
					}
				});
				return new HttpResponse(body, {
					status: 200,
					headers: { 'Content-Type': 'text/event-stream' }
				});
			})
		);
		render(MonitoringPage);

		// The initial fetch completes and the stream opens...
		await waitFor(() => expect(clusterCalls).toBe(1));
		await waitFor(() => expect(push).toBeDefined());
		const before = clusterCalls;
		// ...then a pushed change re-fetches.
		push!('event: changed\ndata: {"kind":"cluster"}\n\n');
		await waitFor(() => expect(clusterCalls).toBeGreaterThan(before));
	});

	// #407: the query detail shows what the query used, from the list's
	// figures and the engine's report; unknown figures are left out.
	it("shows a query's resources in its detail", async () => {
		const query = {
			trino_query_id: 'q1',
			state: 'finished',
			user: 'ada',
			sql_first_line: 'SELECT 1',
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z',
			elapsed_ms: 1500,
			cpu_ms: 840,
			physical_input_bytes: 2048,
			output_rows: 10
		};
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ response }) =>
				response(200).json({ items: [query] })
			),
			http.get('/engines/{id}/monitoring/queries/{query_id}', ({ response }) =>
				response(200).json({
					...query,
					sql: 'SELECT 1',
					resources: {
						peak_memory_bytes: 1572864,
						processed_rows: 1200,
						processed_bytes: null,
						output_rows: 10,
						output_bytes: 469,
						queued_ms: 12,
						planning_ms: null
					}
				})
			)
		);
		render(MonitoringPage);

		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await fireEvent.click(await screen.findByText('SELECT 1'));

		const usage = await screen.findByLabelText('Resources');
		const shown = (label: string) =>
			within(usage).getByText(label).nextElementSibling?.textContent?.trim();
		expect(shown('CPU time')).toBe('840 ms');
		expect(shown('Peak memory')).toBe('1.5 MiB');
		expect(shown('Data read')).toBe('2.0 KiB');
		expect(shown('Rows processed')).toBe((1200).toLocaleString());
		expect(shown('Bytes returned')).toBe('469 B');
		// Unknown figures are not shown as zero.
		expect(within(usage).queryByText('Planning')).toBeNull();
		expect(within(usage).queryByText('Bytes processed')).toBeNull();
	});
	// #453: the runs the API returns are the ones the table lists.
	describe('maintenance runs', () => {
		const CATALOG = '00000000-0000-0000-0000-0000000000c1';
		const run = (id: string, status: string, table: string) => ({
			id,
			catalog_id: CATALOG,
			namespace: 'sales',
			table_name: table,
			operations: ['optimize'],
			status,
			started_at: '2026-10-01T12:00:00Z',
			finished_at: status === 'running' ? null : '2026-10-01T12:05:00Z',
			error_code: status === 'failed' ? 'engine_error' : null,
			workflow_id: `wf-${id}`,
			trigger: 'manual' as const,
			reason: {},
			attempts: 1
		});

		const healthRow = {
			catalog_id: CATALOG,
			catalog_name: 'lake',
			namespace: 'sales',
			table_name: 'orders',
			health_score: 80,
			needs_compaction: true,
			needs_snapshot_expiry: false,
			due_operations: [] as TableHealth['due_operations']
		};

		function mockTables(
			runs: ReturnType<typeof run>[],
			options: {
				health?: (Partial<TableHealth> & typeof healthRow)[];
				runsFail?: boolean;
				runQueries?: URLSearchParams[];
			} = {}
		) {
			server.use(
				http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
					response(200).json([
						makeMetadataCatalog({ id: CATALOG, origin: 'source', table_health: true })
					])
				),
				http.get('/catalogs/{catalog_id}/table-health', ({ response }) =>
					response(200).json(options.health ?? [healthRow])
				),
				http.get('/catalogs/{catalog_id}/maintenance-runs', ({ request, response }) => {
					options.runQueries?.push(new URL(request.url).searchParams);
					return options.runsFail
						? response(404).json({ code: 'not_found', message: 'catalog not found' })
						: response(200).json(runs);
				})
			);
		}

		async function openTables() {
			renderPage(MonitoringPage, { me: makeMe(), url: '/monitoring' });
			await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		}

		it('lists running, finished and failed runs', async () => {
			mockTables([
				run('r1', 'running', 'orders'),
				run('r2', 'finished', 'customers'),
				run('r3', 'failed', 'events')
			]);
			await openTables();

			expect(await screen.findByText('sales.customers')).toBeTruthy();
			expect(screen.getByText('sales.events')).toBeTruthy();
			expect(screen.getByText('engine_error')).toBeTruthy();
			expect(screen.queryByText('No maintenance runs yet.')).toBeNull();
		});

		it('lists the runs when no table has health rows', async () => {
			mockTables([run('r2', 'finished', 'customers')], { health: [] });
			await openTables();

			expect(await screen.findByText('sales.customers')).toBeTruthy();
			expect(screen.getByText('No table health rows')).toBeTruthy();
		});

		it('shows the empty state for an empty list', async () => {
			mockTables([]);
			await openTables();

			expect(await screen.findByText('No maintenance runs yet.')).toBeTruthy();
		});

		it('shows the error, not the empty state, when the runs request fails', async () => {
			mockTables([], { runsFail: true });
			await openTables();

			expect(await screen.findByText('Could not load table health')).toBeTruthy();
			expect(screen.queryByText('No maintenance runs yet.')).toBeNull();
		});

		it('shows what parameters find due and links each table to its configuration', async () => {
			mockTables([], {
				health: [
					{
						...healthRow,
						due_operations: ['optimize', 'expire_snapshots'],
						maintenance_mode: 'managed'
					}
				]
			});
			await openTables();

			const row = (await screen.findByText('sales.orders')).closest('tr')!;
			expect(within(row).getByText('Optimize')).toBeTruthy();
			expect(within(row).getByText('Expire snapshots')).toBeTruthy();
			expect(within(row).getByText('Managed')).toBeTruthy();
			expect(within(row).getByRole('button', { name: 'Configure' })).toBeTruthy();
			expect(within(row).getByRole('button', { name: 'Run now' })).toBeTruthy();
			expect(within(row).queryByRole('button', { name: 'Run maintenance…' })).toBeNull();
		});

		it('filters the run history by trigger', async () => {
			const runQueries: URLSearchParams[] = [];
			mockTables([], { runQueries });
			await openTables();
			await screen.findByText('sales.orders');

			await fireEvent.change(screen.getByLabelText('Trigger'), { target: { value: 'automatic' } });
			await waitFor(() => expect(runQueries.at(-1)?.get('trigger')).toBe('automatic'));
		});

		it('offers to analyze a catalog that has no health rows yet', async () => {
			let analyzed = false;
			mockTables([], { health: [] });
			server.use(
				http.post('/catalogs/{catalog_id}/table-health/analyze', ({ response }) => {
					analyzed = true;
					return response(202).json({ analysis_id: 'analysis-1' });
				})
			);
			await openTables();

			await screen.findByRole('button', { name: 'Analyze now' });
			// The empty state is rebuilt when health reloads; click the live one.
			await waitFor(async () => {
				await fireEvent.click(screen.getByRole('button', { name: 'Analyze now' }));
				expect(analyzed).toBe(true);
			});
		});

		// #1239: a failure, a filter with no match and an empty catalog are different things.
		it('says the catalogs could not be loaded, and retries them', async () => {
			let failing = true;
			mockTables([]);
			server.use(
				http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
					failing
						? (HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never)
						: response(200).json([
								makeMetadataCatalog({ id: CATALOG, origin: 'source', table_health: true })
							])
				)
			);
			await openTables();

			expect(await screen.findByText('Could not load the catalogs')).toBeTruthy();
			expect(screen.queryByText('No catalogs')).toBeNull();

			failing = false;
			clearMetadataCache();
			await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));

			expect(await screen.findByText('sales.orders')).toBeTruthy();
			expect(screen.queryByText('Could not load the catalogs')).toBeNull();
		});

		it('says no table matches a filter, and clears it', async () => {
			const asked: (string | null)[] = [];
			mockTables([]);
			server.use(
				http.get('/catalogs/{catalog_id}/table-health', ({ request, response }) => {
					const ns = new URL(request.url).searchParams.get('ns');
					asked.push(ns);
					return response(200).json(ns ? [] : [healthRow]);
				})
			);
			await openTables();
			await screen.findByText('sales.orders');

			await fireEvent.input(screen.getByLabelText('Schema'), { target: { value: 'nothing' } });
			await fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));

			expect(await screen.findByText('No tables match these filters')).toBeTruthy();
			expect(screen.queryByText('No table health rows')).toBeNull();
			expect(screen.queryByText('No analysis has run for this catalog yet.')).toBeNull();

			await fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
			expect(await screen.findByText('sales.orders')).toBeTruthy();
			expect((screen.getByLabelText('Schema') as HTMLInputElement).value).toBe('');
		});

		it('offers Analyze now when health rows already exist, whatever the filters show', async () => {
			let analyzed = 0;
			let captured = '2026-10-01T12:00:00Z';
			mockTables([]);
			server.use(
				http.get('/catalogs/{catalog_id}/table-health', ({ request, response }) => {
					const filtered = new URL(request.url).searchParams.get('ns');
					return response(200).json(filtered ? [] : [{ ...healthRow, captured_at: captured }]);
				}),
				http.post('/catalogs/{catalog_id}/table-health/analyze', ({ response }) => {
					analyzed++;
					// The pass writes its rows a moment later.
					captured = '2026-10-02T12:00:00Z';
					return response(202).json({ analysis_id: 'analysis-1' });
				})
			);
			await openTables();
			await screen.findByText('sales.orders');
			// A filter with no match: the analysis is still reported complete.
			await fireEvent.input(screen.getByLabelText('Schema'), { target: { value: 'nothing' } });
			await fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
			await screen.findByText('No tables match these filters');

			await fireEvent.click(screen.getByRole('button', { name: 'Analyze now' }));

			await waitFor(() => expect(analyzed).toBe(1));
			await waitFor(() =>
				expect(
					screen.getByRole<HTMLButtonElement>('button', { name: 'Analyze now' }).disabled
				).toBe(false)
			);
			expect(screen.queryByText(/still pending/)).toBeNull();
		});

		// A pass that publishes between two reads must not leave the old rows on screen.
		it('shows the rows of a new analysis as soon as its capture is seen', async () => {
			let analyzed = false;
			let readsAfter = 0;
			mockTables([]);
			server.use(
				http.get('/catalogs/{catalog_id}/table-health', ({ response }) => {
					if (analyzed) readsAfter++;
					// The pass publishes while the first poll is reading.
					const published = analyzed && readsAfter >= 2;
					return response(200).json(
						published
							? [
									{
										...healthRow,
										table_name: 'fresh',
										captured_at: '2026-10-02T12:00:00Z'
									}
								]
							: [{ ...healthRow, captured_at: '2026-10-01T12:00:00Z' }]
					);
				}),
				http.post('/catalogs/{catalog_id}/table-health/analyze', ({ response }) => {
					analyzed = true;
					return response(202).json({ analysis_id: 'analysis-1' });
				})
			);
			await openTables();
			await screen.findByText('sales.orders');

			await fireEvent.click(screen.getByRole('button', { name: 'Analyze now' }));

			expect(await screen.findByText('sales.fresh')).toBeTruthy();
		});

		it('shows loading, not an empty list, while the catalogs are read again', async () => {
			let failing = true;
			let release!: () => void;
			const gate = new Promise<void>((resolve) => (release = resolve));
			mockTables([]);
			server.use(
				http.get('/workspaces/{id}/metadata/catalogs', async ({ response }) => {
					if (failing) {
						return HttpResponse.json(
							{ code: 'internal', message: 'down' },
							{ status: 500 }
						) as never;
					}
					await gate;
					return response(200).json([
						makeMetadataCatalog({ id: CATALOG, origin: 'source', table_health: true })
					]);
				})
			);
			await openTables();
			await screen.findByText('Could not load the catalogs');

			failing = false;
			clearMetadataCache();
			await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));

			await waitFor(() => expect(screen.queryByText('Could not load the catalogs')).toBeNull());
			expect(screen.queryByText('No catalogs')).toBeNull();
			release();
			expect(await screen.findByText('sales.orders')).toBeTruthy();
		});

		it('lists a run started from the modal without a reload', async () => {
			let listed: ReturnType<typeof run>[] = [];
			mockTables([]);
			server.use(
				http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) =>
					response(200).json(listed)
				),
				http.post('/catalogs/{catalog_id}/maintenance', ({ response }) => {
					listed = [run('r9', 'finished', 'orders')];
					return response(202).json(run('r9', 'running', 'orders'));
				})
			);
			await openTables();
			expect(await screen.findByText('No maintenance runs yet.')).toBeTruthy();

			await fireEvent.click(await screen.findByRole('button', { name: 'Run maintenance…' }));
			const dialog = await screen.findByRole('dialog');
			await fireEvent.click(within(dialog).getByRole('button', { name: 'Run maintenance' }));

			await waitFor(() => expect(screen.queryByText('No maintenance runs yet.')).toBeNull());
			expect(screen.getAllByText('sales.orders').length).toBeGreaterThan(1);
		});
	});

	// #458: a slow kill is sent once however often Kill query is pressed, and a
	// refusal stays in the dialog.
	describe('kill request', () => {
		const running = {
			trino_query_id: 'q9',
			state: 'running',
			user: 'ada',
			sql_first_line: 'SELECT * FROM orders',
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z'
		};

		async function confirmKill() {
			render(MonitoringPage);
			await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
			await fireEvent.click(await screen.findByRole('button', { name: 'Kill' }));
			const dialog = await screen.findByRole('dialog');
			return { dialog, confirm: within(dialog).getByRole('button', { name: 'Kill query' }) };
		}

		it('sends one request while a slow kill is pending', async () => {
			let kills = 0;
			let release: () => void = () => {};
			const gate = new Promise<void>((resolve) => (release = resolve));
			server.use(
				http.get('/engines/{id}/monitoring/queries', ({ response }) =>
					response(200).json({ items: [running] })
				),
				http.post('/engines/{id}/monitoring/queries/{query_id}', async ({ response }) => {
					kills++;
					await gate;
					return response(202).empty();
				})
			);
			const { confirm } = await confirmKill();
			await fireEvent.click(confirm);
			await fireEvent.click(confirm);
			await fireEvent.click(confirm);
			release();
			await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
			expect(kills).toBe(1);
			expect(toasts.items.map((toast) => toast.message)).toContain(
				'Cancellation requested; the query stops shortly.'
			);
		});

		it('keeps a refused kill in the dialog', async () => {
			server.use(
				http.get('/engines/{id}/monitoring/queries', ({ response }) =>
					response(200).json({ items: [running] })
				),
				http.post('/engines/{id}/monitoring/queries/{query_id}', ({ response }) =>
					response(409).json({ code: 'conflict', message: 'the query already ended' })
				)
			);
			const { dialog, confirm } = await confirmKill();
			await fireEvent.click(confirm);
			// The API error is shown through the error catalog (FD7), in the dialog.
			await waitFor(() => expect(dialog.textContent).toContain('The resource already exists.'));
			expect(screen.getByRole('dialog')).toBeTruthy();
		});
	});

	// #458: Kill asks first, names the query and only the confirm kills it.
	it('kills a query only after confirmation', async () => {
		const query = {
			trino_query_id: 'q9',
			state: 'running',
			user: 'ada',
			sql_first_line: 'SELECT * FROM orders',
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z'
		};
		let kills = 0;
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ response }) =>
				response(200).json({ items: [query] })
			),
			http.post('/engines/{id}/monitoring/queries/{query_id}', ({ response }) => {
				kills++;
				return response(202).empty();
			})
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));

		await fireEvent.click(await screen.findByRole('button', { name: 'Kill' }));
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByText('Kill this query?')).toBeTruthy();
		expect(
			within(dialog).getByText(
				'“SELECT * FROM orders” is stopped on trino, and ada gets an error instead of its results.'
			)
		).toBeTruthy();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
		expect(kills).toBe(0);

		await fireEvent.click(screen.getByRole('button', { name: 'Kill' }));
		const again = await screen.findByRole('dialog');
		await fireEvent.click(within(again).getByRole('button', { name: 'Kill query' }));
		await waitFor(() => expect(kills).toBe(1));
	});

	// #457: rows of the previous catalog never stay actionable, and a run
	// always targets the catalog its row came from.
	it('drops the previous catalog rows and targets the row catalog', async () => {
		const A = '00000000-0000-0000-0000-0000000000a1';
		const B = '00000000-0000-0000-0000-0000000000b1';
		const row = (catalog: string, name: string, table: string) => ({
			catalog_id: catalog,
			catalog_name: name,
			namespace: 'sales',
			table_name: table,
			health_score: 40,
			needs_compaction: true,
			needs_snapshot_expiry: false,
			due_operations: [] as TableHealth['due_operations']
		});
		let releaseB: () => void = () => {};
		const gateB = new Promise<void>((resolve) => (releaseB = resolve));
		const posted: string[] = [];
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: A, name: 'lake', origin: 'source', table_health: true }),
					makeMetadataCatalog({ id: B, name: 'warehouse', origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', async ({ params, response }) => {
				if (params.catalog_id === B) {
					await gateB;
					return response(200).json([row(B, 'warehouse', 'invoices')]);
				}
				return response(200).json([row(A, 'lake', 'orders')]);
			}),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([])),
			http.post('/catalogs/{catalog_id}/maintenance', async ({ params, request, response }) => {
				posted.push(params.catalog_id);
				const body = (await request.json()) as { namespace: string; table: string };
				return response(202).json({
					id: 'run-1',
					catalog_id: params.catalog_id,
					namespace: body.namespace,
					table_name: body.table,
					operations: ['optimize'],
					status: 'finished',
					started_at: '2026-10-01T12:00:00Z',
					finished_at: '2026-10-01T12:01:00Z',
					workflow_id: 'wf-1',
					trigger: 'manual' as const,
					reason: {},
					attempts: 1
				});
			})
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		expect(await screen.findByText('sales.orders')).toBeTruthy();

		// While B loads, no row of A is left to act on.
		await fireEvent.change(screen.getByLabelText('Catalog'), { target: { value: B } });
		await waitFor(() => expect(screen.queryByText('sales.orders')).toBeNull());
		expect(screen.queryByRole('button', { name: 'Run maintenance…' })).toBeNull();

		releaseB();
		expect(await screen.findByText('sales.invoices')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Run maintenance…' }));
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByText('warehouse.sales.invoices')).toBeTruthy();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Run maintenance' }));
		await waitFor(() => expect(posted).toEqual([B]));
	});

	it('lists the catalogs the server marks for table health, whatever their kind (#996)', async () => {
		const LAKE = '00000000-0000-0000-0000-0000000000a1';
		const UNITY = '00000000-0000-0000-0000-0000000000b1';
		const GLUE = '00000000-0000-0000-0000-0000000000c2';
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: LAKE, name: 'Lake', origin: 'source', table_health: true }),
					makeMetadataCatalog({
						id: UNITY,
						name: 'sumeh_demo',
						origin: 'source',
						provider_kind: 'unity',
						table_health: true
					}),
					makeMetadataCatalog({
						id: GLUE,
						name: 'glue_iceberg',
						origin: 'source',
						provider_kind: 'glue',
						table_health: false
					})
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', ({ response }) => response(200).json([])),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([]))
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		const picker = (await screen.findByLabelText('Catalog')) as HTMLSelectElement;
		await waitFor(() =>
			expect([...picker.options].map((option) => option.textContent)).toEqual([
				'Lake',
				'sumeh_demo'
			])
		);
	});

	it('ignores a late health response from the previous catalog', async () => {
		const A = '00000000-0000-0000-0000-0000000000a1';
		const B = '00000000-0000-0000-0000-0000000000b1';
		const row = (catalog: string, name: string) => ({
			catalog_id: catalog,
			catalog_name: name,
			namespace: 'sales',
			table_name: 'orders',
			health_score: 40,
			needs_compaction: true,
			needs_snapshot_expiry: false,
			due_operations: [] as TableHealth['due_operations']
		});
		let releaseA: () => void = () => {};
		const gateA = new Promise<void>((resolve) => (releaseA = resolve));
		const posted: string[] = [];
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: A, name: 'lake', origin: 'source', table_health: true }),
					makeMetadataCatalog({ id: B, name: 'warehouse', origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', async ({ params, response }) => {
				if (params.catalog_id === A) {
					await gateA;
					return response(200).json([row(A, 'lake')]);
				}
				return response(200).json([row(B, 'warehouse')]);
			}),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([])),
			http.post('/catalogs/{catalog_id}/maintenance', async ({ params, request, response }) => {
				posted.push(params.catalog_id);
				const body = (await request.json()) as { namespace: string; table: string };
				return response(202).json({
					id: 'run-1',
					catalog_id: params.catalog_id,
					namespace: body.namespace,
					table_name: body.table,
					operations: ['optimize'],
					status: 'finished',
					started_at: '2026-10-01T12:00:00Z',
					finished_at: '2026-10-01T12:01:00Z',
					workflow_id: 'wf-1',
					trigger: 'manual' as const,
					reason: {},
					attempts: 1
				});
			})
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		await screen.findByRole('option', { name: 'warehouse' });
		await fireEvent.change(screen.getByLabelText('Catalog'), { target: { value: B } });
		expect(await screen.findByText('sales.orders')).toBeTruthy();

		// The page shows nothing once A's rows are dropped, so give the late
		// response a bounded moment to land before checking the target.
		releaseA();
		await new Promise((resolve) => setTimeout(resolve, 50));
		await fireEvent.click(screen.getByRole('button', { name: 'Run maintenance…' }));
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByText('warehouse.sales.orders')).toBeTruthy();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Run maintenance' }));
		await waitFor(() => expect(posted).toEqual([B]));
	});
	// #480: the drawer opens at once, shows a failure with a retry, and a
	// slow first response never replaces the query clicked after it.
	describe('query detail drawer', () => {
		const listed = (id: string, sql: string) => ({
			trino_query_id: id,
			state: 'finished',
			user: 'ada',
			sql_first_line: sql,
			catalog: 'lake',
			created_at: '2026-10-01T12:00:00Z'
		});

		function useQueries(detail: (id: string) => Promise<Response | null>) {
			server.use(
				http.get('/engines/{id}/monitoring/queries', ({ response }) =>
					response(200).json({
						items: [listed('q1', 'SELECT 1'), listed('q2', 'SELECT 2')]
					})
				),
				http.get('/engines/{id}/monitoring/queries/{query_id}', async ({ params, response }) => {
					const result = await detail(params.query_id);
					if (result) return result;
					return response(200).json({
						...listed(params.query_id, ''),
						sql: `SELECT detail_${params.query_id}`
					});
				})
			);
		}

		it('shows a loading state, then an error with a retry', async () => {
			let release: () => void = () => {};
			const gate = new Promise<void>((resolve) => (release = resolve));
			let failing = true;
			useQueries(async () => {
				await gate;
				return failing
					? new Response(JSON.stringify({ code: 'not_found', message: 'gone' }), {
							status: 404,
							headers: { 'content-type': 'application/json' }
						})
					: null;
			});
			render(MonitoringPage);
			await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
			await fireEvent.click(await screen.findByText('SELECT 1'));

			expect(await screen.findByRole('status', { name: 'Loading the query detail' })).toBeTruthy();
			release();
			expect(await screen.findByText('Could not load the query')).toBeTruthy();

			failing = false;
			await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
			expect(await screen.findByText('SELECT detail_q1')).toBeTruthy();
		});

		it('keeps the last clicked query when an earlier answer is late', async () => {
			let releaseFirst: () => void = () => {};
			const first = new Promise<void>((resolve) => (releaseFirst = resolve));
			useQueries(async (id) => {
				if (id === 'q1') await first;
				return null;
			});
			render(MonitoringPage);
			await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
			await fireEvent.click(await screen.findByText('SELECT 1'));
			await fireEvent.click(screen.getByText('SELECT 2'));
			expect(await screen.findByText('SELECT detail_q2')).toBeTruthy();

			releaseFirst();
			await new Promise((resolve) => setTimeout(resolve, 20));
			expect(screen.getByText('SELECT detail_q2')).toBeTruthy();
			expect(screen.queryByText('SELECT detail_q1')).toBeNull();
		});
	});

	// #481: Retention shows only for operations that use it, and is sent only then.
	it('asks for retention only with expiry or orphan cleanup', async () => {
		const CATALOG = '00000000-0000-0000-0000-0000000000c1';
		const bodies: { operations: string[]; retention?: string }[] = [];
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: CATALOG, origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', ({ response }) =>
				response(200).json([
					{
						catalog_id: CATALOG,
						catalog_name: 'lake',
						namespace: 'sales',
						table_name: 'orders',
						health_score: 40,
						needs_compaction: true,
						needs_snapshot_expiry: false,
						due_operations: []
					}
				])
			),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([])),
			http.post('/catalogs/{catalog_id}/maintenance', async ({ request, response }) => {
				const body = (await request.json()) as { operations: string[]; retention?: string };
				bodies.push(body);
				return response(202).json({
					id: `run-${bodies.length}`,
					catalog_id: CATALOG,
					namespace: 'sales',
					table_name: 'orders',
					operations: body.operations,
					status: 'finished',
					started_at: '2026-10-01T12:00:00Z',
					finished_at: '2026-10-01T12:01:00Z',
					workflow_id: 'wf',
					trigger: 'manual' as const,
					reason: {},
					attempts: 1
				});
			})
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));

		await fireEvent.click(await screen.findByRole('button', { name: 'Run maintenance…' }));
		let dialog = await screen.findByRole('dialog');
		expect(within(dialog).queryByLabelText('Retention (e.g. 7d, 30d)')).toBeNull();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Run maintenance' }));
		await waitFor(() => expect(bodies).toHaveLength(1));
		expect(bodies[0].retention).toBeUndefined();

		await fireEvent.click(await screen.findByRole('button', { name: 'Run maintenance…' }));
		dialog = await screen.findByRole('dialog');
		await fireEvent.click(within(dialog).getByLabelText(/Expire snapshots/));
		const retention = within(dialog).getByLabelText('Retention (e.g. 7d, 30d)');
		await fireEvent.input(retention, { target: { value: '30d' } });
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Run maintenance' }));
		await waitFor(() => expect(bodies).toHaveLength(2));
		expect(bodies[1]).toMatchObject({
			operations: ['optimize', 'expire_snapshots'],
			retention: '30d'
		});
	});
});

// #1245: Enter submits the query search and the table health text filters, and an
// answer for an earlier filter is ignored.
describe('monitoring filters by keyboard', () => {
	const CATALOG = '00000000-0000-0000-0000-0000000000c1';

	beforeEach(() => {
		clearMetadataCache();
		authStore.set(makeMe());
		workspaceStore.select(makeWorkspace({ id: WORKSPACE }));
		server.use(
			http.get('/workspaces', ({ response }) =>
				response(200).json([makeWorkspace({ id: WORKSPACE })])
			),
			http.get('/monitoring/engines', ({ response }) =>
				response(200).json([{ id: ENGINE, name: 'trino', kind: 'trino', class: 'federated' }])
			),
			http.get('/engines/{id}/monitoring/workers', ({ response }) =>
				response(200).json({ reported: false, items: [] })
			),
			http.get('/engines/{id}/monitoring/cluster', ({ response }) =>
				response(200).json({ latest: null, series: [] } as never)
			),
			mswHttp.get(
				'/api/v1/engines/:id/monitoring/events',
				() =>
					new HttpResponse(new ReadableStream({ start() {} }), {
						status: 200,
						headers: { 'Content-Type': 'text/event-stream' }
					})
			)
		);
	});

	it('searches the queries on Enter', async () => {
		const asked: (string | null)[] = [];
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams.get('q'));
				return response(200).json({ items: [] });
			})
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await waitFor(() => expect(asked.length).toBeGreaterThan(0));
		// Let the loads the tab itself starts finish, so the next one is Enter's.
		await new Promise((resolve) => setTimeout(resolve, 300));
		const before = asked.length;

		const field = screen.getByLabelText('SQL contains');
		await fireEvent.input(field, { target: { value: 'orders' } });
		expect(asked).toHaveLength(before);
		await fireEvent.keyDown(field, { key: 'Enter' });

		await waitFor(() => expect(asked).toHaveLength(before + 1));
		expect(asked.at(-1)).toBe('orders');
	});

	it('applies the table health filters on Enter and drops an earlier answer', async () => {
		const asked: (string | null)[] = [];
		let releaseFirst = () => {};
		const first = new Promise<void>((resolve) => (releaseFirst = resolve));
		const row = (table: string) => ({
			catalog_id: CATALOG,
			catalog_name: 'lake',
			namespace: 'sales',
			table_name: table,
			health_score: 80,
			needs_compaction: false,
			needs_snapshot_expiry: false,
			due_operations: []
		});
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([
					makeMetadataCatalog({ id: CATALOG, origin: 'source', table_health: true })
				])
			),
			http.get('/catalogs/{catalog_id}/table-health', async ({ request, response }) => {
				const ns = new URL(request.url).searchParams.get('ns');
				asked.push(ns);
				if (asked.length === 1) {
					await first;
					return response(200).json([row('stale_table')]);
				}
				return response(200).json([row('fresh_table')]);
			}),
			http.get('/catalogs/{catalog_id}/maintenance-runs', ({ response }) => response(200).json([]))
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Iceberg health' }));
		await waitFor(() => expect(asked).toHaveLength(1));

		const field = screen.getByLabelText('Schema');
		await fireEvent.input(field, { target: { value: 'sales' } });
		await fireEvent.keyDown(field, { key: 'Enter' });
		expect(await screen.findByText('sales.fresh_table')).toBeTruthy();
		expect(asked.at(-1)).toBe('sales');

		releaseFirst();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(screen.queryByText('sales.stale_table')).toBeNull();
		expect(screen.getByText('sales.fresh_table')).toBeTruthy();
	});
});

// #1425: GET /monitoring/engines lists only engines that report monitoring, so
// without Trino it is empty, with or without direct engines.
describe('monitoring page without Trino', () => {
	beforeEach(() => {
		clearMetadataCache();
		authStore.set(makeMe());
		workspaceStore.select(makeWorkspace({ id: WORKSPACE }));
		server.use(
			http.get('/workspaces', ({ response }) =>
				response(200).json([makeWorkspace({ id: WORKSPACE })])
			),
			http.get('/monitoring/engines', ({ response }) => response(200).json([]))
		);
	});

	// A request for an engine would be unmocked and fail the test.
	it.each(['/monitoring', `/monitoring?engine=${ENGINE}&tab=queries`])(
		'shows an empty state at %s',
		async (url) => {
			setTestUrl(url);
			render(MonitoringPage);

			expect(await screen.findByText('No engine with monitoring support')).toBeTruthy();
			expect(screen.getByText(/Only Trino engines report monitoring data/)).toBeTruthy();
			expect(screen.queryByRole('tablist')).toBeNull();
			expect(screen.queryByRole('status')).toBeNull();
			expect(screen.queryByRole('alert')).toBeNull();
		}
	);
});
