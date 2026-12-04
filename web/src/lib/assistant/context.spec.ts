import { HttpResponse } from 'msw';
import { describe, expect, it, vi } from 'vitest';
import { http, server } from '../../test/server';
import { AssistantStore } from './store.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const OTHER_WS = '00000000-0000-0000-0000-000000000002';
const CONV = {
	id: '00000000-0000-0000-0000-0000000000f1',
	workspace_id: WS,
	title: 'Revenue',
	state: 'idle' as const,
	last_seq: 0,
	created_at: '2026-01-01T00:00:00Z',
	updated_at: '2026-01-01T00:00:00Z'
};
const id = (n: number) => `00000000-0000-0000-0000-00000000010${n}`;
const query = (n: number) => ({ kind: 'query' as const, id: id(n), label: `Query ${n}` });

function servePreview(seen: unknown[] = []) {
	server.use(
		http.post('/assistant/context/preview', async ({ request, response }) => {
			const body = (await request.json()) as { items: { kind: string; id: string }[] };
			seen.push(body);
			return response(200).json({
				data_sharing: 'metadata_only',
				items: body.items.map((item, i) => ({
					kind: item.kind as 'query',
					id: item.id,
					label: `Item ${i + 1}`,
					text: `text ${i + 1}`,
					truncated: false
				}))
			});
		})
	);
}

async function storeIn(workspace: string) {
	const store = new AssistantStore();
	store.enabled = true;
	server.use(
		http.get('/assistant/conversations', ({ response }) => response(200).json([])),
		http.get('/assistant/status', ({ response }) =>
			response(200).json({ enabled: true, data_sharing: 'metadata_only' })
		)
	);
	await store.load(workspace);
	return store;
}

