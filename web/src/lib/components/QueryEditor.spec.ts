import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { EditorView } from '@codemirror/view';
import { delay } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { editor } from '$lib/stores/editor.svelte';
import { catalogAccessStore } from '$lib/stores/catalogAccess.svelte';
import { loadDrafts } from '$lib/workbench/drafts';
import { clearEnginesCache } from '$lib/engines/client';
import { clearMetadataCache } from '$lib/metadata/client';
import { http, server } from '../../test/server';
import { makeSavedQuery, makeSpace, makeTableDetail, makeWorkspace } from '../../test/factories';
import { formatKeys } from '$lib/util/keys';
import { toasts } from '$lib/ui/toast.svelte';
import { formatSQL, SqlToolLoadError, statementSpans } from '$lib/workbench/sqlingo';
import QueryEditor from './QueryEditor.svelte';
import RightSidebar from './RightSidebar.svelte';

vi.mock('$lib/workbench/sqlingo', async (importOriginal) => {
	const actual = await importOriginal<typeof import('$lib/workbench/sqlingo')>();
	return {
		...actual,
		formatSQL: vi.fn(actual.formatSQL),
		statementSpans: vi.fn(actual.statementSpans)
	};
});

vi.mock('$lib/workbench/drafts', async (importOriginal) => ({
	...(await importOriginal<typeof import('$lib/workbench/drafts')>()),
	loadDrafts: vi.fn(async () => []),
	saveDrafts: vi.fn(async () => {}),
	clearDrafts: vi.fn(async () => {})
}));

const WS = '00000000-0000-0000-0000-000000000001';
const BINDING = '00000000-0000-0000-0000-0000000000b1';
const ENGINE = '00000000-0000-0000-0000-000000000004';
const CATALOG = '00000000-0000-0000-0000-0000000000c1';
const EXECUTION = '00000000-0000-0000-0000-0000000000e1';

class FakeWebSocket {
	static instances: FakeWebSocket[] = [];
	onmessage: ((event: MessageEvent) => void) | null = null;
	onerror: (() => void) | null = null;
	constructor(readonly url: string) {
		FakeWebSocket.instances.push(this);
	}
	close() {}
	// What the server would send.
	push(event: unknown) {
		this.onmessage?.({ data: JSON.stringify(event) } as MessageEvent);
	}
}

function mockWorkbench() {
	server.use(
		http.get('/workspaces', ({ response }) =>
			response(200).json([
				makeWorkspace({ id: WS, default_binding_id: BINDING, default_schema: 'sales' })
			])
		),
		http.get('/workspaces/{id}/targets', ({ response }) =>
			response(200).json([
				{
					binding_id: BINDING,
					catalog_id: CATALOG,
					catalog_name: 'lake',
					engine_id: ENGINE,
					engine_name: 'trino',
					engine_kind: 'trino',
					engine_catalog_name: 'lake_t',
					mode: 'adopted',
					is_default: true
				}
			])
		),
		http.get('/engines', ({ response }) =>
			response(200).json([
				{
					id: ENGINE,
					name: 'trino',
					kind: 'trino',
					class: 'federated',
					connection_id: '00000000-0000-0000-0000-000000000005',
					identity_mode: 'connection',
					enabled: true,
					data_policies: false,
					created_at: '2026-01-01T00:00:00Z',
					version: '483',
					allowed_actions: ['view'],
					dialect: { name: 'trino', formatter_language: 'trino', codemirror_base: 'StandardSQL' },
					capabilities: {
						dialect: 'trino',
						identity_modes: ['connection'],
						read_only: 'enforced',
						supports_cancel: true,
						cancel_scope: 'any_process',
						transactions: false,
						multiple_result_sets: false,
						multiple_catalogs: true,
						namespace_depth: 1,
						session_schema: true,
						supports_explain: true,
						supports_time_travel: false,
						supports_catalog_ddl: false,
						monitoring: true,
						iceberg_maintenance: false,
						arrow_native: true,
						max_identifier_length: 0,
						identifier_case: 'preserve'
					}
				}
			])
		),
		http.get('/dialects/{name}', ({ response }) =>
			response(200).json({
				name: 'trino',
				formatter_language: 'trino',
				codemirror_base: 'StandardSQL'
			})
		),
		http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/namespaces', ({ response }) =>
			response(200).json({
				freshness: { metadata_synced_at: null },
				items: [{ path: ['sales'] }]
			})
		),
		http.post('/ws-tickets', ({ response }) =>
			response(201).json({ ticket: 'ticket-1', expires_at: '2030-01-01T00:00:00Z' })
		)
	);
}

// The whole script runs from ⇧⌘/Ctrl+Shift+Enter in the editor (#417).
async function runWholeScript() {
	const content = document.querySelector('.cm-content') as HTMLElement;
	await fireEvent.keyDown(content, { key: 'Enter', code: 'Enter', ctrlKey: true, shiftKey: true });
}

