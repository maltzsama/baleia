import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({ goto: nav.goto, beforeNavigate: vi.fn() }));
import { http, server } from '../../test/server';
import Panel from './Panel.svelte';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { makeWorkspace } from '../../test/factories';
import { editor } from '#lib/stores/editor.svelte.js';
import { assistantStore } from './store.svelte';
import { assistantUi } from './ui.svelte';

const CONVERSATION = {
	id: '00000000-0000-0000-0000-0000000000f1',
	workspace_id: '00000000-0000-0000-0000-000000000001',
	title: 'Revenue by region',
	state: 'idle' as const,
	last_seq: 0,
	created_at: '2026-01-01T00:00:00Z',
	updated_at: '2026-01-01T00:00:00Z'
};

describe('assistant panel', () => {
	beforeEach(() => {
		vi.spyOn(assistantStore, 'loadStatus').mockResolvedValue();
		vi.spyOn(assistantStore, 'load').mockResolvedValue();
		assistantStore.enabled = true;
		assistantStore.conversations = [CONVERSATION];
		assistantStore.active = CONVERSATION;
		assistantStore.messages = [];
		assistantStore.error = '';
	});

	afterEach(() => {
		vi.restoreAllMocks();
		assistantStore.conversations = [];
		assistantStore.active = null;
	});

	// #1221: deleting a conversation cannot be undone, so it asks first.
	it('asks before deleting a conversation and sends nothing until confirmed', async () => {
		const deleted: string[] = [];
		server.use(
			http.delete('/assistant/conversations/{id}', ({ params, response }) => {
				deleted.push(String(params.id));
				return response(204).empty();
			})
		);
		render(Panel);

		await fireEvent.click(screen.getByRole('button', { name: 'Delete conversation' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Delete conversation' }));
		expect(dialog.getByText('Revenue by region')).toBeTruthy();
		expect(dialog.getByText(/deleted permanently/)).toBeTruthy();
		expect(deleted).toEqual([]);

		await fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }));
		expect(deleted).toEqual([]);

		await fireEvent.click(screen.getByRole('button', { name: 'Delete conversation' }));
		await fireEvent.click(
			within(await screen.findByRole('dialog', { name: 'Delete conversation' })).getByRole(
				'button',
				{ name: 'Delete' }
			)
		);
		await waitFor(() => expect(deleted).toEqual([CONVERSATION.id]));
		await waitFor(() => expect(assistantStore.conversations).toEqual([]));
	});

	it('keeps the dialog open with the error when the delete fails', async () => {
		server.use(
			http.delete('/assistant/conversations/{id}', () =>
				HttpResponse.json({ code: 'service_unavailable', message: 'down' }, { status: 503 })
			)
		);
		render(Panel);

		await fireEvent.click(screen.getByRole('button', { name: 'Delete conversation' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Delete conversation' }));
		await fireEvent.click(dialog.getByRole('button', { name: 'Delete' }));

		expect(await dialog.findByText('The service is unavailable.')).toBeTruthy();
		expect(assistantStore.conversations).toEqual([CONVERSATION]);
	});
});

const TARGET = (binding: string, engine: string) => ({
	binding_id: binding,
	catalog_id: '00000000-0000-0000-0000-0000000000c1',
	catalog_name: 'Lake',
	engine_id: '00000000-0000-0000-0000-0000000000e1',
	engine_name: engine,
	engine_kind: 'trino',
	engine_catalog_name: 'lake',
	mode: 'managed' as const,
	is_default: false
});

describe('assistant panel context, rename and SQL (#1271)', () => {
	beforeEach(() => {
		vi.spyOn(assistantStore, 'loadStatus').mockResolvedValue();
		vi.spyOn(assistantStore, 'load').mockResolvedValue();
		assistantStore.enabled = true;
		assistantStore.conversations = [CONVERSATION];
		assistantStore.active = CONVERSATION;
		assistantStore.messages = [];
		assistantStore.error = '';
		// load() is mocked here, so the store is told which workspace it serves.
		(assistantStore as unknown as { workspaceId: string }).workspaceId = CONVERSATION.workspace_id;
		assistantStore.clearContext();
		editor.resetTabs();
		nav.goto.mockReset();
		workspaceStore.select(makeWorkspace({ id: CONVERSATION.workspace_id }));
	});

	afterEach(() => {
		vi.restoreAllMocks();
		assistantStore.conversations = [];
		assistantStore.active = null;
		assistantStore.messages = [];
		assistantStore.clearContext();
	});

	it('announces new messages as a log and not the partial text while it streams', async () => {
		assistantStore.messages = [
			{ seq: 1, role: 'user', content: { text: 'hi' }, created_at: '2026-01-01T00:00:00Z' }
		];
		assistantStore.streamingText = 'partial answer';
		assistantStore.state = 'running';
		render(Panel);

		const log = screen.getByRole('log', { name: 'Conversation' });
		expect(log.getAttribute('aria-live')).toBe('polite');
		expect(log.getAttribute('aria-busy')).toBe('true');
		expect(screen.getByText('partial answer').closest('[aria-hidden="true"]')).toBeTruthy();
		expect(screen.getByRole('status').textContent).toContain('The assistant is replying');
		assistantStore.streamingText = '';
		assistantStore.state = 'idle';
	});

	it('offers what the page has, adds it only when chosen, and shows what would be shared', async () => {
		server.use(
			http.post('/assistant/context/preview', ({ response }) =>
				response(200).json({
					data_sharing: 'metadata_only',
					items: [
						{
							kind: 'table',
							id: '00000000-0000-0000-0000-0000000000a1',
							label: 'lake.sales.orders',
							text: 'Table lake.sales.orders (table)\nColumns:\n- id bigint',
							truncated: false
						}
					]
				})
			)
		);
		const leave = assistantUi.provide('test', [
			{ kind: 'table', id: '00000000-0000-0000-0000-0000000000a1', label: 'lake.sales.orders' }
		]);
		render(Panel);

		// Nothing is shared by merely being on the page.
		expect(assistantStore.context).toEqual([]);
		await fireEvent.click(screen.getByText('Add context'));
		await fireEvent.click(screen.getByRole('button', { name: /lake\.sales\.orders/ }));

		expect(assistantStore.context).toHaveLength(1);
		await fireEvent.click(await screen.findByText('What will be shared'));
		expect(await screen.findByText(/Columns:/)).toBeTruthy();
		expect(screen.getByText(/Row values are never included/)).toBeTruthy();

		await fireEvent.click(
			screen.getByRole('button', { name: 'Remove lake.sales.orders from the context' })
		);
		expect(assistantStore.context).toEqual([]);
		leave();
	});

	it('renames the open conversation with Enter and leaves it on Esc', async () => {
		const bodies: string[] = [];
		server.use(
			http.patch('/assistant/conversations/{id}', async ({ request, response }) => {
				bodies.push(((await request.json()) as { title: string }).title);
				return response(200).json({ ...CONVERSATION, title: bodies[bodies.length - 1] });
			})
		);
		render(Panel);

		await fireEvent.click(screen.getByRole('button', { name: 'Rename conversation' }));
		let input = screen.getByRole('textbox', { name: 'Conversation name' });
		await fireEvent.keyDown(input, { key: 'Escape' });
		expect(screen.queryByRole('textbox', { name: 'Conversation name' })).toBeNull();
		expect(bodies).toEqual([]);

		await fireEvent.click(screen.getByRole('button', { name: 'Rename conversation' }));
		input = screen.getByRole('textbox', { name: 'Conversation name' });
		await fireEvent.input(input, { target: { value: 'Weekly revenue' } });
		await fireEvent.keyDown(input, { key: 'Enter' });
		await waitFor(() => expect(bodies).toEqual(['Weekly revenue']));
		await waitFor(() =>
			expect(screen.queryByRole('textbox', { name: 'Conversation name' })).toBeNull()
		);
		expect(assistantStore.active?.title).toBe('Weekly revenue');
	});

	it('ends a rename when another conversation opens, so the title never lands on it', async () => {
		const bodies: string[] = [];
		server.use(
			http.patch('/assistant/conversations/{id}', async ({ request, response }) => {
				bodies.push(((await request.json()) as { title: string }).title);
				return response(200).json(CONVERSATION);
			})
		);
		render(Panel);
		await fireEvent.click(screen.getByRole('button', { name: 'Rename conversation' }));
		expect(screen.getByRole('textbox', { name: 'Conversation name' })).toBeTruthy();

		assistantStore.active = { ...CONVERSATION, id: '00000000-0000-0000-0000-0000000000f2' };
		await waitFor(() =>
			expect(screen.queryByRole('textbox', { name: 'Conversation name' })).toBeNull()
		);
		expect(bodies).toEqual([]);
	});

	it('focuses the composer again when the assistant is asked for while open', async () => {
		render(Panel);
		const composer = screen.getByRole('textbox', { name: /message/i });
		(document.activeElement as HTMLElement | null)?.blur();
		assistantUi.open(true);
		await waitFor(() => expect(document.activeElement).toBe(composer));
	});

	it('says the targets could not be read instead of opening a tab without one', async () => {
		server.use(
			http.get('/workspaces/{id}/targets', () =>
				HttpResponse.json({ code: 'internal_error', message: 'x' }, { status: 500 })
			)
		);
		assistantStore.messages = [sqlAnswer];
		const before = editor.tabs.length;
		render(Panel);

		await fireEvent.click(screen.getByRole('button', { name: 'Open in workbench' }));
		expect(await screen.findByText('Could not open the SQL in the workbench.')).toBeTruthy();
		expect(editor.tabs).toHaveLength(before);
		expect(nav.goto).not.toHaveBeenCalled();
	});

	const sqlAnswer = {
		seq: 2,
		role: 'assistant' as const,
		content: { text: '```sql\nSELECT 1\n```' },
		created_at: '2026-01-01T00:00:00Z'
	};

	it('opens the SQL in a new tab on the default target without running it', async () => {
		workspaceStore.select(
			makeWorkspace({ id: CONVERSATION.workspace_id, default_binding_id: 'b2' })
		);
		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				response(200).json([TARGET('b1', 'trino-a'), TARGET('b2', 'trino-b')])
			)
		);
		editor.activeTab.sql = 'SELECT work_in_progress';
		assistantStore.messages = [sqlAnswer];
		render(Panel);

		await fireEvent.click(screen.getByRole('button', { name: 'Open in workbench' }));
		await waitFor(() => expect(nav.goto).toHaveBeenCalledWith('/sql'));
		expect(editor.activeTab).toMatchObject({ sql: 'SELECT 1', bindingId: 'b2' });
		expect(editor.tabs[0].sql).toBe('SELECT work_in_progress');
		expect(editor.pendingRun).toBeNull();
	});

	it('asks where to open the SQL when the target is not clear', async () => {
		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				response(200).json([TARGET('b1', 'trino-a'), TARGET('b2', 'trino-b')])
			)
		);
		assistantStore.messages = [sqlAnswer];
		const before = editor.tabs.length;
		render(Panel);

		await fireEvent.click(screen.getByRole('button', { name: 'Open in workbench' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Open in workbench' }));
		expect(editor.tabs).toHaveLength(before);
		expect(nav.goto).not.toHaveBeenCalled();

		await fireEvent.change(dialog.getByLabelText('Run on'), { target: { value: 'b1' } });
		await fireEvent.click(dialog.getByRole('button', { name: 'Open in workbench' }));
		await waitFor(() => expect(nav.goto).toHaveBeenCalledWith('/sql'));
		expect(editor.activeTab).toMatchObject({ sql: 'SELECT 1', bindingId: 'b1' });
		expect(editor.tabs).toHaveLength(before + 1);
	});
});
