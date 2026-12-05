import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { EditorView } from '@codemirror/view';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
type Leave = (navigation: {
	cancel: () => void;
	to: { url: URL } | null;
	willUnload: boolean;
}) => void;
const nav = vi.hoisted(() => ({ guards: [] as Leave[] }));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: (callback: Leave) => nav.guards.push(callback)
}));

import { http, server } from '../../test/server';
import { makeWorkspace } from '../../test/factories';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { clearMetadataCache } from '#lib/metadata/client.js';
import RetrieverForm from './RetrieverForm.svelte';
import { retrieverDraft } from './draft.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const BINDING = '00000000-0000-0000-0000-0000000000b1';

function destination() {
	return {
		binding_id: BINDING,
		engine_catalog_name: 'lake',
		connector: 'iceberg',
		catalog: { id: '00000000-0000-0000-0000-0000000000c1', name: 'lake' },
		engine: { id: '00000000-0000-0000-0000-0000000000e1', name: 'trino', kind: 'trino' }
	};
}

// What the destination catalog already has: namespaces and, per namespace, tables.
function serveCatalog(
	options: { namespaces?: string[]; tables?: Record<string, string[]>; fail?: boolean } = {}
) {
	const namespaces = options.namespaces ?? ['sales', 'mart'];
	const tables = options.tables ?? { sales: ['orders'], mart: [] };
	server.use(
		http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/namespaces', ({ response }) =>
			options.fail
				? (HttpResponse.json({ code: 'forbidden', message: 'no access' }, { status: 403 }) as never)
				: response(200).json({
						freshness: { metadata_synced_at: '2026-01-01T00:00:00Z' },
						items: namespaces.map((item) => ({ path: [item] }))
					})
		),
		http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/tables', ({ request, response }) => {
			const ns = new URL(request.url).searchParams.get('ns') ?? '';
			return response(200).json({
				freshness: { metadata_synced_at: '2026-01-01T00:00:00Z' },
				items: (tables[ns] ?? []).map((name, index) => ({
					id: `00000000-0000-0000-0000-00000000010${index}`,
					name,
					kind: 'table' as const
				})),
				next_cursor: null
			});
		}),
		http.get('/dialects/{name}', ({ response }) =>
			response(200).json({ name: 'trino', formatter_language: 'trino', codemirror_base: 'Trino' })
		)
	);
}

// The SQL editor is CodeMirror: text goes in through its view, as a person's typing does.
function typeSql(text: string) {
	const view = EditorView.findFromDOM(document.querySelector('.cm-editor') as HTMLElement);
	if (!view) throw new Error('no SQL editor on the page');
	view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text } });
}

beforeEach(() => {
	clearMetadataCache();
	retrieverDraft.take();
	serveCatalog();
});
afterEach(() => retrieverDraft.take());

describe('RetrieverForm', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination()])
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({
					valid: true,
					next: ['2026-10-18T03:00:00Z'],
					min_interval_ok: true,
					time_zone: 'UTC'
				})
			)
		);
	});

	it('lists the writable destinations and previews the schedule from the server', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });

		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());

		await fireEvent.click(screen.getByRole('button', { name: 'Every day at 03:00' }));
		await waitFor(() => expect(screen.getAllByText(/2026/).length).toBeGreaterThan(0));
	});

	it('shows the minimum-interval warning from the preview', async () => {
		server.use(
			http.post('/cron/preview', ({ response }) =>
				response(200).json({
					valid: true,
					next: ['2026-10-18T03:00:00Z'],
					min_interval_ok: false,
					time_zone: 'UTC'
				})
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });

		await waitFor(() => expect(screen.getByText(/The minimum interval is 5 minutes/)).toBeTruthy());
	});
	// #462: a validation result only stands for the SQL and destination it ran on.
	it('drops the validation result when the definition changes', async () => {
		let valid = true;
		server.use(
			http.post('/workspaces/{id}/retrievers/validate', ({ response }) =>
				valid
					? response(200).json({ ok: true })
					: response(422).json({ code: 'validation_error', message: 'bad SQL', errors: [] })
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());

		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));
		expect(await screen.findByText('Valid on the destination')).toBeTruthy();
		typeSql('SELECT 2');
		await waitFor(() => expect(screen.queryByText('Valid on the destination')).toBeNull());

		valid = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));
		expect(await screen.findByText('Validation failed')).toBeTruthy();
		typeSql('SELECT 3');
		await waitFor(() => expect(screen.queryByText('Validation failed')).toBeNull());
		expect(screen.queryByText('bad SQL')).toBeNull();
	});

	it('keeps the result when only the schedule changes', async () => {
		server.use(
			http.post('/workspaces/{id}/retrievers/validate', ({ response }) =>
				response(200).json({ ok: true })
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());

		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));
		expect(await screen.findByText('Valid on the destination')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Every day at 03:00' }));
		expect(screen.getByText('Valid on the destination')).toBeTruthy();
	});
});