describe('QueryEditor', () => {
	beforeEach(() => {
		clearEnginesCache();
		clearMetadataCache();
		localStorage.clear();
		editor.resetTabs();
		FakeWebSocket.instances = [];
		vi.stubGlobal('WebSocket', FakeWebSocket);
	});

	it('selects the workspace default target and shows the engine status', async () => {
		mockWorkbench();
		render(QueryEditor);

		expect(await screen.findByText('trino · trino')).toBeTruthy();
		expect(screen.getByText('483')).toBeTruthy();

		const engine = screen.getByLabelText('Engine') as HTMLSelectElement;
		const catalog = screen.getByLabelText('Catalog') as HTMLSelectElement;
		await waitFor(() => expect(engine.value).toBe(ENGINE));
		await waitFor(() => expect(catalog.value).toBe(BINDING));

		const schema = screen.getByLabelText('Schema') as HTMLSelectElement;
		await waitFor(() => expect(schema.value).toBe('sales'));
		expect(screen.getByText('Ln 1, Col 1')).toBeTruthy();
	});

	it('retries a failed target load from the error surface', async () => {
		mockWorkbench();
		let fail = true;
		const lake = {
			binding_id: BINDING,
			catalog_id: CATALOG,
			catalog_name: 'lake',
			engine_id: ENGINE,
			engine_name: 'trino',
			engine_kind: 'trino',
			engine_catalog_name: 'lake_t',
			mode: 'adopted' as const,
			is_default: true
		};
		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				fail
					? response(404).json({ code: 'not_found', message: 'boom' })
					: response(200).json([lake])
			)
		);

		render(QueryEditor);

		const retry = await screen.findByRole('button', { name: 'Try again' });
		fail = false;
		await fireEvent.click(retry);

		const catalog = screen.getByLabelText('Catalog') as HTMLSelectElement;
		await waitFor(() => expect(catalog.value).toBe(BINDING));
	});

	it('retries a failed namespace load from the error surface', async () => {
		mockWorkbench();
		let fail = true;
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/namespaces', ({ response }) =>
				fail
					? response(404).json({ code: 'not_found', message: 'boom' })
					: response(200).json({
							freshness: { metadata_synced_at: null },
							items: [{ path: ['sales'] }]
						})
			)
		);

		render(QueryEditor);

		const retry = await screen.findByRole('button', { name: 'Try again' });
		fail = false;
		await fireEvent.click(retry);

		const schema = screen.getByLabelText('Schema') as HTMLSelectElement;
		await waitFor(() =>
			expect([...schema.options].some((option) => option.value === 'sales')).toBe(true)
		);
	});

	it('publishes its target for the SQL reference in the Inspector (#979)', async () => {
		mockWorkbench();
		render(QueryEditor);
		await waitFor(() =>
			expect(editor.referenceScope).toEqual({
				workspaceId: WS,
				catalogId: CATALOG,
				bindingId: BINDING
			})
		);
	});

	it('inserts what the Inspector sends at the cursor (#979)', async () => {
		mockWorkbench();
		render(QueryEditor);
		await waitFor(() => expect(editor.referenceScope).not.toBeNull());
		editor.insert('count()', 6);
		await waitFor(() =>
			expect(document.querySelector('.cm-content')?.textContent).toContain('count()')
		);
	});

	it('generates a DML template at the cursor from the metadata list (#1190)', async () => {
		mockWorkbench();
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail())
			)
		);
		render(QueryEditor);
		await screen.findByText('trino · trino');
		await waitFor(() => expect(editor.referenceScope).not.toBeNull());

		editor.generateSql('select', {
			tableId: makeTableDetail().id,
			tableName: 'orders',
			namespace: ['sales'],
			catalogId: CATALOG,
			catalog: 'lake_t'
		});

		const content = document.querySelector('.cm-content') as HTMLElement;
		await waitFor(() =>
			expect(content.textContent).toContain(
				'SELECT id, order_note FROM lake_t.sales.orders WHERE ...'
			)
		);
		// Applied once: the request is consumed, so a remount cannot replay it.
		expect(editor.pendingGenerate).toBeNull();
	});

	it('inserts a placeholder template and warns when column metadata fails (#1190)', async () => {
		mockWorkbench();
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(404).json({ code: 'not_found', message: 'gone' })
			)
		);
		render(QueryEditor);
		await screen.findByText('trino · trino');
		await waitFor(() => expect(editor.referenceScope).not.toBeNull());

		editor.generateSql('select', {
			tableId: 'missing',
			tableName: 'orders',
			namespace: ['sales'],
			catalogId: CATALOG,
			catalog: 'lake_t'
		});

		const content = document.querySelector('.cm-content') as HTMLElement;
		// The statement is still usable: `*` stands in for the columns.
		await waitFor(() =>
			expect(content.textContent).toContain('SELECT * FROM lake_t.sales.orders WHERE ...')
		);
		const toast = toasts.items.find((item) => item.tone === 'error');
		expect(toast?.message).toContain('Column metadata is unavailable');
		if (toast) toasts.dismiss(toast.id);
	});

	it('keeps the source tab target when generated SQL opens in a new tab (#1190)', async () => {
		mockWorkbench();
		const secondBinding = '00000000-0000-0000-0000-0000000000b2';
		const secondCatalog = '00000000-0000-0000-0000-0000000000c2';
		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				response(200).json([
					{
						binding_id: BINDING,
						catalog_id: CATALOG,
						catalog_name: 'lake',
						engine_id: ENGINE,
						engine_name: 'trino',
						engine_kind: 'trino',
						engine_catalog_name: 'lake_t',
						mode: 'adopted',
						is_default: true
					},
					{
						binding_id: secondBinding,
						catalog_id: secondCatalog,
						catalog_name: 'analytics',
						engine_id: ENGINE,
						engine_name: 'trino',
						engine_kind: 'trino',
						engine_catalog_name: 'analytics_t',
						mode: 'adopted',
						is_default: false
					}
				])
			),
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail())
			)
		);
		render(QueryEditor);
		await screen.findByText('trino · trino');
		await waitFor(() => expect(editor.referenceScope).not.toBeNull());
		const catalog = screen.getByLabelText('Catalog') as HTMLSelectElement;
		await waitFor(() => expect(catalog.options.length).toBe(2));

		const source = editor.activeTab;
		editor.setTarget(source.id, secondBinding, 'analytics', true);
		await waitFor(() => expect(source.bindingId).toBe(secondBinding));
		source.readOnly = true;
		const before = editor.tabs.length;

		editor.generateSql('update', {
			tableId: makeTableDetail().id,
			tableName: 'orders',
			namespace: ['sales'],
			catalogId: CATALOG,
			catalog: 'lake_t'
		});

		await waitFor(() => expect(editor.tabs.length).toBe(before + 1));
		const opened = editor.activeTab;
		expect(opened.sql).toContain('UPDATE lake_t.sales.orders SET');
		// The generated statement runs against the target the user was on, not
		// the workspace default (which is the first binding).
		expect(opened.bindingId).toBe(secondBinding);
		expect(opened.schema).toBe('analytics');
		expect(opened.savedBindingId).toBe(secondBinding);
	});

	it('names the table catalog as the tab engine does (#1190)', async () => {
		mockWorkbench();
		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				response(200).json([
					{
						binding_id: BINDING,
						catalog_id: CATALOG,
						catalog_name: 'lake',
						engine_id: ENGINE,
						engine_name: 'trino',
						engine_kind: 'trino',
						// The active engine names the table's catalog differently
						// from the tree's binding.
						engine_catalog_name: 'lake_active',
						mode: 'adopted',
						is_default: true
					}
				])
			),
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail())
			)
		);
		render(QueryEditor);
		await screen.findByText('trino · trino');
		await waitFor(() => expect(editor.referenceScope).not.toBeNull());

		editor.generateSql('select', {
			tableId: makeTableDetail().id,
			tableName: 'orders',
			namespace: ['sales'],
			catalogId: CATALOG,
			// The tree resolved a different engine's name.
			catalog: 'lake_tree'
		});

		const content = document.querySelector('.cm-content') as HTMLElement;
		await waitFor(() => expect(content.textContent).toContain('FROM lake_active.sales.orders'));
	});

	it('warns when the table catalog is not bound to the tab engine (#1190)', async () => {
		mockWorkbench();
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail())
			)
		);
		render(QueryEditor);
		await screen.findByText('trino · trino');
		await waitFor(() => expect(editor.referenceScope).not.toBeNull());

		editor.generateSql('select', {
			tableId: makeTableDetail().id,
			tableName: 'orders',
			namespace: ['sales'],
			// Not one of the workspace targets.
			catalogId: '00000000-0000-0000-0000-0000000000ff',
			catalog: 'somewhere'
		});

		await waitFor(() =>
			expect(
				toasts.items.some((item) => item.message.includes("not bound to this tab's engine"))
			).toBe(true)
		);
		for (const toast of [...toasts.items]) if (toast.tone === 'error') toasts.dismiss(toast.id);
	});

	it('groups Convert dialect and Optimize SQL under Transform, and keeps Format apart (#979)', async () => {
		mockWorkbench();
		render(QueryEditor);
		await screen.findByText('trino · trino');

		// Format is its own button; the old Convert and Optimize buttons are gone.
		expect(screen.getByRole('button', { name: 'Format' })).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Convert' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Optimize' })).toBeNull();

		await fireEvent.click(screen.getByRole('button', { name: 'Transform' }));
		const items = screen.getAllByRole('menuitem').map((item) => item.textContent?.trim());
		expect(items).toEqual(['Convert dialect', 'Optimize SQL']);

		await fireEvent.click(screen.getByRole('menuitem', { name: 'Optimize SQL' }));
		expect(await screen.findByRole('dialog')).toBeTruthy();
	});

	it('keeps Run, Explain, Format, Transform and Save in order and drops Commands (#979)', async () => {
		mockWorkbench();
		render(QueryEditor);
		await screen.findByText('trino · trino');

		const names = ['Run', 'Explain', 'Format', 'Transform', 'Save'].map((name) =>
			screen.getByRole('button', { name: new RegExp(`^${name}`) })
		);
		// Document order is the toolbar order: execution, editing, persistence.
		for (let i = 1; i < names.length; i++) {
			expect(
				names[i - 1].compareDocumentPosition(names[i]) & Node.DOCUMENT_POSITION_FOLLOWING
			).toBeTruthy();
		}
		expect(screen.queryByRole('button', { name: 'Commands' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Functions' })).toBeNull();
	});

	it('shows where the document stands on the Save button (#979)', async () => {
		mockWorkbench();
		render(QueryEditor);
		await screen.findByText('trino · trino');

		// Never saved: a plain blue Save.
		const save = screen.getByTestId('save-button');
		expect(save.getAttribute('data-save-state')).toBe('new');
		expect(save.textContent?.trim()).toBe('Save');
		expect(save.className).toContain('bg-primary');

		// Saved and unchanged: subdued, no blue fill, and it says so.
		const tab = editor.activeTab;
		editor.markSaved(tab.id, {
			id: 'q1',
			version: 1,
			workspace_id: WS,
			space_id: 's',
			folder_id: null,
			slug: 'q',
			name: 'Q',
			sql: tab.sql
		} as never);
		await waitFor(() => expect(save.getAttribute('data-save-state')).toBe('saved'));
		expect(save.textContent?.trim()).toBe('Saved');
		expect(save.className).not.toContain('bg-primary');

		// Edited on top of the saved version: Save again, with the pending-changes mark.
		editor.updateSql(tab.id, 'SELECT 2');
		await waitFor(() => expect(save.getAttribute('data-save-state')).toBe('modified'));
		expect(save.className).toContain('bg-primary');
		expect(save.getAttribute('title')).toBe('Unsaved changes');
		expect(within(save).getByText('Unsaved changes')).toBeTruthy();
	});

	it('shows the name a query uses beside the catalog display name', async () => {
		mockWorkbench();
		render(QueryEditor);

		const catalog = screen.getByLabelText('Catalog') as HTMLSelectElement;
		await waitFor(() => expect(catalog.value).toBe(BINDING));
		expect(catalog.selectedOptions[0]?.textContent).toBe('lake (lake_t)');
	});

	it('offers a catalog granted to the workspace without a reload (#975)', async () => {
		mockWorkbench();
		render(QueryEditor);
		const catalog = screen.getByLabelText('Catalog') as HTMLSelectElement;
		await waitFor(() => expect(catalog.value).toBe(BINDING));
		expect(catalog.options).toHaveLength(1);

		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				response(200).json([
					{
						binding_id: BINDING,
						catalog_id: CATALOG,
						catalog_name: 'lake',
						engine_id: ENGINE,
						engine_name: 'trino',
						engine_kind: 'trino',
						engine_catalog_name: 'lake_t',
						mode: 'adopted',
						is_default: true
					},
					{
						binding_id: '00000000-0000-0000-0000-0000000000b2',
						catalog_id: '00000000-0000-0000-0000-0000000000c2',
						catalog_name: 'granted',
						engine_id: ENGINE,
						engine_name: 'trino',
						engine_kind: 'trino',
						engine_catalog_name: 'granted_t',
						mode: 'adopted',
						is_default: false
					}
				])
			)
		);
		catalogAccessStore.changed();
		await waitFor(() => expect(catalog.options).toHaveLength(2));
		// The selection the user had survives the refresh.
		expect(catalog.value).toBe(BINDING);
	});

	it('loads the engines again after a grant, so a new engine target resolves (#975)', async () => {
		mockWorkbench();
		render(QueryEditor);
		const catalog = screen.getByLabelText('Catalog') as HTMLSelectElement;
		await waitFor(() => expect(catalog.value).toBe(BINDING));

		let engineCalls = 0;
		server.use(
			http.get('/engines', ({ response }) => {
				engineCalls += 1;
				return response(200).json([]);
			})
		);
		catalogAccessStore.changed();
		await waitFor(() => expect(engineCalls).toBe(1));
	});

	it('still loads its targets when a refresh that cut a first load in flight fails (#975)', async () => {
		mockWorkbench();
		let calls = 0;
		const lake = {
			binding_id: BINDING,
			catalog_id: CATALOG,
			catalog_name: 'lake',
			engine_id: ENGINE,
			engine_name: 'trino',
			engine_kind: 'trino',
			engine_catalog_name: 'lake_t',
			mode: 'adopted' as const,
			is_default: true
		};
		server.use(
			http.get('/workspaces/{id}/targets', async ({ response }) => {
				calls += 1;
				if (calls === 1) {
					await delay(150); // the first load, still in flight when the refresh starts
					return response(200).json([lake]);
				}
				if (calls === 2)
					return response(404).json({ code: 'not_found', message: 'refresh failed' });
				return response(200).json([lake]);
			})
		);
		render(QueryEditor);
		await waitFor(() => expect(calls).toBe(1));
		catalogAccessStore.changed();
		const catalog = screen.getByLabelText('Catalog') as HTMLSelectElement;
		// The empty editor has a placeholder option; a loaded target is the selected one.
		await waitFor(() => expect(catalog.value).toBe(BINDING), { timeout: 3000 });
		expect(calls).toBe(3);
	});

	it('keeps the newest targets when refreshes answer out of order (#975)', async () => {
		mockWorkbench();
		render(QueryEditor);
		const catalog = screen.getByLabelText('Catalog') as HTMLSelectElement;
		await waitFor(() => expect(catalog.value).toBe(BINDING));

		const target = (binding: string, name: string) => ({
			binding_id: binding,
			catalog_id: CATALOG,
			catalog_name: name,
			engine_id: ENGINE,
			engine_name: 'trino',
			engine_kind: 'trino',
			engine_catalog_name: `${name}_t`,
			mode: 'adopted' as const,
			is_default: binding === BINDING
		});
		const both = [
			target(BINDING, 'lake'),
			target('00000000-0000-0000-0000-0000000000b2', 'granted')
		];
		let calls = 0;
		server.use(
			http.get('/workspaces/{id}/targets', async ({ response }) => {
				calls += 1;
				// The first refresh is slow and stale (before the grant); the second is current.
				if (calls === 1) {
					await delay(150);
					return response(200).json([target(BINDING, 'lake')]);
				}
				return response(200).json(both);
			})
		);
		catalogAccessStore.changed();
		await waitFor(() => expect(calls).toBe(1)); // the slow, stale refresh is in flight
		catalogAccessStore.changed();
		await waitFor(() => expect(catalog.options).toHaveLength(2));
		await delay(300);
		expect(catalog.options).toHaveLength(2);
	});

	it('starts empty and shows the restored draft under the same tab id (#112)', async () => {
		mockWorkbench();
		render(QueryEditor);
		const content = document.querySelector('.cm-content') as HTMLElement;
		expect(content.textContent).toBe('');

		vi.mocked(loadDrafts).mockResolvedValueOnce([
			{
				id: '1',
				name: 'Draft',
				sql: 'SELECT 42',
				savedRef: null,
				bindingId: BINDING,
				schema: 'sales',
				readOnly: false,
				savedSql: '',
				savedBindingId: '',
				savedSchema: ''
			}
		]);
		await editor.hydrate('u1', WS);
		await waitFor(() => expect(content.textContent).toBe('SELECT 42'));
	});

	// #473: the Run button and its tooltip name the shortcut of the platform.
	it('labels Run with the platform shortcut', async () => {
		mockWorkbench();
		render(QueryEditor);
		const run = await screen.findByTestId('run-current');
		expect(run.textContent).toContain(formatKeys('Mod-Enter'));
		expect(run.getAttribute('title')).toContain(formatKeys('Mod-Enter'));
		expect(run.getAttribute('title')).not.toContain('⌘/Ctrl');
	});

	it('runs with the selected target and schema', async () => {
		mockWorkbench();
		type RunBody = { target?: unknown };
		const captured: { body?: RunBody } = {};
		server.use(
			http.post('/workspaces/{id}/executions', async ({ request, response }) => {
				captured.body = (await request.json()) as RunBody;
				return response(202).json({
					id: EXECUTION,
					workspace_id: WS,
					status: 'running',
					sql: 'SELECT 1;',
					started_at: '2026-01-01T00:00:00Z',
					target: {
						engine_id: ENGINE,
						binding_id: BINDING,
						catalog_id: CATALOG,
						engine_kind: 'trino',
						engine_name: 'trino',
						catalog_name: 'lake',
						engine_catalog: 'lake_t',
						schema: 'sales',
						read_only: false
					}
				});
			})
		);
		editor.updateSql(editor.activeId, 'SELECT 1;');
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await runWholeScript();

		await waitFor(() => expect(captured.body).toBeDefined());
		expect(captured.body?.target).toEqual({ binding_id: BINDING, schema: 'sales' });
	});

	// #395: Run is the statement at the cursor (or the selection), Run all the
	// whole script, as ⌘↵ and ⇧⌘↵.
	function captureRuns(sent: string[]) {
		server.use(
			http.post('/workspaces/{id}/executions', async ({ request, response }) => {
				const body = (await request.json()) as { sql: string };
				sent.push(body.sql);
				return response(202).json({
					id: EXECUTION,
					workspace_id: WS,
					status: 'running',
					sql: body.sql,
					started_at: '2026-01-01T00:00:00Z'
				});
			})
		);
	}

	it('runs only the statement at the cursor with Run', async () => {
		mockWorkbench();
		const sent: string[] = [];
		captureRuns(sent);
		editor.updateSql(editor.activeId, 'SELECT 1;\nSELECT 2');
		render(QueryEditor);
		await screen.findByText('trino · trino');

		// The cursor starts at the top: the first statement.
		await fireEvent.click(screen.getByTestId('run-current'));
		// Generous: the click loads sqlingo lazily, and the full suite runs many
		// workers at once (CI and loaded machines), so 1s is too tight.
		await waitFor(() => expect(sent).toEqual(['SELECT 1;']), { timeout: 5000 });
	});

	// CodeRabbit on #396: Run must not fall back to the whole script.
	it('stops and reports when the statement cannot be determined', async () => {
		mockWorkbench();
		const sent: string[] = [];
		captureRuns(sent);
		editor.updateSql(editor.activeId, "SELECT 1;\nSELECT 'unterminated");
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await fireEvent.click(screen.getByTestId('run-current'));
		await screen.findByText('Could not split the script');
		expect(sent).toEqual([]);
	});

	// #1196: Explain acts on the selection or the statement at the cursor, as Run
	// does, and never sends the rest of the script behind the EXPLAIN.
	function captureExplains(explained: string[]) {
		server.use(
			http.post('/dialects/{name}/explain', async ({ request, response }) => {
				const body = (await request.json()) as { sql: string };
				explained.push(body.sql);
				return response(200).json({ supported: true, sql: `EXPLAIN ${body.sql}` });
			})
		);
	}

	function moveSelection(anchor: number, head = anchor) {
		const content = document.querySelector('.cm-content') as HTMLElement;
		const view = EditorView.findFromDOM(content.closest('.cm-editor') as HTMLElement);
		view?.dispatch({ selection: { anchor, head } });
	}

	const TWO_STATEMENTS = 'SELECT * FROM orders;\nDELETE FROM orders;';

	it('explains only the statement at the cursor (#1196)', async () => {
		mockWorkbench();
		const explained: string[] = [];
		const sent: string[] = [];
		captureExplains(explained);
		captureRuns(sent);
		editor.updateSql(editor.activeId, TWO_STATEMENTS);
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await fireEvent.click(screen.getByRole('button', { name: 'Explain' }));
		await waitFor(() => expect(sent).toEqual(['EXPLAIN SELECT * FROM orders;']), {
			timeout: 5000
		});
		expect(explained).toEqual(['SELECT * FROM orders;']);
	});

	it('explains the second statement when the cursor is in it (#1196)', async () => {
		mockWorkbench();
		const explained: string[] = [];
		const sent: string[] = [];
		captureExplains(explained);
		captureRuns(sent);
		editor.updateSql(editor.activeId, TWO_STATEMENTS);
		render(QueryEditor);
		await screen.findByText('trino · trino');

		moveSelection(TWO_STATEMENTS.length - 3);
		await fireEvent.click(screen.getByRole('button', { name: 'Explain' }));
		await waitFor(() => expect(sent).toEqual(['EXPLAIN DELETE FROM orders;']), { timeout: 5000 });
		expect(explained).toEqual(['DELETE FROM orders;']);
	});

	it('explains a selection holding one statement (#1196)', async () => {
		mockWorkbench();
		const explained: string[] = [];
		const sent: string[] = [];
		captureExplains(explained);
		captureRuns(sent);
		editor.updateSql(editor.activeId, TWO_STATEMENTS);
		render(QueryEditor);
		await screen.findByText('trino · trino');

		moveSelection(0, 'SELECT * FROM orders'.length);
		await fireEvent.click(screen.getByRole('button', { name: 'Explain' }));
		await waitFor(() => expect(sent).toEqual(['EXPLAIN SELECT * FROM orders']), {
			timeout: 5000
		});
		expect(explained).toEqual(['SELECT * FROM orders']);
	});

	it('refuses a selection holding more than one statement and sends nothing (#1196)', async () => {
		mockWorkbench();
		const explained: string[] = [];
		const sent: string[] = [];
		captureExplains(explained);
		captureRuns(sent);
		editor.updateSql(editor.activeId, TWO_STATEMENTS);
		render(QueryEditor);
		await screen.findByText('trino · trino');

		moveSelection(0, TWO_STATEMENTS.length);
		await fireEvent.click(screen.getByRole('button', { name: 'Explain' }));
		await screen.findByText(/Explain takes one statement/, undefined, { timeout: 3000 });
		expect(explained).toEqual([]);
		expect(sent).toEqual([]);
	});

	it('stops and reports when the statement to explain cannot be determined (#1196)', async () => {
		mockWorkbench();
		const explained: string[] = [];
		const sent: string[] = [];
		captureExplains(explained);
		captureRuns(sent);
		editor.updateSql(editor.activeId, "SELECT 1;\nSELECT 'unterminated");
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await fireEvent.click(screen.getByRole('button', { name: 'Explain' }));
		await screen.findByText('Could not split the script', undefined, { timeout: 5000 });
		expect(explained).toEqual([]);
		expect(sent).toEqual([]);
	});

	it('runs the whole script with the shortcut, and has no Run all button', async () => {
		mockWorkbench();
		const sent: string[] = [];
		captureRuns(sent);
		editor.updateSql(editor.activeId, 'SELECT 1;\nSELECT 2');
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await runWholeScript();
		await waitFor(() => expect(sent).toEqual(['SELECT 1;\nSELECT 2']));
		expect(screen.queryByTestId('run-all')).toBeNull();
	});

	it('keeps the target on the tab', async () => {
		mockWorkbench();
		render(QueryEditor);
		await screen.findByText('trino · trino');

		const tab = editor.activeTab;
		expect(tab.bindingId).toBe(BINDING);
		expect(tab.schema).toBe('sales');
	});

	function mockSavedQueries() {
		server.use(
			http.get('/workspaces/{id}/spaces', ({ response }) =>
				response(200).json([makeSpace({ id: 'sp1', my_role: 'manager' })])
			),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
		);
	}

	// A second, dirty tab on a saved query, opened in the background.
	function dirtySavedTab() {
		const first = editor.activeId;
		const tab = editor.openSavedQuery(
			makeSavedQuery({ id: 'q1', name: 'Revenue', version: 1, sql: 'SELECT 1', space_id: 'sp1' })
		);
		editor.updateSql(tab.id, 'SELECT 42');
		editor.activate(first);
		return tab.id;
	}

	// The modal is found by its heading: its <dialog> carries no name.
	async function dialogTitled(title: string) {
		const heading = await screen.findByRole('heading', { name: title });
		return heading.closest('dialog') as HTMLElement;
	}

	async function closeWithSave(tabId: string) {
		const idx = editor.tabs.findIndex((tab) => tab.id === tabId);
		await fireEvent.click(screen.getAllByLabelText('Close tab')[idx]);
		const closeDialog = await dialogTitled('Close this tab?');
		await fireEvent.click(within(closeDialog).getByRole('button', { name: 'Save' }));
		return dialogTitled('Save query');
	}

	// #411: Save on the close dialog saves the tab being closed, then closes it.
	it('saves a dirty tab before closing it', async () => {
		mockWorkbench();
		mockSavedQueries();
		const patched: { sql?: string } = {};
		server.use(
			http.patch('/workspaces/{id}/queries/{query_id}', async ({ request, response }) => {
				patched.sql = ((await request.json()) as { sql: string }).sql;
				return response(200).json(
					makeSavedQuery({ id: 'q1', name: 'Revenue', version: 2, sql: 'SELECT 42' })
				);
			})
		);
		const tabId = dirtySavedTab();
		render(QueryEditor);
		await screen.findByText('trino · trino');

		const saveDialog = await closeWithSave(tabId);
		// The tab stays open, and active, until it is saved.
		expect(editor.activeId).toBe(tabId);
		await fireEvent.click(within(saveDialog).getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(editor.tabs.some((tab) => tab.id === tabId)).toBe(false));
		expect(patched.sql).toBe('SELECT 42');
	});

	it('keeps the tab and its SQL when the save is cancelled', async () => {
		mockWorkbench();
		mockSavedQueries();
		const tabId = dirtySavedTab();
		render(QueryEditor);
		await screen.findByText('trino · trino');

		const saveDialog = await closeWithSave(tabId);
		await fireEvent.click(within(saveDialog).getByRole('button', { name: 'Cancel' }));

		await waitFor(() => expect(screen.queryByRole('heading', { name: 'Save query' })).toBeNull());
		const tab = editor.tabs.find((item) => item.id === tabId);
		expect(tab?.sql).toBe('SELECT 42');
		expect(tab?.dirty).toBe(true);
	});

	// #413: a run belongs to its tab.
	it('keeps a run in its own tab', async () => {
		mockWorkbench();
		const sent: string[] = [];
		captureRuns(sent);
		editor.updateSql(editor.activeId, 'SELECT 1');
		const first = editor.activeId;
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await fireEvent.click(screen.getByTestId('run-current'));
		await waitFor(() => expect(sent).toHaveLength(1));
		await waitFor(() =>
			expect((screen.getByTestId('run-current') as HTMLButtonElement).disabled).toBe(true)
		);
		expect(screen.getByTestId('results-area')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'New tab' }));
		// The new tab can run, and shows no run of the other tab.
		await waitFor(() =>
			expect((screen.getByTestId('run-current') as HTMLButtonElement).disabled).toBe(false)
		);
		expect(screen.queryByTestId('results-area')).toBeNull();

		const idx = editor.tabs.findIndex((tab) => tab.id === first);
		await fireEvent.click(screen.getAllByText(editor.tabs[idx].name)[0]);
		await waitFor(() => expect(screen.getByTestId('results-area')).toBeTruthy());
		expect((screen.getByTestId('run-current') as HTMLButtonElement).disabled).toBe(true);
	});

	// CodeRabbit on #440: a tab closed while its run starts gets no stream.
	it('opens no stream for a tab closed while its run starts', async () => {
		mockWorkbench();
		let release = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		const seen = { started: false, tickets: 0 };
		server.use(
			http.post('/workspaces/{id}/executions', async ({ response }) => {
				seen.started = true;
				await gate;
				return response(202).json({
					id: EXECUTION,
					workspace_id: WS,
					status: 'running',
					sql: 'SELECT 1',
					started_at: '2026-01-01T00:00:00Z'
				});
			}),
			http.post('/ws-tickets', ({ response }) => {
				seen.tickets++;
				return response(201).json({ ticket: 'ticket-1', expires_at: '2030-01-01T00:00:00Z' });
			})
		);
		const tab = editor.addTab();
		editor.updateSql(tab.id, 'SELECT 1');
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await fireEvent.click(screen.getByTestId('run-current'));
		await waitFor(() => expect(seen.started).toBe(true));
		const idx = editor.tabs.findIndex((item) => item.id === tab.id);
		await fireEvent.click(screen.getAllByLabelText('Close tab')[idx]);
		const closeDialog = await dialogTitled('Close this tab?');
		await fireEvent.click(within(closeDialog).getByRole('button', { name: 'Discard' }));
		expect(editor.tabs.some((item) => item.id === tab.id)).toBe(false);

		release();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(seen.tickets).toBe(0);
		expect(screen.queryByTestId('results-area')).toBeNull();
	});

	it('inserts a function from the Inspector reference, cursor inside the parentheses (#556, #979)', async () => {
		mockWorkbench();
		server.use(
			http.get('/assistant/status', ({ response }) =>
				response(200).json({ enabled: false, data_sharing: 'metadata_only' })
			),
			http.get('/workspaces/{id}/metadata/functions', ({ response }) =>
				response(200).json([
					{ name: 'date_trunc', kind: 'function', call: true },
					{ name: 'count', kind: 'function', call: true }
				])
			)
		);
		render(QueryEditor);
		render(RightSidebar, { props: { collapsed: false } });
		await screen.findByText('trino · trino');

		// The toolbar no longer has Functions: it lives in the Inspector.
		expect(screen.queryByRole('button', { name: 'Functions' })).toBeNull();
		await fireEvent.click(screen.getByRole('tab', { name: 'SQL reference' }));
		const search = await screen.findByRole('searchbox', { name: 'Search functions' });
		await fireEvent.input(search, { target: { value: 'truncate' } });
		await fireEvent.click(await screen.findByRole('button', { name: /date_trunc/ }));

		const content = document.querySelector('.cm-content') as HTMLElement;
		await waitFor(() => expect(content.textContent).toContain('date_trunc()'));
	});

	it('applies the syntax theme chosen in the profile (#1188)', async () => {
		localStorage.setItem('baleia.workbench.editor-theme', 'dracula');
		mockWorkbench();
		render(QueryEditor);
		await screen.findByText('trino · trino');

		// Dracula's keyword pink only reaches the page when its installed
		// palette is the one the editor applied; the follow-app default (GitHub
		// light) never injects it, so this fails if the saved choice is ignored.
		const styles = [...document.querySelectorAll('style')].map((style) => style.textContent ?? '');
		expect(styles.some((css) => css.includes('#ff79c6'))).toBe(true);
	});

	// #1197: the documented shortcuts also work while the editor has focus.
	describe('shortcuts with the editor focused (#1197)', () => {
		it('leaves Alt-N and Alt-W alone while a modal dialog is open', async () => {
			mockWorkbench();
			render(QueryEditor);
			await screen.findByText('trino · trino');
			const before = editor.tabs.length;
			const dialog = document.createElement('dialog');
			dialog.setAttribute('open', '');
			const button = document.createElement('button');
			dialog.append(button);
			document.body.append(dialog);
			try {
				await fireEvent.keyDown(button, { key: 'n', altKey: true });
				expect(editor.tabs).toHaveLength(before);
				await fireEvent.keyDown(button, { key: 'w', altKey: true });
				expect(editor.tabs).toHaveLength(before);
			} finally {
				dialog.remove();
			}
			await fireEvent.keyDown(document.body, { key: 'n', altKey: true });
			expect(editor.tabs).toHaveLength(before + 1);
		});

		async function focusedEditor() {
			mockWorkbench();
			render(QueryEditor);
			await screen.findByText('trino · trino');
			const content = document.querySelector('.cm-content') as HTMLElement;
			content.focus();
			return content;
		}

		it('opens the command palette with Mod-K', async () => {
			const content = await focusedEditor();
			await fireEvent.keyDown(content, { key: 'k', code: 'KeyK', ctrlKey: true });
			expect(await screen.findByRole('combobox', { name: 'Command palette' })).toBeTruthy();
		});

		it('opens quick open with Mod-P', async () => {
			const content = await focusedEditor();
			await fireEvent.keyDown(content, { key: 'p', code: 'KeyP', ctrlKey: true });
			expect(await screen.findByRole('combobox', { name: 'Quick open' })).toBeTruthy();
		});

		it('saves with Mod-S and saves a copy with Shift-Mod-S', async () => {
			server.use(
				http.get('/workspaces/{id}/spaces', ({ response }) =>
					response(200).json([makeSpace({ id: 'sp1', my_role: 'manager' })])
				),
				http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
				http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
			);
			const content = await focusedEditor();
			await fireEvent.keyDown(content, { key: 's', code: 'KeyS', ctrlKey: true });
			expect(await screen.findByRole('heading', { name: 'Save query' })).toBeTruthy();
		});

		it('opens a new tab with Alt-N and closes it with Alt-W', async () => {
			const content = await focusedEditor();
			const before = editor.tabs.length;

			await fireEvent.keyDown(content, { key: 'n', code: 'KeyN', altKey: true });
			await waitFor(() => expect(editor.tabs.length).toBe(before + 1));

			await fireEvent.keyDown(content, { key: 'w', code: 'KeyW', altKey: true });
			await waitFor(() => expect(editor.tabs.length).toBe(before));
		});

		it('still types a question mark instead of opening the help', async () => {
			const content = await focusedEditor();
			await fireEvent.keyDown(content, { key: '?', code: 'Slash', shiftKey: true });
			expect(screen.queryByRole('dialog', { name: 'Keyboard shortcuts' })).toBeNull();
		});

		it('leaves other text fields their own keys', async () => {
			await focusedEditor();
			const before = editor.tabs.length;
			const field = screen.getAllByRole('textbox').find((el) => !el.closest('.cm-editor'));
			if (field) await fireEvent.keyDown(field, { key: 'n', code: 'KeyN', altKey: true });
			expect(editor.tabs.length).toBe(before);
		});
	});

	// #1202: Format leaves the SQL alone and says why it could not run.
	describe('Format failures (#1202)', () => {
		async function clickFormat(sql: string) {
			mockWorkbench();
			editor.updateSql(editor.activeId, sql);
			toasts.items.length = 0;
			render(QueryEditor);
			await screen.findByText('trino · trino');
			await fireEvent.click(screen.getByRole('button', { name: 'Format' }));
		}

		it('reports invalid SQL and keeps it as typed', async () => {
			await clickFormat('SELECT FROM WHERE (');

			await waitFor(
				() =>
					expect(toasts.items.map((toast) => toast.message)).toContain(
						'Could not format: the SQL has a syntax error. It was left unchanged.'
					),
				{ timeout: 5000 }
			);
			expect(document.querySelector('.cm-content')?.textContent).toBe('SELECT FROM WHERE (');
		});

		it('reports a formatter that failed to load, in other words', async () => {
			vi.mocked(formatSQL).mockRejectedValueOnce(new SqlToolLoadError());
			await clickFormat('select 1');

			await waitFor(() =>
				expect(toasts.items.map((toast) => toast.message)).toContain(
					'Could not load the SQL formatter. Check your connection and try again; the SQL was left unchanged.'
				)
			);
			expect(document.querySelector('.cm-content')?.textContent).toBe('select 1');
		});

		it('still formats valid SQL without a message', async () => {
			await clickFormat('select 1');
			const view = () =>
				EditorView.findFromDOM(document.querySelector('.cm-editor') as HTMLElement)!;

			await waitFor(() => expect(view().state.doc.toString()).toBe('SELECT\n  1'), {
				timeout: 5000
			});
			expect(toasts.items).toHaveLength(0);
		});
	});
});

