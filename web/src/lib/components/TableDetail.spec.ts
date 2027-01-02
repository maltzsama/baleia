import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import {
	Binary,
	DateDay,
	Decimal,
	Int32,
	List,
	Table,
	TimestampMillisecond,
	Utf8,
	Field,
	vectorFromArray,
	tableToIPC
} from 'apache-arrow';
import { HttpResponse, http as mswHttp } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { authStore } from '#lib/stores/auth.svelte.js';
import { clearMetadataCache } from '#lib/metadata/client.js';
import { http, server } from '../../test/server';
import {
	makeBiKey,
	makeCatalogSummary,
	makeExecution,
	makeLineageGraph,
	makeMe,
	makeMetadataBinding,
	makeTableHealth,
	makeTableSnapshot,
	makeTableDetail,
	makeWorkspace,
	makeWorkspaceBIStatus
} from '../../test/factories';
import TableDetail from './TableDetail.svelte';
import type { TableRef } from '#lib/metadata/client.js';

const TABLE_ID = '00000000-0000-0000-0000-0000000000d1';

function tableRef(bindings = [makeMetadataBinding()]): TableRef {
	return {
		tableId: TABLE_ID,
		catalogId: '00000000-0000-0000-0000-0000000000c1',
		catalogName: 'lake',
		namespace: ['sales'],
		tableName: 'orders',
		bindings
	};
}

function mockDetail() {
	server.use(
		http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
			response(200).json(makeTableDetail())
		)
	);
}

async function openTab(name: string) {
	await fireEvent.click(await screen.findByRole('tab', { name }));
}

describe('TableDetail', () => {
	beforeEach(() => {
		clearMetadataCache();
		workspaceStore.select(makeWorkspace());
	});

	it('renders columns, types, properties and freshness from the snapshot', async () => {
		mockDetail();
		render(TableDetail, { props: { table: tableRef() } });

		expect(await screen.findByText('orders')).toBeTruthy();
		// Overview: properties and freshness.
		expect(screen.getByText('format')).toBeTruthy();
		expect(screen.getByText('iceberg')).toBeTruthy();
		expect(screen.getByText('Metadata synced')).toBeTruthy();

		await openTab('Columns');
		expect(await screen.findByText('id')).toBeTruthy();
		expect(screen.getByText('bigint')).toBeTruthy();
		expect(screen.getByText('varchar')).toBeTruthy();
	});

	it('explains an unsupported table and offers no preview or name (#977)', async () => {
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(
					makeTableDetail({
						columns: [],
						qualified_name: null,
						preview_sql: null,
						unsupported: { code: 'table_kind', detail: 'TABLE_DB_STORAGE' }
					})
				)
			)
		);
		render(TableDetail, { props: { table: tableRef() } });

		const note = await screen.findByRole('note');
		expect(note.textContent).toContain('Unsupported table');
		expect(note.textContent).toContain('type: TABLE_DB_STORAGE');
		expect(note.textContent).toContain('cannot be read');
		await openTab('Preview');
		expect(
			(screen.getByRole('button', { name: 'Run preview' }) as HTMLButtonElement).disabled
		).toBe(true);
		expect(screen.getByText('The preview is not available for this table.')).toBeTruthy();
	});

	it('hides the engine picker with a single binding', async () => {
		mockDetail();
		render(TableDetail, { props: { table: tableRef() } });
		await screen.findByText('orders');
		expect(screen.queryByLabelText('Engine binding')).toBeNull();
	});

	it('shows the engine picker when the catalog has several bindings', async () => {
		mockDetail();
		const second = makeMetadataBinding({
			binding_id: '00000000-0000-0000-0000-0000000000b2',
			engine_name: 'postgres',
			engine_kind: 'postgresql',
			engine_catalog_name: 'app_db'
		});
		render(TableDetail, {
			props: { table: tableRef([makeMetadataBinding(), second]) }
		});
		expect(await screen.findByLabelText('Engine binding')).toBeTruthy();
	});
	// #456: while the next table or binding loads, nothing of the previous
	// one is shown or actionable, and a failure never leaves it on screen.
	describe('switching', () => {
		const OTHER = '00000000-0000-0000-0000-0000000000d2';
		const invoices: TableRef = {
			...tableRef(),
			tableId: OTHER,
			tableName: 'invoices'
		};

		function gatedDetail() {
			let release: (ok: boolean) => void = () => {};
			const gate = new Promise<boolean>((resolve) => (release = resolve));
			server.use(
				http.get('/workspaces/{id}/metadata/tables/{table_id}', async ({ params, response }) => {
					if (params.table_id === TABLE_ID) return response(200).json(makeTableDetail());
					if (!(await gate)) {
						return response(404).json({ code: 'not_found', message: 'table not found' });
					}
					return response(200).json(
						makeTableDetail({
							id: OTHER,
							name: 'invoices',
							qualified_name: '"lake_t"."sales"."invoices"'
						})
					);
				})
			);
			return release;
		}

		it('hides the previous table while the next one loads', async () => {
			const release = gatedDetail();
			const view = render(TableDetail, { props: { table: tableRef() } });
			expect(await screen.findByText('orders')).toBeTruthy();

			await view.rerender({ table: invoices });
			await waitFor(() => expect(screen.queryByText('orders')).toBeNull());
			expect(screen.queryByRole('button', { name: 'Insert name' })).toBeNull();
			expect(screen.queryByRole('tab', { name: 'Preview' })).toBeNull();

			release(true);
			expect(await screen.findByText('invoices')).toBeTruthy();
			expect(
				(screen.getByRole('button', { name: 'Insert name' }) as HTMLButtonElement).disabled
			).toBe(false);
		});

		it('shows the error of the next table, not the previous one', async () => {
			const release = gatedDetail();
			const view = render(TableDetail, { props: { table: tableRef() } });
			expect(await screen.findByText('orders')).toBeTruthy();

			await view.rerender({ table: invoices });
			release(false);
			expect(await screen.findByText('Could not load the table')).toBeTruthy();
			expect(screen.queryByText('orders')).toBeNull();
		});

		it('disables the actions while another binding loads', async () => {
			const second = makeMetadataBinding({
				binding_id: '00000000-0000-0000-0000-0000000000b2',
				engine_name: 'postgres'
			});
			let releaseSecond: () => void = () => {};
			const gate = new Promise<void>((resolve) => (releaseSecond = resolve));
			server.use(
				http.get('/workspaces/{id}/metadata/tables/{table_id}', async ({ request, response }) => {
					const binding = new URL(request.url).searchParams.get('binding_id');
					if (binding === second.binding_id) await gate;
					return response(200).json(makeTableDetail({ binding_id: binding }));
				})
			);
			render(TableDetail, { props: { table: tableRef([makeMetadataBinding(), second]) } });
			const insert = (await screen.findByRole('button', {
				name: 'Insert name'
			})) as HTMLButtonElement;
			expect(insert.disabled).toBe(false);

			await fireEvent.change(screen.getByLabelText('Engine binding'), {
				target: { value: second.binding_id }
			});
			await waitFor(() => expect(insert.disabled).toBe(true));
			releaseSecond();
			await waitFor(() => expect(insert.disabled).toBe(false));
		});
	});
});