// #1229: Create says what is missing and moves focus to the first field.
describe('RetrieverForm required fields (#1229)', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination()])
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({ valid: true, next: [], min_interval_ok: true, time_zone: 'UTC' })
			)
		);
	});

	it('marks each empty required field and focuses the first', async () => {
		let created = 0;
		server.use(
			http.post('/workspaces/{id}/retrievers', ({ response }) => {
				created += 1;
				return response(201).json({} as never);
			})
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		const create = await screen.findByRole('button', { name: 'Create retriever' });
		expect(screen.queryByRole('alert')).toBeNull();

		await fireEvent.click(create);

		const name = screen.getByLabelText('Name *');
		await waitFor(() => expect(document.activeElement).toBe(name));
		expect(name.getAttribute('aria-invalid')).toBe('true');
		for (const label of ['Namespace', 'Table']) {
			expect(screen.getByLabelText(new RegExp('^' + label)).getAttribute('aria-invalid')).toBe(
				'true'
			);
		}
		expect(screen.getAllByText('This field is required.').length).toBeGreaterThanOrEqual(3);
		expect(created).toBe(0);
	});

	it('clears a mark as soon as its field is filled', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await fireEvent.click(await screen.findByRole('button', { name: 'Create retriever' }));
		const name = screen.getByLabelText('Name *');
		await waitFor(() => expect(name.getAttribute('aria-invalid')).toBe('true'));

		await fireEvent.input(name, { target: { value: 'daily-orders' } });

		await waitFor(() => expect(name.getAttribute('aria-invalid')).toBeNull());
	});
});

// #1236: leaving the retriever form with edits asks first.
describe('RetrieverForm leaving', () => {
	beforeEach(() => {
		nav.guards.length = 0;
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination()])
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({ valid: true, next: [], min_interval_ok: true, time_zone: 'UTC' })
			)
		);
	});

	function leave() {
		const cancel = vi.fn();
		nav.guards.at(-1)?.({
			cancel,
			to: { url: new URL('/retrievers', window.location.origin) },
			willUnload: false
		});
		return cancel;
	}

	it('asks after an edit and not before', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		const name = await screen.findByLabelText('Name *');

		expect(leave()).not.toHaveBeenCalled();
		await fireEvent.input(name, { target: { value: 'daily-orders' } });
		expect(leave()).toHaveBeenCalledOnce();
	});
});

