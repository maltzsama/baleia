import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { EditorView } from '@codemirror/view';
import { delay, HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { editor } from '#lib/stores/editor.svelte.js';
import { authStore } from '#lib/stores/auth.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { hashText } from '#lib/util/hash.js';
import { catalogAccessStore } from '#lib/stores/catalogAccess.svelte.js';
import { loadDrafts } from '#lib/workbench/drafts.js';
import { editorTheme } from '#lib/workbench/editorTheme.svelte.js';
import { clearEnginesCache } from '#lib/engines/client.js';
import { clearMetadataCache } from '#lib/metadata/client.js';
import { http, server } from '../../test/server';
import {
	makeMe,
	makeSavedQuery,
	makeSpace,
	makeTableDetail,
	makeWorkspace
} from '../../test/factories';
import { formatKeys } from '#lib/util/keys.js';
import { toasts } from '#lib/ui/toasts.svelte.js';
import { formatSQL, SqlToolLoadError, statementSpans } from '#lib/workbench/sqlingo.js';
import { assistantUi } from '#lib/assistant/ui.svelte.js';
import QueryEditor from './QueryEditor.svelte';
import RightSidebar from './RightSidebar.svelte';

vi.mock('#lib/workbench/sqlingo.js', async (importOriginal) => {
	const actual = await importOriginal<typeof import('#lib/workbench/sqlingo.js')>();
	return {
		...actual,
		formatSQL: vi.fn(actual.formatSQL),
		statementSpans: vi.fn(actual.statementSpans)
	};
});

vi.mock('#lib/workbench/drafts.js', async (importOriginal) => ({
	...(await importOriginal<typeof import('#lib/workbench/drafts.js')>()),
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
		http.get('/workspaces/{id}/withheld-catalogs', ({ response }) => response(200).json([])),
		http.get('/engines', ({ response }) => response(200).json([])),
		http.get('/workspaces/{id}/engines', ({ response }) =>
			response(200).json([
				{
					id: ENGINE,
					name: 'trino',
					kind: 'trino',
					identity_mode: 'connection',
					version: '483',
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

	it('gives a member who cannot list engines the schema picker and the dialect (#1484)', async () => {
		mockWorkbench(); // GET /engines answers []
		const dialects: string[] = [];
		server.use(
			http.get('/dialects/{name}', ({ params, response }) => {
				dialects.push(params.name as string);
				return response(200).json({
					name: 'trino',
					formatter_language: 'trino',
					codemirror_base: 'StandardSQL'
				});
			})
		);
		render(QueryEditor);

		const schema = (await screen.findByLabelText('Schema')) as HTMLSelectElement;
		await waitFor(() => expect(schema.value).toBe('sales'));
		await waitFor(() => expect(dialects).toEqual(['trino']));
	});

	it('keeps the engines of the selected workspace when the one before answers late (#1484)', async () => {
		mockWorkbench();
		const other = '00000000-0000-0000-0000-000000000002';
		const asked: string[] = [];
		server.use(
			http.get('/workspaces/{id}/engines', async ({ params, response }) => {
				asked.push(params.id as string);
				const late = params.id === WS;
				if (late) await delay(200);
				return response(200).json([
					{
						id: ENGINE,
						name: 'trino',
						kind: 'trino',
						identity_mode: 'connection',
						version: late ? 'before' : 'selected'
					}
				]);
			})
		);
		render(QueryEditor);
		await waitFor(() => expect(asked).toContain(WS));

		workspaceStore.select(makeWorkspace({ id: other }));
		expect(await screen.findByText('selected')).toBeTruthy();
		await delay(300);
		expect(screen.getByText('selected')).toBeTruthy();
		expect(screen.queryByText('before')).toBeNull();
		expect(asked).toContain(other);
		workspaceStore.select(makeWorkspace({ id: WS }));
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

	it('opens an insert in a new tab on a view-only tab, once, and drops one written for another binding (#1331)', async () => {
		mockWorkbench();
		render(QueryEditor);
		await waitFor(() => expect(editor.referenceScope).not.toBeNull());
		const source = editor.activeTab;
		source.readOnly = true;
		const before = editor.tabs.length;

		editor.insert('SELECT 1', undefined, {
			tabId: source.id,
			orNewTab: true,
			bindingId: 'another-binding'
		});
		await waitFor(() => expect(editor.pendingInsert).toBeNull());
		expect(editor.tabs.length).toBe(before);

		editor.insert('SELECT 2', undefined, {
			tabId: source.id,
			orNewTab: true,
			bindingId: source.bindingId
		});
		await waitFor(() => expect(editor.tabs.length).toBe(before + 1));
		// Consumed, so a remount cannot replay it.
		expect(editor.pendingInsert).toBeNull();
		expect(editor.activeTab.sql).toBe('SELECT 2');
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
			// "Save as view" sits after Save and is its own action (#1214).
			screen.getByRole('button', { name: new RegExp(`^${name}(?! as view)`) })
		);
		// Document order is the toolbar order: execution, editing, persistence.
		for (let i = 1; i < names.length; i++) {
			expect(
				names[i - 1].compareDocumentPosition(names[i]) & Node.DOCUMENT_POSITION_FOLLOWING
			).toBeTruthy();
		}
		const view = screen.getByRole('button', { name: 'Save as view' });
		expect(names[4].compareDocumentPosition(view) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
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
			http.get('/workspaces/{id}/engines', ({ response }) => {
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

	// #1214: Save as view takes the statement at the cursor, shows the SQL first
	// and runs nothing until the person confirms.
	it('saves the statement at the cursor as a view, running nothing before the review (#1214)', async () => {
		mockWorkbench();
		const sent: string[] = [];
		const generated: { sql: string; name: string }[] = [];
		captureRuns(sent);
		server.use(
			http.post('/dialects/{name}/create-view', async ({ request, response }) => {
				const body = (await request.json()) as { sql: string; name: string };
				generated.push({ sql: body.sql, name: body.name });
				return response(200).json({
					supported: true,
					sql: `CREATE VIEW "v" AS\n${body.sql}`,
					object: '"v"'
				});
			})
		);
		editor.updateSql(editor.activeId, TWO_STATEMENTS);
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await fireEvent.click(screen.getByRole('button', { name: 'Save as view' }));
		await fireEvent.input(await screen.findByLabelText(/View name/), { target: { value: 'v' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Review SQL' }));
		await screen.findByLabelText('SQL that will run');
		expect(generated).toEqual([{ sql: 'SELECT * FROM orders;', name: 'v' }]);
		expect(sent).toEqual([]);
		await fireEvent.click(screen.getByRole('button', { name: 'Create view' }));
		await waitFor(() => expect(sent).toEqual(['CREATE VIEW "v" AS\nSELECT * FROM orders;']), {
			timeout: 5000
		});
	});

	it('offers Save as view when the engines cannot be read, by the target kind (#1214)', async () => {
		mockWorkbench();
		server.use(
			http.get(
				'/workspaces/{id}/engines',
				() => HttpResponse.json({ code: 'forbidden', message: 'no' }, { status: 403 }) as never
			)
		);
		const asked: string[] = [];
		server.use(
			http.post('/dialects/{name}/create-view', async ({ params, response }) => {
				asked.push(params.name as string);
				return response(200).json({
					supported: true,
					sql: 'CREATE VIEW "v" AS\nSELECT 1',
					object: '"v"'
				});
			})
		);
		editor.updateSql(editor.activeId, 'SELECT 1');
		render(QueryEditor);
		const button = await screen.findByRole('button', { name: 'Save as view' });
		await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
		await fireEvent.click(button);
		await fireEvent.input(await screen.findByLabelText(/View name/), { target: { value: 'v' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Review SQL' }));
		await screen.findByLabelText('SQL that will run');
		expect(asked).toEqual(['trino']);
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
		editorTheme.load();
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

	// #1271: the failed run offered to the assistant is a run that happened.
	it('offers the failed execution to the assistant, but not one that never started', async () => {
		await runAndFail(failedAt('SELECT regionn\nFROM t', 1, 8));
		await waitFor(() =>
			expect(assistantUi.offers.some((o) => o.kind === 'execution' && o.id === EXECUTION)).toBe(
				true
			)
		);

		server.use(
			http.post('/workspaces/{id}/executions', () =>
				HttpResponse.json({ code: 'internal_error', message: 'x' }, { status: 500 })
			)
		);
		await runWholeScript();
		await waitFor(() => expect(assistantUi.offers.some((o) => o.kind === 'execution')).toBe(false));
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
		await fireEvent.click(screen.getByText(editor.tabs[0].name));
		await waitFor(() => expect(marked()).not.toBeNull());
		await fireEvent.click(screen.getByText(editor.tabs[1].name));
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

describe('QueryEditor restored runs and tab strip (#1205, #1206)', () => {
	const RUN_A = '00000000-0000-0000-0000-0000000000a1';
	const RUN_B = '00000000-0000-0000-0000-0000000000a2';

	beforeEach(() => {
		clearEnginesCache();
		clearMetadataCache();
		localStorage.clear();
		editor.resetTabs();
		FakeWebSocket.instances = [];
		vi.stubGlobal('WebSocket', FakeWebSocket);
		vi.mocked(loadDrafts).mockReset();
		vi.mocked(loadDrafts).mockResolvedValue([]);
		authStore.set(makeMe());
	});

	function draft(id: string, over: Record<string, unknown> = {}) {
		return {
			id,
			name: `Tab ${id}`,
			sql: `SELECT ${id}`,
			savedRef: null,
			bindingId: BINDING,
			schema: 'sales',
			readOnly: false,
			savedSql: `SELECT ${id}`,
			savedBindingId: BINDING,
			savedSchema: 'sales',
			...over
		};
	}

	type Status = 'queued' | 'running' | 'finished' | 'failed' | 'cancelled';

	function execution(id: string, status: Status) {
		return {
			id,
			workspace_id: WS,
			status,
			sql: 'SELECT 1',
			created_at: '2026-01-01T00:00:00Z',
			started_at: '2026-01-01T00:00:00Z'
		};
	}

	// What the run reports when the page connects: one snapshot, then it closes.
	function snapshot(id: string, status: string, rows = 3) {
		return {
			type: 'snapshot',
			execution_id: id,
			seq: 1,
			ts: '2026-01-01T00:00:01Z',
			execution: { id, workspace_id: WS, status, sql: 'SELECT 1', read_only: false },
			statements: [
				{
					id: `s-${id}`,
					execution_id: id,
					position: 1,
					sql: 'SELECT 1',
					status: status === 'finished' ? 'finished' : 'running',
					rows_returned: status === 'finished' ? rows : null,
					result_count: status === 'finished' ? 1 : 0
				}
			]
		};
	}

	// Serves the executions a restored draft points at, and counts every submission.
	function serve(runs: Record<string, Status | number>) {
		const submitted: unknown[] = [];
		const asked: string[] = [];
		mockWorkbench();
		server.use(
			http.post('/workspaces/{id}/executions', async ({ request, response }) => {
				submitted.push(await request.json());
				return response(202).json({ ...execution(RUN_A, 'running'), sql: 'SELECT 1' });
			}),
			http.get('/workspaces/{id}/executions/{execution_id}', ({ params, response }) => {
				asked.push(String(params.execution_id));
				const outcome = runs[String(params.execution_id)];
				if (typeof outcome === 'number')
					return HttpResponse.json({ code: 'not_found', message: 'nope' }, { status: outcome });
				return response(200).json(execution(String(params.execution_id), outcome ?? 'finished'));
			}),
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([])
			)
		);
		return { submitted, asked };
	}

	const tabNamed = (name: RegExp | string) => screen.getByRole('tab', { name });

	it('shows a finished run again after a reload, and never runs the query again', async () => {
		const { submitted, asked } = serve({ [RUN_A]: 'finished' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { executionId: RUN_A, runSqlHash: hashText('SELECT 1') })
		]);
		render(QueryEditor);

		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		expect(FakeWebSocket.instances[0].url).toContain(RUN_A);
		FakeWebSocket.instances[0].push(snapshot(RUN_A, 'finished', 3));

		expect(await screen.findByText('3 rows')).toBeTruthy();
		expect(asked).toEqual([RUN_A]);
		expect(submitted).toHaveLength(0);
	});

	// #1271: leaving the workbench closes the streams; coming back reconnects the
	// runs that are still going even though the drafts are not read again.
	it('reconnects a running run when the workbench mounts again in the same session', async () => {
		serve({ [RUN_A]: 'running' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { executionId: RUN_A, runSqlHash: hashText('SELECT 1') })
		]);
		const first = render(QueryEditor);
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		first.unmount();

		render(QueryEditor);
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(2), { timeout: 5000 });
		expect(FakeWebSocket.instances[1].url).toContain(RUN_A);
	});

	it('keeps an Explain run as an Explain after a reload', async () => {
		serve({ [RUN_A]: 'finished' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { executionId: RUN_A, explain: true, runSqlHash: hashText('SELECT 1') })
		]);
		render(QueryEditor);

		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		expect(editor.activeTab.explain).toBe(true);
		expect(editor.activeTab.executionId).toBe(RUN_A);
	});

	it('reconnects to a run that is still going, also in a tab that is not shown', async () => {
		const { submitted } = serve({ [RUN_A]: 'running', [RUN_B]: 'finished' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1'),
			draft('2', { executionId: RUN_A, runSqlHash: hashText('SELECT 2') }),
			draft('3', { executionId: RUN_B, runSqlHash: hashText('SELECT 3') })
		]);
		render(QueryEditor);

		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		expect(FakeWebSocket.instances[0].url).toContain(RUN_A);
		// The strip says it without opening the tab, and the finished tab has no socket yet.
		await waitFor(() => expect(tabNamed('Tab 2, running')).toBeTruthy());
		expect(FakeWebSocket.instances).toHaveLength(1);

		// Showing the finished tab loads its run.
		await fireEvent.click(screen.getByText('Tab 3'));
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(2));
		expect(FakeWebSocket.instances[1].url).toContain(RUN_B);
		expect(submitted).toHaveLength(0);
	});

	it('keeps the status of a tab that is not shown up to date while its run goes on', async () => {
		serve({ [RUN_A]: 'queued' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1'),
			draft('2', { executionId: RUN_A, runSqlHash: hashText('SELECT 2') })
		]);
		render(QueryEditor);
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		await waitFor(() => expect(tabNamed('Tab 2, queued')).toBeTruthy());

		FakeWebSocket.instances[0].push(snapshot(RUN_A, 'running'));
		await waitFor(() => expect(tabNamed('Tab 2, running')).toBeTruthy());

		FakeWebSocket.instances[0].push({
			type: 'execution_status',
			execution_id: RUN_A,
			seq: 2,
			ts: '2026-01-01T00:00:02Z',
			status: 'failed'
		});
		await waitFor(() => expect(tabNamed('Tab 2, failed')).toBeTruthy());
		expect(editor.activeId).toBe('1');
	});

	it('reads a request that never got an answer as a run that could not be read', async () => {
		serve({});
		server.use(http.get('/workspaces/{id}/executions/{execution_id}', () => HttpResponse.error()));
		vi.mocked(loadDrafts).mockResolvedValue([draft('1', { executionId: RUN_A })]);
		render(QueryEditor);

		expect(await screen.findByText('Could not load the last run of this tab')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy();
		expect(editor.activeTab.runLost).toBe('unavailable');
	});

	it('opens no stream when the editor was closed while the run was being read', async () => {
		const { submitted } = serve({});
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		let asked = false;
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', async ({ params, response }) => {
				asked = true;
				await gate;
				return response(200).json(execution(String(params.execution_id), 'running'));
			})
		);
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { executionId: RUN_A, runSqlHash: hashText('SELECT 1') })
		]);
		const view = render(QueryEditor);
		await waitFor(() => expect(asked).toBe(true), { timeout: 5000 });

		view.unmount();
		release();
		await new Promise((resolve) => setTimeout(resolve, 100));

		expect(FakeWebSocket.instances).toHaveLength(0);
		expect(submitted).toHaveLength(0);
	});

	it('keeps the hash of the SQL a rerun repeats, so results of older SQL stay marked as such', async () => {
		serve({ [RUN_A]: 'failed' });
		server.use(
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({ ...execution(RUN_B, 'running'), sql: 'SELECT 1' })
			)
		);
		const ranFrom = hashText('SELECT 1');
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { sql: 'SELECT 1 -- edited', executionId: RUN_A, runSqlHash: ranFrom })
		]);
		render(QueryEditor);
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		FakeWebSocket.instances[0].push({
			...snapshot(RUN_A, 'failed'),
			statements: [
				{
					id: 's-a',
					execution_id: RUN_A,
					position: 1,
					sql: 'SELECT 1',
					status: 'failed',
					error_code: 'not_found',
					error_message: 'not_found: nope'
				},
				{ id: 's-b', execution_id: RUN_A, position: 2, sql: 'SELECT 2', status: 'skipped' }
			]
		});

		await fireEvent.click(await screen.findByRole('button', { name: 'Re-run from statement 1' }));
		await waitFor(() => expect(editor.activeTab.executionId).toBe(RUN_B));

		// The server repeats the recorded statements, not the edited text.
		expect(editor.activeTab.runSqlHash).toBe(ranFrom);
		expect(
			await screen.findByText('These results are from an earlier version of this SQL.')
		).toBeTruthy();
	});

	it('offers the link of a restored run, with the workspace and the run in it', async () => {
		const writeText = vi.fn(async () => {});
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		serve({ [RUN_A]: 'finished' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { executionId: RUN_A, runSqlHash: hashText('SELECT 1') })
		]);
		render(QueryEditor);
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		FakeWebSocket.instances[0].push(snapshot(RUN_A, 'finished'));

		await fireEvent.click(await screen.findByRole('button', { name: 'Copy execution link' }));

		expect(writeText).toHaveBeenCalledWith(
			`${window.location.origin}/history?ws=${WS}&execution=${RUN_A}`
		);
	});

	it('says so when the run is gone, when access was lost, and offers a retry when it could not be read', async () => {
		serve({ [RUN_A]: 404, [RUN_B]: 403 });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { executionId: RUN_A }),
			draft('2', { executionId: RUN_B })
		]);
		render(QueryEditor);

		expect(await screen.findByText('The last run of this tab is no longer available')).toBeTruthy();
		expect(FakeWebSocket.instances).toHaveLength(0);
		await fireEvent.click(screen.getByText('Tab 2'));
		expect(
			await screen.findByText('You no longer have access to the last run of this tab')
		).toBeTruthy();

		// Dismissing forgets the pointer, so a later reload does not look for it.
		await fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
		await waitFor(() => expect(editor.activeTab.executionId).toBe(''));
		expect(screen.queryByText('You no longer have access to the last run of this tab')).toBeNull();
	});

	it('offers a retry when the last run could not be read, without running anything', async () => {
		let attempts = 0;
		const { submitted } = serve({});
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', ({ params, response }) => {
				attempts++;
				if (attempts === 1)
					return HttpResponse.json({ code: 'service_unavailable', message: 'x' }, { status: 503 });
				return response(200).json(execution(String(params.execution_id), 'finished'));
			})
		);
		vi.mocked(loadDrafts).mockResolvedValue([draft('1', { executionId: RUN_A })]);
		render(QueryEditor);

		expect(await screen.findByText('Could not load the last run of this tab')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));

		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		expect(submitted).toHaveLength(0);
	});

	it('says that the results are from an earlier version when the SQL changed since the run', async () => {
		serve({ [RUN_A]: 'finished' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', {
				sql: 'SELECT 1 -- edited',
				executionId: RUN_A,
				runSqlHash: hashText('SELECT 1')
			})
		]);
		render(QueryEditor);

		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		FakeWebSocket.instances[0].push(snapshot(RUN_A, 'finished'));
		expect(
			await screen.findByText('These results are from an earlier version of this SQL.')
		).toBeTruthy();
	});

	it('does not say it when the SQL is the one that ran, and says it as soon as it is edited', async () => {
		serve({ [RUN_A]: 'finished' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { sql: 'SELECT 1', executionId: RUN_A, runSqlHash: hashText('SELECT 1') })
		]);
		render(QueryEditor);

		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		FakeWebSocket.instances[0].push(snapshot(RUN_A, 'finished'));
		await screen.findByText('3 rows');
		expect(screen.queryByText('These results are from an earlier version of this SQL.')).toBeNull();

		const view = EditorView.findFromDOM(document.querySelector('.cm-editor') as HTMLElement)!;
		view.dispatch({ changes: { from: view.state.doc.length, insert: ' ' } });
		expect(
			await screen.findByText('These results are from an earlier version of this SQL.')
		).toBeTruthy();
	});

	// ── The tab strip ────────────────────────────────────────────────────
	it('is a tab list whose tabs are named by their run and their unsaved edits', async () => {
		serve({ [RUN_A]: 'running', [RUN_B]: 'failed' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { savedSql: 'SELECT 0' }),
			draft('2', { executionId: RUN_A, runSqlHash: hashText('SELECT 2') }),
			draft('3', { executionId: RUN_B, runSqlHash: hashText('SELECT 3') })
		]);
		render(QueryEditor);

		expect(await screen.findByRole('tablist', { name: 'Workbench tabs' })).toBeTruthy();
		expect(screen.getAllByRole('tab')).toHaveLength(3);
		expect(tabNamed('Tab 1, unsaved changes').getAttribute('aria-selected')).toBe('true');
		await waitFor(() => expect(tabNamed('Tab 2, running')).toBeTruthy());
		await fireEvent.click(screen.getByText('Tab 3'));
		await waitFor(() => expect(tabNamed('Tab 3, failed')).toBeTruthy());
		// Let the run of the tab just shown finish loading before the test ends.
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(2), { timeout: 5000 });
	});

	it('gives new tabs names that tell them apart', async () => {
		mockWorkbench();
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await fireEvent.click(screen.getByRole('button', { name: 'New tab' }));
		await fireEvent.click(screen.getByRole('button', { name: 'New tab' }));

		expect(editor.tabs.map((tab) => tab.name)).toEqual(['Untitled 1', 'Untitled 2', 'Untitled 3']);
	});

	it('renames a tab from the keyboard and keeps the name in the draft', async () => {
		mockWorkbench();
		render(QueryEditor);
		await screen.findByText('trino · trino');

		await fireEvent.keyDown(tabNamed('Untitled 1'), { key: 'F2' });
		const field = (await screen.findByLabelText('Tab name')) as HTMLInputElement;
		await fireEvent.input(field, { target: { value: '  Revenue  ' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Rename' }));

		await waitFor(() => expect(editor.tabs[0].name).toBe('Revenue'));
		expect(tabNamed('Revenue')).toBeTruthy();
	});

	it('refuses an empty name and says that a saved query keeps its own name', async () => {
		mockWorkbench();
		render(QueryEditor);
		await screen.findByText('trino · trino');
		editor.markSaved(
			editor.activeId,
			makeSavedQuery({ id: 'q1', name: 'Revenue', slug: 'revenue' })
		);

		await fireEvent.doubleClick(await screen.findByRole('tab', { name: 'Revenue' }));
		expect(
			await screen.findByText(/Only this tab is renamed\. The saved query keeps its name/)
		).toBeTruthy();
		await fireEvent.input(screen.getByLabelText('Tab name'), { target: { value: '   ' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Rename' }));

		expect(await screen.findByText('Enter a name for the tab.')).toBeTruthy();
		expect(editor.tabs[0].name).toBe('Revenue');
	});

	it('moves a tab from the keyboard and leaves its SQL and run with it', async () => {
		serve({ [RUN_A]: 'finished' });
		vi.mocked(loadDrafts).mockResolvedValue([
			draft('1', { executionId: RUN_A, runSqlHash: hashText('SELECT 1') }),
			draft('2')
		]);
		render(QueryEditor);
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		FakeWebSocket.instances[0].push(snapshot(RUN_A, 'finished'));
		await screen.findByText('3 rows');

		await fireEvent.keyDown(tabNamed('Tab 1, finished'), {
			key: 'ArrowRight',
			ctrlKey: true,
			shiftKey: true
		});

		await waitFor(() => expect(editor.tabs.map((tab) => tab.id)).toEqual(['2', '1']));
		expect(editor.activeId).toBe('1');
		expect(editor.tabs[1].executionId).toBe(RUN_A);
		expect(editor.tabs[1].sql).toBe('SELECT 1');
		expect(editor.tabs[0].executionId).toBe('');
		expect(screen.getByText('3 rows')).toBeTruthy();
		const content = document.querySelector('.cm-content') as HTMLElement;
		expect(content.textContent).toBe('SELECT 1');
	});

	it('moves a tab by dragging it onto another', async () => {
		mockWorkbench();
		vi.mocked(loadDrafts).mockResolvedValue([draft('1'), draft('2'), draft('3')]);
		render(QueryEditor);
		await screen.findByText('Tab 3');

		const strip = (name: string) => screen.getByText(name).closest('[draggable="true"]')!;
		const dataTransfer = { setData: vi.fn(), getData: vi.fn(), dropEffect: '' };
		await fireEvent.dragStart(strip('Tab 3'), { dataTransfer });
		await fireEvent.dragOver(strip('Tab 1'), { dataTransfer });
		await fireEvent.drop(strip('Tab 1'), { dataTransfer });

		await waitFor(() => expect(editor.tabs.map((tab) => tab.id)).toEqual(['3', '1', '2']));
	});

	it('moves between tabs with the arrow keys and Home and End', async () => {
		mockWorkbench();
		vi.mocked(loadDrafts).mockResolvedValue([draft('1'), draft('2'), draft('3')]);
		render(QueryEditor);
		await screen.findByText('Tab 3');

		await fireEvent.keyDown(tabNamed('Tab 1'), { key: 'ArrowRight' });
		await waitFor(() => expect(editor.activeId).toBe('2'));
		await fireEvent.keyDown(tabNamed('Tab 2'), { key: 'End' });
		await waitFor(() => expect(editor.activeId).toBe('3'));
		await fireEvent.keyDown(tabNamed('Tab 3'), { key: 'ArrowRight' });
		await waitFor(() => expect(editor.activeId).toBe('1'));
		await fireEvent.keyDown(tabNamed('Tab 1'), { key: 'ArrowLeft' });
		await waitFor(() => expect(editor.activeId).toBe('3'));
	});
});

describe('QueryEditor on an SQE binding (#1451)', () => {
	const OTHER = '00000000-0000-0000-0000-0000000000b2';

	beforeEach(() => {
		workspaceStore.select(
			makeWorkspace({ id: WS, default_binding_id: BINDING, default_schema: 'sales' })
		);
		clearEnginesCache();
		clearMetadataCache();
		localStorage.clear();
		editor.resetTabs();
		FakeWebSocket.instances = [];
		vi.stubGlobal('WebSocket', FakeWebSocket);
		vi.mocked(loadDrafts).mockReset();
		vi.mocked(loadDrafts).mockResolvedValue([]);
		authStore.set(makeMe());
	});

	function target(binding: string, catalog: string) {
		return {
			binding_id: binding,
			catalog_id: CATALOG,
			catalog_name: catalog,
			engine_id: ENGINE,
			engine_name: 'query',
			engine_kind: 'sqe',
			engine_catalog_name: catalog,
			mode: 'adopted' as const,
			is_default: binding === BINDING
		};
	}

	function execution(status: 'running' | 'finished' | 'cancelled') {
		return {
			id: EXECUTION,
			workspace_id: WS,
			status,
			sql: 'USE other.ops',
			created_at: '2026-01-01T00:00:00Z',
			target: { binding_id: BINDING, engine_kind: 'sqe', engine_catalog: 'lake', schema: 'sales' }
		};
	}

	/** An SQE engine whose runs end where `end` says. */
	function serve(end = { engine_catalog: 'other', schema: 'ops', binding_id: OTHER }) {
		const seen = { targets: [] as unknown[], reads: 0, cancels: 0 };
		mockWorkbench();
		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				response(200).json([target(BINDING, 'lake'), target(OTHER, 'other')])
			),
			http.get('/workspaces/{id}/engines', ({ response }) =>
				response(200).json([
					{
						id: ENGINE,
						name: 'query',
						kind: 'sqe',
						identity_mode: 'per_user',
						dialect: { name: 'sqe', formatter_language: 'sql', codemirror_base: 'DuckDB' },
						capabilities: {
							dialect: 'sqe',
							identity_modes: ['per_user'],
							read_only: 'enforced',
							supports_cancel: true,
							cancel_scope: 'in_process',
							transactions: false,
							multiple_result_sets: false,
							multiple_catalogs: true,
							namespace_depth: 1,
							session_schema: true,
							supports_explain: true,
							supports_time_travel: false,
							supports_catalog_ddl: false,
							monitoring: false,
							iceberg_maintenance: false,
							arrow_native: true,
							max_identifier_length: 0,
							identifier_case: 'preserve'
						}
					}
				])
			),
			http.post('/workspaces/{id}/executions', async ({ request, response }) => {
				seen.targets.push(((await request.json()) as { target: unknown }).target);
				return response(202).json(execution('running'));
			}),
			http.post('/workspaces/{id}/executions/{execution_id}/cancel', ({ response }) => {
				seen.cancels++;
				return response(200).json(execution('cancelled'));
			}),
			http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) => {
				seen.reads++;
				return response(200).json({ ...execution('finished'), session_end: end });
			})
		);
		return seen;
	}

	async function start() {
		editor.updateSql(editor.activeId, 'USE other.ops');
		render(QueryEditor);
		await screen.findByText('query · sqe');
		await waitFor(() => expect(editor.activeTab.bindingId).toBe(BINDING));
	}

	async function run() {
		const opened = FakeWebSocket.instances.length;
		await runWholeScript();
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(opened + 1));
	}

	function end(status: 'finished' | 'cancelled') {
		FakeWebSocket.instances.at(-1)!.push({
			type: 'execution_status',
			execution_id: EXECUTION,
			seq: 2,
			ts: '2026-01-01T00:00:01Z',
			status
		});
	}

	const select = (label: string) => (screen.getByLabelText(label) as HTMLSelectElement).value;
	const announced = () => screen.getByTestId('target-moved').textContent;

	it('moves the tab to where USE left the run, says so, and runs there next', async () => {
		const seen = serve();
		await start();
		await run();
		expect(seen.targets).toEqual([{ binding_id: BINDING, schema: 'sales' }]);

		end('finished');

		await waitFor(() => expect(select('Catalog')).toBe(OTHER));
		// The schema is not among the listed ones, and still shows.
		expect(select('Schema')).toBe('ops');
		expect(announced()).toBe(`Tab ${editor.activeTab.name} now runs on catalog other, schema ops.`);
		expect(editor.activeTab.dirty).toBe(true);

		await run();
		expect(seen.targets[1]).toEqual({ binding_id: OTHER, schema: 'ops' });
		expect(announced()).toBe('');
	});

	it('cancels a run and takes where its statements had left it', async () => {
		const seen = serve();
		await start();
		await run();

		// The toolbar's and the run panel's.
		await fireEvent.click((await screen.findAllByRole('button', { name: 'Cancel' }))[0]);
		await waitFor(() => expect(seen.cancels).toBe(1));
		end('cancelled');

		await waitFor(() => expect(editor.activeTab.bindingId).toBe(OTHER));
		expect(editor.activeTab.schema).toBe('ops');
		await waitFor(() => expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull());
	});

	it('holds the next run until the tab knows where the last one ended', async () => {
		const seen = serve();
		let release = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', async ({ response }) => {
				await gate;
				return response(200).json({
					...execution('finished'),
					session_end: { engine_catalog: 'other', schema: '', binding_id: OTHER }
				});
			})
		);
		await start();
		await run();
		end('finished');

		await runWholeScript();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(seen.targets).toHaveLength(1);

		release();
		await waitFor(() => expect(seen.targets[1]).toEqual({ binding_id: OTHER }));
	});

	it('asks nothing more after a run that has no USE', async () => {
		const seen = serve();
		server.use(
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({ ...execution('running'), sql: 'SELECT user_id FROM users' })
			)
		);
		await start();
		await run();
		end('finished');

		await waitFor(() => expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull());
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(seen.reads).toBe(0);
	});

	it('leaves a tab whose target was changed while it ran', async () => {
		const seen = serve();
		await start();
		await run();
		await fireEvent.change(screen.getByLabelText('Schema'), { target: { value: '' } });

		end('finished');

		await waitFor(() => expect(seen.reads).toBe(1));
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect([editor.activeTab.bindingId, editor.activeTab.schema]).toEqual([BINDING, '']);
		expect(announced()).toBe('');
	});

	it('leaves a tab whose target was changed and put back while it ran', async () => {
		const seen = serve();
		await start();
		await run();
		await fireEvent.change(screen.getByLabelText('Schema'), { target: { value: '' } });
		await fireEvent.change(screen.getByLabelText('Schema'), { target: { value: 'sales' } });

		end('finished');

		await waitFor(() => expect(seen.reads).toBe(1));
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect([editor.activeTab.bindingId, editor.activeTab.schema]).toEqual([BINDING, 'sales']);
	});

	it('follows a rerun from a tab that an earlier run had moved', async () => {
		serve();
		await start();
		await run();
		FakeWebSocket.instances.at(-1)!.push({
			type: 'snapshot',
			execution_id: EXECUTION,
			seq: 2,
			ts: '2026-01-01T00:00:01Z',
			execution: { ...execution('finished'), status: 'failed' },
			statements: [
				{
					id: 's-1',
					execution_id: EXECUTION,
					position: 1,
					sql: 'USE other.gone',
					status: 'failed',
					error_code: 'not_found',
					error_message: 'not_found: nope'
				},
				{
					id: 's-2',
					execution_id: EXECUTION,
					position: 2,
					sql: 'SELECT 1',
					status: 'skipped'
				}
			]
		} as never);
		await waitFor(() => expect(editor.activeTab.schema).toBe('ops'));

		// The rerun starts at the target of the first run, not at the tab's.
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
				response(200).json({
					...execution('finished'),
					session_end: { engine_catalog: 'other', schema: 'later', binding_id: OTHER }
				})
			)
		);
		const opened = FakeWebSocket.instances.length;
		await fireEvent.click(await screen.findByRole('button', { name: 'Re-run from statement 1' }));
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(opened + 1));
		end('finished');

		await waitFor(() => expect(editor.activeTab.schema).toBe('later'));
	});

	it('does not start a run that waited in the workspace the user went to', async () => {
		const seen = serve();
		let release = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', async ({ response }) => {
				await gate;
				return response(200).json(execution('finished'));
			})
		);
		await start();
		await run();
		end('finished');
		await runWholeScript();

		workspaceStore.select(makeWorkspace({ id: '00000000-0000-0000-0000-0000000000a9' }));
		await new Promise((resolve) => setTimeout(resolve, 20));
		release();

		await new Promise((resolve) => setTimeout(resolve, 100));
		expect(seen.targets).toHaveLength(1);
		expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull();
	});

	it('leaves the tab when the caller has no binding for where the run ended', async () => {
		const seen = serve({ engine_catalog: 'gone', schema: 'ops' } as never);
		await start();
		await run();

		end('finished');

		await waitFor(() => expect(seen.reads).toBe(1));
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect([editor.activeTab.bindingId, editor.activeTab.schema]).toEqual([BINDING, 'sales']);
	});

	it('says when it cannot read where the run ended', async () => {
		serve();
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', () =>
				HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
			)
		);
		await start();
		await run();

		end('finished');

		await waitFor(() => expect(editor.activeTab.errorMsg).not.toBe(''));
		expect(editor.activeTab.bindingId).toBe(BINDING);
	});

	const restored = {
		id: '1',
		name: 'Tab 1',
		sql: 'USE other.ops',
		savedRef: null,
		bindingId: BINDING,
		schema: 'sales',
		readOnly: false,
		savedSql: 'USE other.ops',
		savedBindingId: BINDING,
		savedSchema: 'sales',
		executionId: EXECUTION
	};

	it('moves the tab of a run still going after a reload', async () => {
		serve();
		let status: 'running' | 'finished' = 'running';
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
				response(200).json({
					...execution(status),
					session_end: { engine_catalog: 'other', schema: 'ops', binding_id: OTHER }
				})
			)
		);
		vi.mocked(loadDrafts).mockResolvedValue([restored]);
		render(QueryEditor);
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });

		status = 'finished';
		end('finished');

		await waitFor(() => expect(editor.activeTab.bindingId).toBe(OTHER));
	});

	it('moves the tab when the run ends before the targets are loaded', async () => {
		serve();
		let release = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		let status: 'running' | 'finished' = 'running';
		server.use(
			http.get('/workspaces/{id}/targets', async ({ response }) => {
				await gate;
				return response(200).json([target(BINDING, 'lake'), target(OTHER, 'other')]);
			}),
			http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
				response(200).json({
					...execution(status),
					session_end: { engine_catalog: 'other', schema: 'ops', binding_id: OTHER }
				})
			)
		);
		vi.mocked(loadDrafts).mockResolvedValue([restored]);
		render(QueryEditor);
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });
		status = 'finished';
		end('finished');
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(editor.activeTab.bindingId).toBe(BINDING);

		release();
		await waitFor(() => expect(editor.activeTab.bindingId).toBe(OTHER));
		expect(editor.activeTab.schema).toBe('ops');
	});

	it('does not move a tab when an old run is loaded again', async () => {
		const seen = serve();
		vi.mocked(loadDrafts).mockResolvedValue([restored]);
		render(QueryEditor);
		await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1), { timeout: 5000 });

		end('finished');

		await new Promise((resolve) => setTimeout(resolve, 50));
		// The one read is the restore itself.
		expect(seen.reads).toBe(1);
		expect([editor.activeTab.bindingId, editor.activeTab.schema]).toEqual([BINDING, 'sales']);
	});
});