// #1067: the actions download a connection file through the guided BI dialog.
// They appear for a Trino target; the dialog explains any missing gateway,
// workspace or key prerequisite instead of silently hiding the actions.
describe('BI connection file', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ bi_enabled: true }));
	});

	it('offers both downloads for a Trino target and opens the guided dialog', async () => {
		mockDetail();
		server.use(
			http.get('/workspaces/{id}/bi-status', ({ response }) =>
				response(200).json(makeWorkspaceBIStatus())
			),
			http.get('/workspaces/{id}/bi-keys', ({ response }) => response(200).json([makeBiKey()]))
		);
		render(TableDetail, { props: { table: tableRef() } });
		await screen.findByText('orders');

		expect(screen.getByRole('button', { name: 'Download Tableau connection' })).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Download Power BI connection' }));
		expect(
			await screen.findByRole('dialog', { name: 'Download the Power BI connection' })
		).toBeTruthy();
	});

	it('is not offered for a table the source cannot read (#977)', async () => {
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(
					makeTableDetail({
						columns: [],
						qualified_name: null,
						preview_sql: null,
						unsupported: { code: 'refused' }
					})
				)
			)
		);
		// Its own table id: the detail of the shared one is cached by the tests around it.
		render(TableDetail, {
			props: { table: { ...tableRef(), tableId: '00000000-0000-0000-0000-0000000000d9' } }
		});
		await screen.findByRole('note');
		expect(screen.queryByRole('button', { name: 'Download Tableau connection' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Download Power BI connection' })).toBeNull();
	});

	it('is not offered for a non-Trino target', async () => {
		mockDetail();
		const postgres = makeMetadataBinding({
			engine_kind: 'postgresql',
			engine_catalog_name: 'app_db'
		});
		render(TableDetail, { props: { table: tableRef([postgres]) } });
		await screen.findByText('orders');
		expect(screen.queryByRole('button', { name: 'Download Tableau connection' })).toBeNull();
	});
});

