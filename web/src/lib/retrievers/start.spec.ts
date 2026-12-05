import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({ goto: nav.goto, beforeNavigate: vi.fn() }));

import { authStore } from '#lib/stores/auth.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import { makeMe, makeSavedQuery, makeWorkspace } from '../../test/factories';
import { retrieverDraft } from './draft.svelte';
import { mayCreateRetriever, startRetriever, startRetrieverFromQuery } from './start';

const WS = '00000000-0000-0000-0000-000000000001';
const BINDING = '00000000-0000-0000-0000-0000000000b1';

beforeEach(() => {
	nav.goto.mockReset();
	retrieverDraft.take();
});
afterEach(() => retrieverDraft.take());

// #1269: only people who may create retrievers are offered the action.
describe('mayCreateRetriever', () => {
	it('needs the feature and permission to edit content', () => {
		workspaceStore.select(makeWorkspace({ id: WS, allowed_actions: ['view', 'edit_content'] }));
		authStore.set(makeMe());
		expect(mayCreateRetriever()).toBe(true);

		authStore.set(
			makeMe({
				features: { agents: false, assistant: false, bi_gateway: false, retrievers: false }
			})
		);
		expect(mayCreateRetriever()).toBe(false);

		authStore.set(makeMe());
		workspaceStore.select(makeWorkspace({ id: WS, allowed_actions: ['view', 'run'] }));
		expect(mayCreateRetriever()).toBe(false);
	});

	it('is false before anyone is signed in', () => {
		authStore.set(null);
		expect(mayCreateRetriever()).toBe(false);
	});
});

describe('startRetriever', () => {
	it('hands the draft over once and opens the form', () => {
		startRetriever({ sql: 'SELECT 1', name: 'q', origin: null });
		expect(nav.goto).toHaveBeenCalledWith('/retrievers/new');
		expect(retrieverDraft.take()?.sql).toBe('SELECT 1');
		// A reload of the form page starts blank: the draft is gone.
		expect(retrieverDraft.take()).toBeNull();
	});
});

describe('startRetrieverFromQuery', () => {
	beforeEach(() => workspaceStore.select(makeWorkspace({ id: WS })));

	it('copies the query with the engine, catalog and schema it was written for', async () => {
		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				response(200).json([
					{
						binding_id: BINDING,
						catalog_id: '00000000-0000-0000-0000-0000000000c1',
						catalog_name: 'Lake',
						engine_id: '00000000-0000-0000-0000-0000000000e1',
						engine_name: 'warehouse',
						engine_kind: 'trino',
						engine_catalog_name: 'tpch',
						mode: 'managed',
						is_default: true
					}
				])
			)
		);
		await startRetrieverFromQuery(
			WS,
			makeSavedQuery({
				name: 'Weekly revenue',
				sql: 'SELECT sum(x) FROM orders',
				target: { binding_id: BINDING, schema: 'sf1' }
			})
		);
		expect(retrieverDraft.take()).toEqual({
			sql: 'SELECT sum(x) FROM orders',
			name: 'Weekly revenue',
			origin: { engine: 'warehouse', catalog: 'tpch', schema: 'sf1' }
		});
		expect(nav.goto).toHaveBeenCalledWith('/retrievers/new');
	});

	it('still opens the form, without an origin, when the query has no target', async () => {
		await startRetrieverFromQuery(WS, makeSavedQuery({ name: 'Loose', sql: 'SELECT 1' }));
		expect(retrieverDraft.take()).toEqual({ sql: 'SELECT 1', name: 'Loose', origin: null });
		expect(nav.goto).toHaveBeenCalled();
	});

	it('does not open the form in another workspace when the person switched during the read', async () => {
		server.use(
			http.get('/workspaces/{id}/targets', async ({ response }) => {
				workspaceStore.select(makeWorkspace({ id: '00000000-0000-0000-0000-000000000002' }));
				return response(200).json([]);
			})
		);
		await startRetrieverFromQuery(
			WS,
			makeSavedQuery({ sql: 'SELECT 1', target: { binding_id: BINDING, schema: null } })
		);
		expect(retrieverDraft.take()).toBeNull();
		expect(nav.goto).not.toHaveBeenCalled();
	});

	it('still opens the form when the targets cannot be read', async () => {
		server.use(
			http.get('/workspaces/{id}/targets', ({ response }) =>
				response(404).json({ code: 'not_found', message: 'no such workspace' })
			)
		);
		await startRetrieverFromQuery(
			WS,
			makeSavedQuery({ sql: 'SELECT 1', target: { binding_id: BINDING, schema: null } })
		);
		expect(retrieverDraft.take()?.origin).toBeNull();
		expect(nav.goto).toHaveBeenCalled();
	});
});