// #1204: an engine error is underlined where the engine says it is, and the run
// panel offers to jump there.
describe('QueryEditor error position (#1204)', () => {
	const SCRIPT = 'SELECT 1;\nSELECT regionn\nFROM t';

	beforeEach(() => {
		clearEnginesCache();
		clearMetadataCache();
		localStorage.clear();
		editor.resetTabs();
		FakeWebSocket.instances = [];
		vi.stubGlobal('WebSocket', FakeWebSocket);
	});

	function statement(position: number, sql: string, extra: Record<string, unknown> = {}) {
		return {
			id: `s${position}`,
			execution_id: EXECUTION,
			position,
			sql,
			status: 'finished',
			...extra
		};
	}

	// The server's answer to a run that failed at the second statement.
	function failedAt(sql: string, line: number | null, column: number | null) {
		return {
			type: 'snapshot',
			execution_id: EXECUTION,
			seq: 1,
			ts: '2026-01-01T00:00:01Z',
			execution: {
				id: EXECUTION,
				workspace_id: WS,
				status: 'failed',
				sql: SCRIPT,
				read_only: false
			},
			statements: [
				statement(1, 'SELECT 1;'),
				statement(2, sql, {
					status: 'failed',
					error_code: 'not_found',
					error_message: "not_found: line 1:8: Column 'regionn' cannot be resolved",
					...(line === null ? {} : { error_line: line, error_column: column })
				})
			]
		};
	}

	async function runAndFail(event: unknown) {
		mockWorkbench();
		server.use(
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({
					id: EXECUTION,
					workspace_id: WS,
					status: 'running',
					sql: SCRIPT,
					started_at: '2026-01-01T00:00:00Z'
				})
			)
		);
		editor.updateSql(editor.activeId, SCRIPT);
		render(QueryEditor);
		await screen.findByText('trino · trino');
		await runWholeScript();
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1));
		FakeWebSocket.instances[0].push(event);
	}

	const marked = () => document.querySelector('.cm-engine-error');
	const view = () => EditorView.findFromDOM(document.querySelector('.cm-editor') as HTMLElement)!;

	it('underlines the token the engine points at, in a later statement of a script', async () => {
		await runAndFail(failedAt('SELECT regionn\nFROM t', 1, 8));

		await waitFor(() => expect(marked()).not.toBeNull());
		expect(marked()!.textContent).toBe('regionn');
		expect(marked()!.getAttribute('title')).toContain("Column 'regionn' cannot be resolved");
		expect(screen.getByRole('button', { name: 'Go to line 2, column 8' })).toBeTruthy();
	});

	it('moves the cursor to the error from the run panel', async () => {
		await runAndFail(failedAt('SELECT regionn\nFROM t', 1, 8));

		await fireEvent.click(await screen.findByRole('button', { name: 'Go to line 2, column 8' }));

		const { from, to } = view().state.selection.main;
		expect(view().state.doc.sliceString(from, to)).toBe('regionn');
		expect(view().hasFocus).toBe(true);
	});

	it('marks the statement run alone when only the one at the cursor is sent', async () => {
		mockWorkbench();
		server.use(
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({
					id: EXECUTION,
					workspace_id: WS,
					status: 'running',
					sql: 'SELECT regionn\nFROM t',
					started_at: '2026-01-01T00:00:00Z'
				})
			)
		);
		editor.updateSql(editor.activeId, SCRIPT);
		render(QueryEditor);
		await screen.findByText('trino · trino');
		view().dispatch({ selection: { anchor: 14 } });
		await fireEvent.click(screen.getByTestId('run-current'));
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });

		FakeWebSocket.instances[0].push({
			...failedAt('SELECT regionn\nFROM t', 1, 8),
			statements: [
				statement(1, 'SELECT regionn\nFROM t', {
					status: 'failed',
					error_code: 'not_found',
					error_message: 'not_found: m',
					error_line: 1,
					error_column: 8
				})
			]
		});

		await waitFor(() => expect(marked()).not.toBeNull());
		expect(marked()!.textContent).toBe('regionn');
		expect(screen.getByRole('button', { name: 'Go to line 2, column 8' })).toBeTruthy();
	});

	it('marks inside a selection that was run, after the text before it', async () => {
		mockWorkbench();
		server.use(
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({
					id: EXECUTION,
					workspace_id: WS,
					status: 'running',
					sql: 'SELECT regionn\nFROM t',
					started_at: '2026-01-01T00:00:00Z'
				})
			)
		);
		editor.updateSql(editor.activeId, SCRIPT);
		render(QueryEditor);
		await screen.findByText('trino · trino');
		// The selection starts on the second statement and begins with a blank.
		view().dispatch({ selection: { anchor: 9, head: SCRIPT.length } });
		await fireEvent.click(screen.getByTestId('run-current'));
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });

		FakeWebSocket.instances[0].push({
			...failedAt('SELECT regionn\nFROM t', 1, 8),
			statements: [
				statement(1, 'SELECT regionn\nFROM t', {
					status: 'failed',
					error_code: 'not_found',
					error_message: 'not_found: m',
					error_line: 1,
					error_column: 8
				})
			]
		});

		await waitFor(() => expect(marked()).not.toBeNull());
		expect(marked()!.textContent).toBe('regionn');
	});

	it('clears the mark and the jump when the text is edited', async () => {
		await runAndFail(failedAt('SELECT regionn\nFROM t', 1, 8));
		await waitFor(() => expect(marked()).not.toBeNull());

		view().dispatch({ changes: { from: 0, insert: '-- note\n' } });

		await waitFor(() => expect(marked()).toBeNull());
		expect(screen.queryByRole('button', { name: /Go to line/ })).toBeNull();
	});

	it('never shows the mark in another tab, and restores it when its own tab returns', async () => {
		await runAndFail(failedAt('SELECT regionn\nFROM t', 1, 8));
		await waitFor(() => expect(marked()).not.toBeNull());
		const first = editor.activeId;

		await fireEvent.click(screen.getByRole('button', { name: 'New tab' }));
		await waitFor(() => expect(marked()).toBeNull());
		expect(screen.queryByRole('button', { name: /Go to line/ })).toBeNull();

		const idx = editor.tabs.findIndex((tab) => tab.id === first);
		await fireEvent.click(screen.getAllByText(editor.tabs[idx].name)[0]);
		await waitFor(() => expect(marked()).not.toBeNull());
		expect(marked()!.textContent).toBe('regionn');
	});

	it('does not carry the mark to another tab holding the same text', async () => {
		await runAndFail(failedAt('SELECT regionn\nFROM t', 1, 8));
		await waitFor(() => expect(marked()).not.toBeNull());

		await fireEvent.click(screen.getByRole('button', { name: 'New tab' }));
		await waitFor(() => expect(marked()).toBeNull());
		view().dispatch({ changes: { from: 0, insert: SCRIPT } });
		await fireEvent.click(screen.getAllByText(editor.tabs[0].name)[0]);
		await waitFor(() => expect(marked()).not.toBeNull());
		// Both tabs are called "Untitled": the second one in the strip.
		await fireEvent.click(screen.getAllByText(editor.tabs[1].name)[1]);
		await waitFor(() => expect(editor.activeId).toBe(editor.tabs[1].id));

		await waitFor(() => expect(marked()).toBeNull());
	});

	// A rerun sends the tab's text again: when it fails at the same place the error
	// is placed again, not left without a mark.
	it('places the error again when a rerun fails at the same place', async () => {
		const RERUN = '00000000-0000-0000-0000-0000000000e2';
		await runAndFail({
			...failedAt('SELECT regionn\nFROM t', 1, 8),
			statements: [
				...failedAt('SELECT regionn\nFROM t', 1, 8).statements,
				statement(3, 'SELECT 3;', { status: 'skipped' })
			]
		});
		await waitFor(() => expect(marked()).not.toBeNull());
		server.use(
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({
					id: RERUN,
					workspace_id: WS,
					status: 'running',
					sql: SCRIPT,
					started_at: '2026-01-01T00:00:02Z'
				})
			)
		);

		await fireEvent.click(await screen.findByRole('button', { name: 'Re-run from statement 2' }));
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(2));
		await waitFor(() => expect(marked()).toBeNull());

		const failed = failedAt('SELECT regionn\nFROM t', 1, 8);
		FakeWebSocket.instances[1].push({
			...failed,
			execution_id: RERUN,
			execution: { ...failed.execution, id: RERUN },
			statements: failed.statements.map((st) => ({ ...st, execution_id: RERUN }))
		});

		await waitFor(() => expect(marked()).not.toBeNull());
		expect(marked()!.textContent).toBe('regionn');
	});

	// A rerun repeats the statements the run recorded: after a selection that is
	// the selection, and the error is placed against it, not against the whole tab.
	it('places the error again when a rerun of a selection fails at the same place', async () => {
		const RERUN = '00000000-0000-0000-0000-0000000000e3';
		mockWorkbench();
		server.use(
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({
					id: EXECUTION,
					workspace_id: WS,
					status: 'running',
					sql: 'SELECT regionn\nFROM t',
					started_at: '2026-01-01T00:00:00Z'
				})
			)
		);
		editor.updateSql(editor.activeId, SCRIPT);
		render(QueryEditor);
		await screen.findByText('trino · trino');
		view().dispatch({ selection: { anchor: 10, head: SCRIPT.length } });
		await fireEvent.click(screen.getByTestId('run-current'));
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		const failedStatement = statement(1, 'SELECT regionn\nFROM t', {
			status: 'failed',
			error_code: 'not_found',
			error_message: 'not_found: m',
			error_line: 1,
			error_column: 8
		});
		FakeWebSocket.instances[0].push({
			...failedAt('SELECT regionn\nFROM t', 1, 8),
			statements: [failedStatement, statement(2, 'SELECT 3;', { status: 'skipped' })]
		});
		await waitFor(() => expect(marked()).not.toBeNull());
		server.use(
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({
					id: RERUN,
					workspace_id: WS,
					status: 'running',
					sql: SCRIPT,
					started_at: '2026-01-01T00:00:02Z'
				})
			)
		);

		await fireEvent.click(await screen.findByRole('button', { name: 'Re-run from statement 1' }));
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(2));
		await waitFor(() => expect(marked()).toBeNull());
		const failed = failedAt('SELECT regionn\nFROM t', 1, 8);
		FakeWebSocket.instances[1].push({
			...failed,
			execution_id: RERUN,
			execution: { ...failed.execution, id: RERUN },
			statements: [{ ...failedStatement, execution_id: RERUN }]
		});

		await waitFor(() => expect(marked()).not.toBeNull());
		expect(marked()!.textContent).toBe('regionn');
	});

	// Run current reads the text, then splits it: an edit in between must not move
	// the position the engine reports onto other text.
	it('marks nothing when the text changed while the statement was being split', async () => {
		mockWorkbench();
		server.use(
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({
					id: EXECUTION,
					workspace_id: WS,
					status: 'running',
					sql: 'SELECT regionn FROM t',
					started_at: '2026-01-01T00:00:00Z'
				})
			)
		);
		editor.updateSql(editor.activeId, 'SELECT regionn FROM t');
		render(QueryEditor);
		await screen.findByText('trino · trino');
		// The edit lands in the split that Run current is waiting for, not in an
		// earlier one the editor makes on its own.
		const split = vi.mocked(statementSpans).getMockImplementation()!;
		let armed = false;
		vi.mocked(statementSpans).mockImplementation(async (...args) => {
			const spans = await split(...args);
			if (armed) {
				armed = false;
				view().dispatch({ changes: { from: 0, insert: '-- x\n' } });
			}
			return spans;
		});
		armed = true;

		await fireEvent.click(screen.getByTestId('run-current'));
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		const splitsBefore = vi.mocked(statementSpans).mock.calls.length;
		FakeWebSocket.instances[0].push({
			...failedAt('SELECT regionn FROM t', 1, 8),
			statements: [
				statement(1, 'SELECT regionn FROM t', {
					status: 'failed',
					error_code: 'not_found',
					error_message: 'not_found: m',
					error_line: 1,
					error_column: 8
				})
			]
		});

		// Placing the error splits the submitted text; wait for that to finish so
		// "no mark" is the outcome and not a mark that has not arrived yet.
		await waitFor(() =>
			expect(vi.mocked(statementSpans).mock.calls.length).toBeGreaterThan(splitsBefore)
		);
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(marked()).toBeNull();
		expect(screen.queryByRole('button', { name: /Go to line/ })).toBeNull();
		vi.mocked(statementSpans).mockImplementation(split);
	});

	// Baleia can rewrite a statement before it runs: the position then counts in
	// SQL the tab does not hold.
	it('marks nothing when the statement that ran is not the one in the tab', async () => {
		await runAndFail(failedAt('CREATE VIEW v SECURITY INVOKER AS SELECT regionn\nFROM t', 1, 38));

		// The error is still said, and nothing is placed in the text.
		expect(await screen.findByText(/Column 'regionn' cannot be resolved/)).toBeTruthy();
		expect(marked()).toBeNull();
		expect(screen.queryByRole('button', { name: /Go to line/ })).toBeNull();
	});

	it('leaves the error panel as it was when the engine reported no position', async () => {
		await runAndFail(failedAt('SELECT regionn\nFROM t', null, null));

		expect(await screen.findByText(/Column 'regionn' cannot be resolved/)).toBeTruthy();
		expect(marked()).toBeNull();
		expect(screen.queryByRole('button', { name: /Go to line/ })).toBeNull();
	});
});