// #1199: the preview formats cells with the result grid's rules.
describe('TableDetail preview formatting (#1199)', () => {
	const EXECUTION = '00000000-0000-0000-0000-0000000000e1';

	beforeEach(() => {
		clearMetadataCache();
		workspaceStore.select(makeWorkspace());
	});

	function servePreview(table: Table) {
		const ipc = tableToIPC(table, 'stream');
		const body = new Uint8Array(ipc.byteLength);
		body.set(ipc);
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail())
			),
			http.get('/workspaces/{id}/lineage', ({ response }) =>
				response(200).json(makeLineageGraph())
			),
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({
					id: EXECUTION,
					workspace_id: '00000000-0000-0000-0000-000000000001',
					status: 'running',
					sql: 'SELECT 1',
					started_at: '2026-01-01T00:00:00Z'
				})
			),
			http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
				response(200).json({
					id: EXECUTION,
					workspace_id: '00000000-0000-0000-0000-000000000001',
					status: 'finished',
					sql: 'SELECT 1',
					started_at: '2026-01-01T00:00:00Z'
				})
			),
			mswHttp.get(
				'/api/v1/workspaces/:id/executions/:executionId/results',
				() =>
					new HttpResponse(body.buffer as ArrayBuffer, {
						status: 200,
						headers: { 'Content-Type': 'application/vnd.apache.arrow.stream' }
					})
			)
		);
	}

	async function openPreview() {
		render(TableDetail, { props: { table: tableRef() } });
		await screen.findByText('orders');
		await openTab('Preview');
		await fireEvent.click(await screen.findByRole('button', { name: 'Run preview' }));
	}

	it.each([
		['results_policy_changed', 403, 'Data policies changed since this query ran'],
		['not_found', 404, 'These results are no longer stored']
	])('says why the rows are not shown on %s', async (code, status, title) => {
		servePreview(new Table({ note: vectorFromArray(['a'], new Utf8()) }));
		server.use(
			mswHttp.get('/api/v1/workspaces/:id/executions/:executionId/results', () =>
				HttpResponse.json({ code, message: 'no' }, { status })
			)
		);
		await openPreview();

		expect(await screen.findByText(title)).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Run again' })).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
	});

	it('shows timestamps, dates, decimals, binary, nested values and NULL as the grid does', async () => {
		servePreview(
			new Table({
				created: vectorFromArray([1760000000000, null], new TimestampMillisecond()),
				day: vectorFromArray([1760000000000, null], new DateDay()),
				price: vectorFromArray([new Uint32Array([12345, 0, 0, 0]), null], new Decimal(2, 10, 128)),
				blob: vectorFromArray([new Uint8Array([1, 2]), null], new Binary()),
				tags: vectorFromArray([['a', 'b'], null], new List(new Field('item', new Utf8()))),
				note: vectorFromArray(['hello', null], new Utf8()),
				count: vectorFromArray([7, null], new Int32())
			})
		);
		await openPreview();

		expect(await screen.findByText('2025-10-09T08:53:20.000Z', {}, { timeout: 4000 })).toBeTruthy();
		expect(screen.getByText('2025-10-09')).toBeTruthy();
		expect(screen.getByText('123.45')).toBeTruthy();
		expect(screen.getByText('<binary>')).toBeTruthy();
		expect(screen.getByText('["a","b"]')).toBeTruthy();
		expect(screen.queryByText('1760000000000')).toBeNull();
		// A NULL is marked in every column of the second row.
		expect(screen.getAllByText('NULL')).toHaveLength(7);
	});

	it('keeps the headers and says so when the preview returns no rows (#1210)', async () => {
		servePreview(new Table({ note: vectorFromArray([], new Utf8()) }));
		await openPreview();

		expect(await screen.findByText('note', {}, { timeout: 4000 })).toBeTruthy();
		expect(screen.getByText('The preview returned no rows.')).toBeTruthy();
	});
});

// #1201: the table's source comment is shown, labeled, and kept next to a Baleia
// description.
describe('TableDetail source comment (#1201)', () => {
	beforeEach(() => {
		clearMetadataCache();
		workspaceStore.select(makeWorkspace());
	});

	function serveDetail(overrides: Parameters<typeof makeTableDetail>[0]) {
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail(overrides))
			),
			http.get('/workspaces/{id}/lineage', ({ response }) => response(200).json(makeLineageGraph()))
		);
	}

	const doc = {
		id: '00000000-0000-0000-0000-0000000000aa',
		description: 'Documented in Baleia',
		tags: [],
		certified: false
	} as never;

	it('shows the comment alone, labeled as coming from the source', async () => {
		serveDetail({ comment: 'Orders placed by customers' });
		render(TableDetail, { props: { table: tableRef() } });

		expect(await screen.findByText('Orders placed by customers')).toBeTruthy();
		expect(screen.getByText('Comment from the source')).toBeTruthy();
		expect(screen.queryByText('No description yet.')).toBeNull();
	});

	it('shows the description alone without a source comment', async () => {
		serveDetail({ doc });
		render(TableDetail, { props: { table: tableRef() } });

		expect(await screen.findByText('Documented in Baleia')).toBeTruthy();
		expect(screen.queryByText('Comment from the source')).toBeNull();
	});

	it('shows both, the description not hiding the comment', async () => {
		serveDetail({ doc, comment: 'From the source' });
		render(TableDetail, { props: { table: tableRef() } });

		expect(await screen.findByText('Documented in Baleia')).toBeTruthy();
		expect(screen.getByText('From the source')).toBeTruthy();
		expect(screen.getByText('Comment from the source')).toBeTruthy();
	});

	it('says there is no description when there is neither', async () => {
		serveDetail({});
		render(TableDetail, { props: { table: tableRef() } });

		expect(await screen.findByText('No description yet.')).toBeTruthy();
		expect(screen.queryByText('Comment from the source')).toBeNull();
	});

	it('renders the comment as text, never as HTML', async () => {
		serveDetail({ comment: '<img src=x onerror=alert(1)> <b>bold</b>' });
		render(TableDetail, { props: { table: tableRef() } });

		const comment = await screen.findByTestId('source-comment');
		expect(comment.querySelector('img, b')).toBeNull();
		expect(comment.textContent).toContain('<img src=x onerror=alert(1)>');
	});
});