// #1271: context is chosen by the person, previewed by the server and sent once.
describe('assistant context', () => {
	it('adds an item once, up to the limit, and removes it', async () => {
		const seen: unknown[] = [];
		servePreview(seen);
		const store = await storeIn(WS);

		store.addContext(query(1));
		store.addContext(query(1));
		expect(store.context).toHaveLength(1);
		for (const n of [2, 3, 4, 5, 6]) store.addContext(query(n));
		expect(store.context).toHaveLength(5);

		store.removeContext('query', id(1));
		expect(store.context.map((item) => item.label)).toEqual([
			'Query 2',
			'Query 3',
			'Query 4',
			'Query 5'
		]);
		// Only the kind and id travel; the label is the page's own.
		await vi.waitFor(() => expect(store.preview.state).toBe('ready'));
		expect(JSON.stringify(seen)).not.toContain('Query');
	});

	it('shows what the server would share, and the mode it applies', async () => {
		servePreview();
		const store = await storeIn(WS);
		store.addContext(query(1));
		expect(store.preview.state).toBe('loading');
		await vi.waitFor(() => expect(store.preview.state).toBe('ready'));
		expect(store.preview.items.map((item) => item.text)).toEqual(['text 1']);
	});

	it('says why the context cannot be read, and keeps the choice', async () => {
		server.use(
			http.post('/assistant/context/preview', () =>
				HttpResponse.json({ code: 'not_found', message: 'context item not found' }, { status: 404 })
			)
		);
		const store = await storeIn(WS);
		store.addContext(query(1));
		await vi.waitFor(() => expect(store.preview.state).toBe('error'));
		expect(store.preview.error).not.toBe('');
		expect(store.context).toHaveLength(1);
	});

	it('sends the chosen items with the message and starts the next one without them', async () => {
		servePreview();
		const bodies: Record<string, unknown>[] = [];
		server.use(
			http.post('/assistant/conversations/{id}/messages', async ({ request, response }) => {
				bodies.push((await request.json()) as Record<string, unknown>);
				return response(202).json({ seq: 1 });
			})
		);
		const store = await storeIn(WS);
		store.active = CONV;
		vi.spyOn(
			store as unknown as { ensureConnected: () => Promise<boolean> },
			'ensureConnected'
		).mockResolvedValue(true);

		store.addContext(query(1));
		expect(await store.send('why is this slow?')).toBe(true);
		expect(bodies[0]).toEqual({
			text: 'why is this slow?',
			context: [{ kind: 'query', id: id(1) }]
		});
		expect(store.context).toEqual([]);
		expect(store.preview.state).toBe('idle');

		await store.send('and now?');
		expect(bodies[1]).toEqual({ text: 'and now?' });
	});

	it('keeps an item added while the message was going out', async () => {
		servePreview();
		let release: () => void = () => {};
		let requested = false;
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.post('/assistant/conversations/{id}/messages', async ({ response }) => {
				requested = true;
				await gate;
				return response(202).json({ seq: 1 });
			})
		);
		const store = await storeIn(WS);
		store.active = CONV;
		vi.spyOn(
			store as unknown as { ensureConnected: () => Promise<boolean> },
			'ensureConnected'
		).mockResolvedValue(true);
		store.addContext(query(1));

		const sending = store.send('why?');
		await vi.waitFor(() => expect(requested).toBe(true));
		store.addContext(query(2));
		release();
		await sending;

		expect(store.context.map((item) => item.label)).toEqual(['Query 2']);
	});

	it('keeps the chosen items when the send fails', async () => {
		servePreview();
		server.use(
			http.post('/assistant/conversations/{id}/messages', () =>
				HttpResponse.json({ code: 'turn_running', message: 'busy' }, { status: 409 })
			)
		);
		const store = await storeIn(WS);
		store.active = CONV;
		vi.spyOn(
			store as unknown as { ensureConnected: () => Promise<boolean> },
			'ensureConnected'
		).mockResolvedValue(true);
		store.addContext(query(1));

		expect(await store.send('hello')).toBe(false);
		expect(store.context).toHaveLength(1);
	});

	it('drops the old workspace conversations and context when the workspace changes', async () => {
		servePreview();
		const store = await storeIn(WS);
		store.conversations = [CONV];
		store.addContext(query(1));

		await store.load(OTHER_WS);
		expect(store.context).toEqual([]);
		expect(store.preview.state).toBe('idle');
		expect(store.conversations).toEqual([]);
	});

	it('ignores a preview that answers after the context changed', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.post('/assistant/context/preview', async ({ response }) => {
				await gate;
				return response(200).json({
					data_sharing: 'metadata_only',
					items: [{ kind: 'query', id: id(1), label: 'Old', text: 'old', truncated: false }]
				});
			})
		);
		const store = await storeIn(WS);
		store.addContext(query(1));
		store.removeContext('query', id(1));
		release();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(store.preview).toEqual({ state: 'idle', items: [], error: '' });
	});
});

describe('assistant rename', () => {
	it('renames the open conversation and the list entry', async () => {
		server.use(
			http.patch('/assistant/conversations/{id}', async ({ request, response }) => {
				const body = (await request.json()) as { title: string };
				return response(200).json({ ...CONV, title: body.title });
			})
		);
		const store = await storeIn(WS);
		store.conversations = [CONV];
		store.active = CONV;

		expect(await store.rename(CONV.id, '  Weekly revenue ')).toBe(true);
		expect(store.active?.title).toBe('Weekly revenue');
		expect(store.conversations[0].title).toBe('Weekly revenue');
	});

	it('says so when the request cannot be made', async () => {
		server.use(http.patch('/assistant/conversations/{id}', () => HttpResponse.error()));
		const store = await storeIn(WS);
		store.conversations = [CONV];
		store.active = CONV;

		expect(await store.rename(CONV.id, 'New name')).toBe(false);
		expect(store.error).not.toBe('');
	});

	it('says so and keeps the name when the server refuses', async () => {
		server.use(
			http.patch('/assistant/conversations/{id}', () =>
				HttpResponse.json({ code: 'not_found', message: 'conversation not found' }, { status: 404 })
			)
		);
		const store = await storeIn(WS);
		store.conversations = [CONV];
		store.active = CONV;

		expect(await store.rename(CONV.id, 'New name')).toBe(false);
		expect(store.active?.title).toBe('Revenue');
		expect(store.error).not.toBe('');
		expect(await store.rename(CONV.id, '   ')).toBe(false);
	});
});