// #1250: a request that does not answer is said, not swallowed.
describe('RetrieverForm failures', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination()])
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({ valid: true, next: [], min_interval_ok: true, time_zone: 'UTC' })
			)
		);
	});

	it('says the destinations could not be loaded, and retries to show them', async () => {
		let failing = true;
		server.use(
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				failing
					? (HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never)
					: response(200).json([destination()])
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });

		expect(await screen.findByText('Could not load the destinations')).toBeTruthy();
		// A failed read is not "no writable destination".
		expect(screen.queryByText('No writable destination')).toBeNull();

		failing = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());
		expect(screen.queryByText('Could not load the destinations')).toBeNull();
	});

	it('says why validating failed when the request does not answer', async () => {
		server.use(
			http.post('/workspaces/{id}/retrievers/validate', () => HttpResponse.error() as never)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());

		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));

		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByText('Valid on the destination')).toBeNull();
	});

	it('says why saving failed when the request does not answer, and keeps the edits', async () => {
		server.use(http.post('/workspaces/{id}/retrievers', () => HttpResponse.error() as never));
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());
		await fireEvent.input(screen.getByLabelText('Name *'), { target: { value: 'daily-orders' } });
		typeSql('SELECT 1');
		await fireEvent.change(screen.getByLabelText('Namespace *'), { target: { value: 'mart' } });
		await fireEvent.input(screen.getByLabelText('Table *'), { target: { value: 'daily' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Every day at 03:00' }));
		const create = screen.getByRole('button', { name: 'Create retriever' }) as HTMLButtonElement;

		await fireEvent.click(create);

		expect(await screen.findByRole('alert')).toBeTruthy();
		await waitFor(() => expect(create.disabled).toBe(false));
		expect((screen.getByLabelText('Name *') as HTMLInputElement).value).toBe('daily-orders');
	});
});