// #1210: the detail is split into tabs. Each loads its data when opened, never
// before, and none shows the data of another table.
describe('TableDetail tabs (#1210)', () => {
	const OTHER = '00000000-0000-0000-0000-0000000000d2';
	const invoices: TableRef = { ...tableRef(), tableId: OTHER, tableName: 'invoices' };

	beforeEach(() => {
		clearMetadataCache();
		workspaceStore.select(makeWorkspace());
	});

	function serve() {
		const calls = { queries: [] as URL[], health: [] as URL[], runs: 0 };
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ params, response }) =>
				response(200).json(
					params.table_id === OTHER
						? makeTableDetail({ id: OTHER, name: 'invoices' })
						: makeTableDetail()
				)
			),
			http.get('/workspaces/{id}/lineage', ({ response }) =>
				response(200).json(makeLineageGraph())
			),
			http.post('/workspaces/{id}/executions', ({ response }) => {
				calls.runs++;
				return response(202).json(makeExecution({ status: 'running' }));
			}),
			http.get('/catalogs/{catalog_id}/table-health', ({ request, response }) => {
				calls.health.push(new URL(request.url));
				return response(200).json([makeTableHealth()]);
			})
		);
		return calls;
	}

	function serveQueries(calls: { queries: URL[] }, pages: ReturnType<typeof makeExecution>[][]) {
		server.use(
			http.get('/workspaces/{id}/executions', ({ request, response }) => {
				const url = new URL(request.url);
				calls.queries.push(url);
				const index = url.searchParams.get('cursor') ? 1 : 0;
				return response(200).json({
					data: pages[index],
					next_cursor: index + 1 < pages.length ? 'cursor-1' : null
				});
			})
		);
	}

	// The SQL of each listed run is a read-only code block.
	const sqlTexts = () =>
		[...document.querySelectorAll('.cm-content')].map((node) => node.textContent ?? '');
	const findSql = (text: string) =>
		waitFor(() => expect(sqlTexts().some((value) => value.includes(text))).toBe(true));

	const selected = () =>
		screen
			.getAllByRole('tab')
			.filter((tab) => tab.getAttribute('aria-selected') === 'true')
			.map((tab) => tab.textContent?.trim());

	it('shows the six sections, Overview first, and moves between them with the keyboard', async () => {
		serve();
		render(TableDetail, { props: { table: tableRef() } });
		await screen.findByText('orders');

		expect(screen.getAllByRole('tab').map((tab) => tab.textContent?.trim())).toEqual([
			'Overview',
			'Columns',
			'Preview',
			'Queries',
			'Lineage',
			'Snapshots',
			'Health'
		]);
		expect(screen.getByRole('tablist', { name: 'Table sections' })).toBeTruthy();
		expect(selected()).toEqual(['Overview']);
		expect(screen.getByRole('tabpanel').getAttribute('aria-labelledby')).toBe('table-tab-overview');

		const overview = screen.getByRole('tab', { name: 'Overview' });
		overview.focus();
		await fireEvent.keyDown(overview, { key: 'ArrowRight' });
		expect(selected()).toEqual(['Columns']);
		expect(document.activeElement).toBe(screen.getByRole('tab', { name: 'Columns' }));
		await fireEvent.keyDown(document.activeElement as Element, { key: 'End' });
		expect(selected()).toEqual(['Health']);
		await fireEvent.keyDown(document.activeElement as Element, { key: 'Home' });
		expect(selected()).toEqual(['Overview']);
	});

	it('follows the section the URL names and reports a choice', async () => {
		serve();
		const onchange = vi.fn();
		const view = render(TableDetail, {
			props: { table: tableRef(), tab: 'lineage', ontabchange: onchange }
		});
		await screen.findByText('orders');
		expect(selected()).toEqual(['Lineage']);

		await fireEvent.click(screen.getByRole('tab', { name: 'Columns' }));
		expect(onchange).toHaveBeenCalledWith('columns');

		await view.rerender({ table: tableRef(), tab: 'health', ontabchange: onchange });
		expect(selected()).toEqual(['Health']);
	});

	it('opens Columns for a link to a column, unless the link names a section', async () => {
		serve();
		const view = render(TableDetail, { props: { table: tableRef(), focusColumn: 'id', tab: '' } });
		await screen.findByText('orders');
		expect(selected()).toEqual(['Columns']);
		await waitFor(() => expect(document.querySelector('[data-column="id"]')).toBeTruthy());

		await view.rerender({ table: tableRef(), focusColumn: 'id', tab: 'overview' });
		expect(selected()).toEqual(['Overview']);
	});

	it('loads the queries only when the tab is opened, and never runs the preview by itself', async () => {
		const calls = serve();
		serveQueries(calls, [[makeExecution()]]);
		render(TableDetail, { props: { table: tableRef() } });
		await screen.findByText('orders');
		await openTab('Columns');
		await openTab('Preview');
		await openTab('Lineage');
		expect(calls.queries).toHaveLength(0);
		expect(calls.runs).toBe(0);

		await openTab('Queries');
		await findSql('SELECT * FROM sales.orders');
		expect(calls.queries).toHaveLength(1);
		expect(calls.queries[0].searchParams.get('table_id')).toBe(TABLE_ID);
		expect(calls.runs).toBe(0);
	});

	it('lists the runs that used the table, links each to the history and pages', async () => {
		const calls = serve();
		const first = makeExecution({ id: '00000000-0000-0000-0000-0000000000f1' });
		const second = makeExecution({
			id: '00000000-0000-0000-0000-0000000000f2',
			sql: 'SELECT count(*)\nFROM sales.orders',
			status: 'failed',
			user_name: 'Grace',
			rows_returned: 1
		});
		serveQueries(calls, [[first], [second]]);
		render(TableDetail, { props: { table: tableRef(), tab: 'queries' } });

		await findSql('SELECT * FROM sales.orders');
		expect(screen.getByText('by Ada')).toBeTruthy();
		expect(screen.getByText('3 rows')).toBeTruthy();
		const link = screen.getByRole('link', { name: 'Open in history' });
		const target = new URL(link.getAttribute('href') ?? '', 'http://localhost');
		expect(target.pathname).toBe('/history');
		expect(target.searchParams.get('execution')).toBe(first.id);
		expect(target.searchParams.get('ws')).toBe(workspaceStore.current?.id);

		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		// Only the first line of the SQL, the whole of it on hover.
		await findSql('SELECT count(*)');
		expect(screen.getByText('by Grace')).toBeTruthy();
		expect(screen.getByText('1 row')).toBeTruthy();
		expect(sqlTexts().some((text) => text.includes('SELECT * FROM sales.orders'))).toBe(true);
		expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull();
		expect(calls.queries.at(-1)?.searchParams.get('cursor')).toBe('cursor-1');
	});

	it('says when no run used the table, and offers a retry when the read fails', async () => {
		const calls = serve();
		serveQueries(calls, [[]]);
		const view = render(TableDetail, { props: { table: tableRef(), tab: 'queries' } });
		expect(await screen.findByText('No runs yet')).toBeTruthy();
		view.unmount();

		let fail = true;
		server.use(
			http.get('/workspaces/{id}/executions', ({ response }) =>
				fail
					? response(404).json({ code: 'not_found', message: 'gone' })
					: response(200).json({ data: [makeExecution()], next_cursor: null })
			)
		);
		render(TableDetail, { props: { table: tableRef(), tab: 'queries' } });
		expect(await screen.findByText('Could not load the queries')).toBeTruthy();
		expect(screen.queryByText('No runs yet')).toBeNull();

		fail = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		await findSql('SELECT * FROM sales.orders');
	});

	it('keeps the runs it has when loading more fails', async () => {
		const calls = serve();
		server.use(
			http.get('/workspaces/{id}/executions', ({ request, response }) => {
				calls.queries.push(new URL(request.url));
				if (new URL(request.url).searchParams.get('cursor')) {
					return response(404).json({ code: 'not_found', message: 'gone' });
				}
				return response(200).json({ data: [makeExecution()], next_cursor: 'cursor-1' });
			})
		);
		render(TableDetail, { props: { table: tableRef(), tab: 'queries' } });
		await findSql('SELECT * FROM sales.orders');

		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		expect((await screen.findByRole('alert')).textContent).toContain('Could not load more queries');
		expect(sqlTexts().some((text) => text.includes('SELECT * FROM sales.orders'))).toBe(true);
		expect(screen.getByRole('button', { name: 'Load more' })).toBeTruthy();
	});

	it("never shows another table's runs while the next table loads", async () => {
		const calls = serve();
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/workspaces/{id}/executions', async ({ request, response }) => {
				const url = new URL(request.url);
				calls.queries.push(url);
				if (url.searchParams.get('table_id') === OTHER) await gate;
				return response(200).json({
					data: [
						makeExecution({
							sql:
								url.searchParams.get('table_id') === OTHER
									? 'SELECT 2 FROM invoices'
									: 'SELECT 1 FROM orders'
						})
					],
					next_cursor: null
				});
			})
		);
		const view = render(TableDetail, { props: { table: tableRef(), tab: 'queries' } });
		await findSql('SELECT 1 FROM orders');

		await view.rerender({ table: invoices, tab: 'queries' });
		await waitFor(() => expect(calls.queries.at(-1)?.searchParams.get('table_id')).toBe(OTHER));
		expect(sqlTexts().some((text) => text.includes('SELECT 1 FROM orders'))).toBe(false);

		release();
		await findSql('SELECT 2 FROM invoices');
		expect(sqlTexts().some((text) => text.includes('SELECT 1 FROM orders'))).toBe(false);
	});

	describe('health', () => {
		it('shows the table measurement, read for that table only', async () => {
			serve();
			let url = new URL('http://localhost');
			server.use(
				http.get('/catalogs/{catalog_id}/table-health', ({ request, response }) => {
					url = new URL(request.url);
					return response(200).json([
						makeTableHealth({
							health_score: 72,
							snapshot_count: 12,
							file_count: 340,
							small_file_count: 120,
							total_size_bytes: 5 * 1024 * 1024,
							due_operations: ['optimize'],
							captured_at: '2026-01-01T00:00:00Z'
						})
					]);
				})
			);
			render(TableDetail, { props: { table: tableRef(), tab: 'health' } });

			expect(await screen.findByText('Health score')).toBeTruthy();
			expect(screen.getByText('72')).toBeTruthy();
			expect(screen.getByText('340')).toBeTruthy();
			expect(screen.getByText('5.0 MiB')).toBeTruthy();
			expect(screen.getByText(/Optimize|optimize/)).toBeTruthy();
			expect(url.searchParams.get('table')).toBe('orders');
			expect(url.searchParams.get('ns')).toBe('sales');
			const link = screen.getByRole('link', { name: 'Open in Monitoring' });
			expect(
				new URL(link.getAttribute('href') ?? '', 'http://localhost').searchParams.get('tab')
			).toBe('tables');
		});

		it('explains a table without a measurement', async () => {
			serve();
			server.use(
				http.get('/catalogs/{catalog_id}/table-health', ({ response }) => response(200).json([]))
			);
			render(TableDetail, { props: { table: tableRef(), tab: 'health' } });
			expect(await screen.findByText('No health data for this table')).toBeTruthy();
		});

		it('says so when the person cannot read the health, and offers a retry on other failures', async () => {
			serve();
			server.use(
				http.get('/catalogs/{catalog_id}/table-health', ({ response }) =>
					response(404).json({ code: 'not_found', message: 'catalog not found' })
				)
			);
			const view = render(TableDetail, { props: { table: tableRef(), tab: 'health' } });
			expect(await screen.findByText('Health is not available to you')).toBeTruthy();
			view.unmount();

			let fail = true;
			server.use(
				http.get('/catalogs/{catalog_id}/table-health', ({ response }) =>
					fail
						? HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
						: response(200).json([makeTableHealth({ health_score: 91 })])
				)
			);
			render(TableDetail, { props: { table: tableRef(), tab: 'health' } });
			expect(await screen.findByText('Could not load the table health')).toBeTruthy();
			fail = false;
			await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
			expect(await screen.findByText('91')).toBeTruthy();
		});

		it("never shows another table's health while the next one loads", async () => {
			serve();
			let release: () => void = () => {};
			const gate = new Promise<void>((resolve) => (release = resolve));
			server.use(
				http.get('/catalogs/{catalog_id}/table-health', async ({ request, response }) => {
					const table = new URL(request.url).searchParams.get('table');
					if (table === 'invoices') await gate;
					return response(200).json([
						makeTableHealth({ health_score: table === 'invoices' ? 33 : 99 })
					]);
				})
			);
			const view = render(TableDetail, { props: { table: tableRef(), tab: 'health' } });
			await screen.findByText('99');

			await view.rerender({ table: invoices, tab: 'health' });
			await waitFor(() => expect(screen.queryByText('99')).toBeNull());
			release();
			expect(await screen.findByText('33')).toBeTruthy();
		});
	});

	it('reads the snapshots only when their tab opens, through the table binding', async () => {
		serve();
		const reads: URL[] = [];
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ request, response }) => {
				reads.push(new URL(request.url));
				return response(200).json({ data: [makeTableSnapshot()], next_cursor: null });
			})
		);
		render(TableDetail, { props: { table: tableRef() } });
		await screen.findByText('orders');
		await openTab('Columns');
		await openTab('Lineage');
		expect(reads).toHaveLength(0);

		await openTab('Snapshots');
		expect(await screen.findByText('8124759283746501923')).toBeTruthy();
		expect(reads).toHaveLength(1);
		expect(reads[0].pathname).toContain(`/tables/${TABLE_ID}/snapshots`);
		expect(reads[0].searchParams.get('binding_id')).toBe(tableRef().bindings[0].binding_id);
	});

	it('keeps the tab list scrollable and compact for a narrow panel', async () => {
		serve();
		render(TableDetail, { props: { table: tableRef() } });
		await screen.findByText('orders');
		const list = screen.getByRole('tablist');
		expect(list.className).toContain('overflow-x-auto');
		for (const tab of screen.getAllByRole('tab')) {
			expect(tab.className).toContain('shrink-0');
		}
	});
});

