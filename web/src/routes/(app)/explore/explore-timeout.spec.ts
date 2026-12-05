import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { encodeShare } from '#lib/semantic/explore.js';
import { http, server } from '../../../test/server';
import {
	makeCatalogBinding,
	makeEngine,
	makeSemanticModel,
	makeWorkspace
} from '../../../test/factories';

const WS = '00000000-0000-0000-0000-000000000001';
const EXEC = '00000000-0000-0000-0000-0000000000e7';

const nav = vi.hoisted(() => ({ url: new URL('http://localhost/explore'), goto: vi.fn() }));
vi.mock('$app/state', () => ({
	page: {
		get url() {
			return nav.url;
		},
		params: {}
	}
}));
vi.mock('$app/navigation', () => ({ goto: nav.goto }));
// The wait is over, but the run is not: the poll gives up.
vi.mock('#lib/util/poll.js', () => ({
	poll: () => ({ stop: () => {}, done: Promise.resolve('timeout') })
}));

import ExplorePage from './+page.svelte';

// #1225: giving up on waiting is not the run having ended.
describe('explore run that outlasts the wait', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		nav.url = new URL(
			`http://localhost/explore?q=${encodeShare({ model: 'orders', metrics: ['revenue'] })}`
		);
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/spaces', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/semantic/models', ({ response }) =>
				response(200).json([makeSemanticModel()])
			),
			http.get('/engines', ({ response }) => response(200).json([makeEngine()])),
			http.get('/catalogs/{id}/bindings', ({ response }) =>
				response(200).json([makeCatalogBinding()])
			),
			http.post('/workspaces/{id}/semantic/explore/compile', () =>
				Response.json({ sql: 'SELECT 1', notes: [], dialect: 'postgresql' })
			),
			http.post('/workspaces/{id}/executions', ({ response }) =>
				response(202).json({
					id: EXEC,
					workspace_id: WS,
					status: 'queued',
					sql: 'SELECT 1',
					read_only: true
				})
			)
		);
	});

	it('says the run may still finish instead of calling it failed', async () => {
		render(ExplorePage);
		const run = await screen.findByRole('button', { name: 'Run' });
		await waitFor(() => expect((run as HTMLButtonElement).disabled).toBe(false));
		await fireEvent.click(run);

		expect(await screen.findByText('Still waiting for the run')).toBeTruthy();
		expect(screen.queryByText('The query did not complete')).toBeNull();
		expect(screen.getByRole('link', { name: 'History' })).toBeTruthy();
	});
});