// #1269: start from a query, choose where it goes, and know what a refresh replaces.
describe('RetrieverForm from a query', () => {
	let created: Record<string, unknown>[] = [];

	beforeEach(() => {
		created = [];
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination()])
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({
					valid: true,
					next: ['2026-10-18T06:00:00Z', '2026-10-19T06:00:00Z'],
					min_interval_ok: true,
					time_zone: 'America/Sao_Paulo'
				})
			),
			http.post('/workspaces/{id}/retrievers', async ({ request, response }) => {
				created.push((await request.json()) as Record<string, unknown>);
				return response(201).json({} as never);
			})
		);
	});

	async function fill(table: string, namespace = 'mart') {
		await fireEvent.input(await screen.findByLabelText('Name *'), { target: { value: 'daily' } });
		const select = (await screen.findByLabelText('Namespace *')) as HTMLSelectElement;
		await waitFor(() => expect(select.disabled).toBe(false));
		await fireEvent.change(select, { target: { value: namespace } });
		await fireEvent.input(screen.getByLabelText('Table *'), { target: { value: table } });
	}

	it('copies the query and says what differs from where it was written', async () => {
		retrieverDraft.offer({
			sql: 'SELECT * FROM orders',
			name: 'Weekly revenue',
			origin: { engine: 'warehouse', catalog: 'tpch', schema: 'sf1' }
		});
		render(RetrieverForm, {
			props: { draft: retrieverDraft.take(), ondone: vi.fn() }
		});

		expect(await screen.findByText('Copied from a query')).toBeTruthy();
		expect((screen.getByLabelText('Name *') as HTMLInputElement).value).toBe('Weekly revenue');
		await waitFor(() =>
			expect(document.querySelector('.cm-content')?.textContent).toContain('SELECT * FROM orders')
		);
		const note = screen.getByRole('note', { name: 'Copied from a query' });
		expect(note.textContent).toContain(
			'Changing the saved query later does not change this retriever'
		);
		expect(note.textContent).toContain('engine warehouse');
		expect(note.textContent).toContain('catalog tpch');
		expect(note.textContent).toContain('default schema was sf1');
	});

	it('says nothing is different when the query was written for the same place', async () => {
		render(RetrieverForm, {
			props: {
				draft: {
					sql: 'SELECT 1',
					name: 'q',
					origin: { engine: 'trino', catalog: 'lake', schema: '' }
				},
				ondone: vi.fn()
			}
		});
		const note = await screen.findByRole('note', { name: 'Copied from a query' });
		expect(note.querySelector('li')).toBeNull();
	});

	it('offers the namespaces of the catalog, and a new one', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		const select = (await screen.findByLabelText('Namespace *')) as HTMLSelectElement;
		await waitFor(() =>
			expect(Array.from(select.options).map((option) => option.textContent)).toEqual([
				'Choose a namespace',
				'mart',
				'sales',
				'New namespace…'
			])
		);
		await fireEvent.change(select, { target: { value: '\u0000new' } });
		const typed = (await screen.findByLabelText('Namespace *')) as HTMLInputElement;
		expect(typed.tagName).toBe('INPUT');
		expect(screen.getByText(/creates this namespace/)).toBeTruthy();
	});

	it('types the namespace when the catalog metadata cannot be read', async () => {
		serveCatalog({ fail: true });
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await waitFor(() => expect(screen.getByLabelText('Namespace *').tagName).toBe('INPUT'));
		expect(await screen.findByText(/namespaces could not be read/)).toBeTruthy();
	});

	it('refuses a table name the engine would not accept before saving', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await fill('daily-orders');
		expect(await screen.findByText(/letters, digits and underscores/)).toBeTruthy();
		typeSql('SELECT 1');
		await fireEvent.click(screen.getByRole('button', { name: 'Create retriever' }));
		expect(created).toHaveLength(0);
	});

	it('says a new table will be created, and saves without a confirmation', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await fill('daily');
		expect(
			await screen.findByText('daily is not in the catalog yet; the first refresh creates it.')
		).toBeTruthy();
		expect(screen.queryByText('daily already exists')).toBeNull();
		typeSql('SELECT 1');
		await fireEvent.click(screen.getByRole('button', { name: 'Create retriever' }));
		await waitFor(() => expect(created).toHaveLength(1));
		expect(created[0]).toMatchObject({
			dest_namespace: 'mart',
			dest_table: 'daily',
			confirm_replace: false
		});
	});

	it('asks before replacing a table the catalog lists, and sends the confirmation', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await fill('orders', 'sales');
		expect(await screen.findByText('orders already exists')).toBeTruthy();
		typeSql('SELECT 1');

		// Not confirmed: nothing is sent and the box is named.
		await fireEvent.click(screen.getByRole('button', { name: 'Create retriever' }));
		expect(
			await screen.findByText('Confirm that the first refresh replaces the table.')
		).toBeTruthy();
		expect(created).toHaveLength(0);

		await fireEvent.click(
			screen.getByRole('checkbox', { name: 'Replace the existing table on the first refresh' })
		);
		await fireEvent.click(screen.getByRole('button', { name: 'Create retriever' }));
		await waitFor(() => expect(created).toHaveLength(1));
		expect(created[0]).toMatchObject({
			dest_namespace: 'sales',
			dest_table: 'orders',
			confirm_replace: true
		});
	});

	it('asks again when the destination changes after confirming', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await fill('orders', 'sales');
		await fireEvent.click(
			await screen.findByRole('checkbox', {
				name: 'Replace the existing table on the first refresh'
			})
		);
		await fireEvent.input(screen.getByLabelText('Table *'), { target: { value: 'daily' } });
		await waitFor(() => expect(screen.queryByText('orders already exists')).toBeNull());
		await fireEvent.input(screen.getByLabelText('Table *'), { target: { value: 'orders' } });
		const box = await screen.findByRole('checkbox', {
			name: 'Replace the existing table on the first refresh'
		});
		expect((box as HTMLInputElement).checked).toBe(false);
	});

	// The metadata is the last sync: the server knows a table the page does not.
	it('shows the warning when the server says the table exists', async () => {
		let answered = 0;
		server.use(
			http.post('/workspaces/{id}/retrievers', ({ response }) => {
				answered += 1;
				return response(422).json({
					code: 'destination_table_exists',
					message: 'the destination table already exists',
					errors: []
				});
			})
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await fill('fresh_table');
		typeSql('SELECT 1');
		await fireEvent.click(screen.getByRole('button', { name: 'Create retriever' }));

		expect(await screen.findByText('fresh_table already exists')).toBeTruthy();
		expect(answered).toBe(1);
		expect(screen.queryByRole('alert', { name: /./ })).toBeNull();
	});

	it('marks the SQL editor when the server rejects the definition', async () => {
		server.use(
			http.post('/workspaces/{id}/retrievers/validate', ({ response }) =>
				response(422).json({
					code: 'validation_error',
					message: 'definition_sql must be exactly one statement',
					fields: [{ field: 'definition_sql', code: 'single_statement' }],
					errors: []
				})
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await screen.findByText(/trino · lake/);
		typeSql('SELECT 1; SELECT 2');
		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));

		// The headline is in the person's language; the server's words are the detail.
		expect(await screen.findByText('Use exactly one statement.')).toBeTruthy();
		expect(screen.getByText('definition_sql must be exactly one statement')).toBeTruthy();
		const content = document.querySelector('.cm-content') as HTMLElement;
		expect(content.getAttribute('aria-invalid')).toBe('true');
		// Editing the text takes the mark away: it was about the text that was refused.
		typeSql('SELECT 1');
		await waitFor(() => expect(screen.queryByText('Use exactly one statement.')).toBeNull());
		expect(screen.queryByText('definition_sql must be exactly one statement')).toBeNull();
	});

	it('drops the mark of a refusal when the destination changes', async () => {
		const other = {
			...destination(),
			binding_id: '00000000-0000-0000-0000-0000000000b2',
			engine: { id: '00000000-0000-0000-0000-0000000000e2', name: 'spark', kind: 'spark' }
		};
		server.use(
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination(), other])
			),
			http.post('/workspaces/{id}/retrievers/validate', ({ response }) =>
				response(422).json({
					code: 'validation_error',
					message: 'definition_sql must be exactly one statement',
					fields: [{ field: 'definition_sql', code: 'single_statement' }],
					errors: []
				})
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await screen.findByText(/trino · lake/);
		typeSql('SELECT 1; SELECT 2');
		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));
		expect(await screen.findByText('Use exactly one statement.')).toBeTruthy();

		await fireEvent.change(screen.getByLabelText('Destination *'), {
			target: { value: other.binding_id }
		});
		await waitFor(() => expect(screen.queryByText('Use exactly one statement.')).toBeNull());
	});

	it('goes to the engine the query was written for when two engines share a catalog name', async () => {
		const spark = {
			...destination(),
			binding_id: '00000000-0000-0000-0000-0000000000b2',
			engine: { id: '00000000-0000-0000-0000-0000000000e2', name: 'spark', kind: 'spark' }
		};
		server.use(
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination(), spark])
			)
		);
		render(RetrieverForm, {
			props: {
				draft: {
					sql: 'SELECT 1',
					name: 'q',
					origin: { engine: 'spark', catalog: 'lake', schema: '' }
				},
				ondone: vi.fn()
			}
		});
		await waitFor(() =>
			expect((screen.getByLabelText('Destination *') as HTMLSelectElement).value).toBe(
				spark.binding_id
			)
		);
	});

	it('treats a table in another letter case as the listed one', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await fill('ORDERS', 'sales');
		expect(await screen.findByText('ORDERS already exists')).toBeTruthy();
	});

	it('does not let a read-only viewer edit the SQL', async () => {
		render(RetrieverForm, { props: { readOnly: true, ondone: vi.fn() } });
		await waitFor(() => expect(document.querySelector('.cm-content')).toBeTruthy());
		expect(document.querySelector('.cm-content')?.getAttribute('contenteditable')).toBe('false');
	});

	it('names the zone that controls the schedule and shows each run there and in the viewer zone', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		expect(await screen.findByText('Runs in America/Sao_Paulo')).toBeTruthy();
		const table = screen.getByRole('table', { name: 'Next runs' });
		// One column per zone, each run once in both.
		expect(table.querySelectorAll('tbody tr')).toHaveLength(2);
		const heads = [...table.querySelectorAll('th')].map((cell) => cell.textContent);
		expect(heads[0]).toBe('America/Sao_Paulo');
		expect(heads[1]).toMatch(/^Your time \(/);
		// 06:00 UTC is 03:00 in São Paulo.
		expect(table.querySelector('tbody td')?.textContent).toContain('3:00');
		expect(screen.getByText(/CRON_TZ=Region\/City/)).toBeTruthy();
	});
});