// #1570: column tags are read with the metadata and written through the
// catalog by whoever manages the catalog's policies (FD9).
describe('TableDetail column tags (#1570)', () => {
	beforeEach(() => {
		clearMetadataCache();
		authStore.set(null);
		workspaceStore.select(makeWorkspace());
	});

	function withTags() {
		const columns = makeTableDetail().columns;
		columns[0].tags = ['contact', 'pii'];
		return columns;
	}

	function serveDetail(tags = false) {
		const columns = tags ? withTags() : makeTableDetail().columns;
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail({ columns }))
			)
		);
	}

	async function expand(name: string) {
		const row = await waitFor(() => {
			const found = document.querySelector<HTMLElement>(`[data-column="${name}"] button`);
			if (!found) throw new Error(`column ${name} not rendered`);
			return found;
		});
		await fireEvent.click(row);
	}

	it('shows the tags of each column and an unreadable value', async () => {
		const columns = withTags();
		columns[1].tags_error = 'tag "X" is not a short lowercase name';
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail({ columns }))
			)
		);
		render(TableDetail, { props: { table: tableRef(), tab: 'columns' } });

		expect(await screen.findByText('pii')).toBeTruthy();
		expect(screen.getByText('contact')).toBeTruthy();
		expect(screen.getByText('Tags could not be read')).toBeTruthy();
	});

	it('lets a global admin edit a column tags', async () => {
		authStore.set(makeMe({ global_actions: ['manage_data_policies'] }));
		serveDetail(true);
		render(TableDetail, { props: { table: tableRef(), tab: 'columns' } });
		await expand('id');

		await fireEvent.click(await screen.findByRole('button', { name: 'Edit tags of id' }));
		expect(await screen.findByRole('dialog', { name: 'Tags of id' })).toBeTruthy();
	});

	it('lets the connection owner edit through the catalog allowed_actions', async () => {
		authStore.set(makeMe({ global_actions: [] }));
		serveDetail(true);
		server.use(
			http.get('/catalogs/{catalog_id}', ({ response }) =>
				response(200).json(
					makeCatalogSummary({ allowed_actions: ['view', 'browse', 'manage_data_policies'] })
				)
			)
		);
		render(TableDetail, { props: { table: tableRef(), tab: 'columns' } });
		await expand('id');

		expect(await screen.findByRole('button', { name: 'Edit tags of id' })).toBeTruthy();
	});

	it('offers no editing without manage_data_policies', async () => {
		authStore.set(makeMe({ global_actions: [] }));
		serveDetail(true);
		let read = false;
		server.use(
			http.get('/catalogs/{catalog_id}', ({ response }) => {
				read = true;
				return response(200).json(makeCatalogSummary({ allowed_actions: ['view', 'browse'] }));
			})
		);
		render(TableDetail, { props: { table: tableRef(), tab: 'columns' } });
		await expand('id');
		await waitFor(() => expect(read).toBe(true));

		expect(screen.queryByRole('button', { name: 'Edit tags of id' })).toBeNull();
	});

	it('retries a failed permission lookup instead of treating it as denied', async () => {
		authStore.set(makeMe({ global_actions: [] }));
		serveDetail(true);
		let reads = 0;
		server.use(
			http.get('/catalogs/{catalog_id}', ({ response }) => {
				reads += 1;
				if (reads === 1) {
					return HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 });
				}
				return response(200).json(
					makeCatalogSummary({ allowed_actions: ['view', 'manage_data_policies'] })
				);
			})
		);
		render(TableDetail, { props: { table: tableRef(), tab: 'columns' } });

		expect(await screen.findByText(/Could not check whether you may edit tags/i)).toBeTruthy();
		await expand('id');
		expect(screen.queryByRole('button', { name: 'Edit tags of id' })).toBeNull();

		await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
		await waitFor(() => expect(reads).toBe(2));
		expect(await screen.findByRole('button', { name: 'Edit tags of id' })).toBeTruthy();
	});

	it('reloads the table after a tag is saved', async () => {
		authStore.set(makeMe({ global_actions: ['manage_data_policies'] }));
		let reads = 0;
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) => {
				reads += 1;
				const columns = makeTableDetail().columns;
				columns[0].tags = reads > 1 ? ['pii'] : [];
				return response(200).json(makeTableDetail({ columns }));
			}),
			http.put('/catalogs/{id}/tables/{schema}/{table}/column-tags', ({ response }) =>
				response(200).json({ columns: [{ name: 'id', tags: ['pii'] }] })
			)
		);
		render(TableDetail, { props: { table: tableRef(), tab: 'columns' } });
		await expand('id');

		await fireEvent.click(await screen.findByRole('button', { name: 'Edit tags of id' }));
		const input = await screen.findByLabelText('Add a tag');
		await fireEvent.input(input, { target: { value: 'pii' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Tags of id' })).toBeNull());
		await waitFor(() => expect(reads).toBeGreaterThanOrEqual(2));
		expect(await screen.findByText('pii')).toBeTruthy();
	});

	it('passes unreadable tags to the editor, which can still repair them', async () => {
		authStore.set(makeMe({ global_actions: ['manage_data_policies'] }));
		const columns = makeTableDetail().columns;
		columns[0].tags_error = 'tag "PII" is not a short lowercase name';
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail({ columns }))
			)
		);
		render(TableDetail, { props: { table: tableRef(), tab: 'columns' } });
		await expand('id');

		await fireEvent.click(await screen.findByRole('button', { name: 'Edit tags of id' }));
		const dialog = await screen.findByRole('dialog', { name: 'Tags of id' });
		expect(within(dialog).getByText(/The stored value cannot be read/i)).toBeTruthy();
		expect(within(dialog).getByText(/tag "PII" is not/i)).toBeTruthy();
		expect(
			(within(dialog).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled
		).toBe(false);
	});

	it('does not store a late re-read of one table under another selection', async () => {
		const OTHER = '00000000-0000-0000-0000-0000000000d2';
		authStore.set(makeMe({ global_actions: ['manage_data_policies'] }));
		let reads = 0;
		let release = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', async ({ params, response }) => {
				if (params.table_id === OTHER) {
					return response(200).json(makeTableDetail({ id: OTHER, name: 'invoices' }));
				}
				reads += 1;
				if (reads > 1) await gate;
				return response(200).json(makeTableDetail());
			}),
			http.put('/catalogs/{id}/tables/{schema}/{table}/column-tags', ({ response }) =>
				response(409).json({ code: 'concurrent_change', message: 'changed' })
			)
		);
		const view = render(TableDetail, { props: { table: tableRef(), tab: 'columns' } });
		await expand('id');
		await fireEvent.click(await screen.findByRole('button', { name: 'Edit tags of id' }));
		const input = await screen.findByLabelText('Add a tag');
		await fireEvent.input(input, { target: { value: 'pii' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(await screen.findByText('The resource changed since you loaded it.')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Read again' }));
		await waitFor(() => expect(reads).toBe(2));

		await view.rerender({
			table: { ...tableRef(), tableId: OTHER, tableName: 'invoices' },
			tab: 'columns'
		});
		expect(await screen.findByText('invoices')).toBeTruthy();
		release();
		// Let the late re-read settle: the panel must still show the other table.
		await new Promise((resolve) => setTimeout(resolve, 20));
		expect(screen.getByText('invoices')).toBeTruthy();
		expect(screen.queryByText('orders')).toBeNull();
	});

	it('closes the tag editor when the selected table changes', async () => {
		const OTHER = '00000000-0000-0000-0000-0000000000d2';
		authStore.set(makeMe({ global_actions: ['manage_data_policies'] }));
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ params, response }) =>
				response(200).json(
					params.table_id === OTHER
						? makeTableDetail({ id: OTHER, name: 'invoices' })
						: makeTableDetail()
				)
			)
		);
		const view = render(TableDetail, { props: { table: tableRef(), tab: 'columns' } });
		await expand('id');
		await fireEvent.click(await screen.findByRole('button', { name: 'Edit tags of id' }));
		expect(await screen.findByRole('dialog', { name: 'Tags of id' })).toBeTruthy();

		await view.rerender({
			table: { ...tableRef(), tableId: OTHER, tableName: 'invoices' },
			tab: 'columns'
		});

		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Tags of id' })).toBeNull());
	});
});
