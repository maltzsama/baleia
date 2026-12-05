import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { delay } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { http, server } from '../../../../test/server';
import { asViewer, makeEngine, makeMe } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import EngineDetailPage from './+page.svelte';

const A = '00000000-0000-0000-0000-0000000000a1';
const B = '00000000-0000-0000-0000-0000000000b2';

vi.mock('$app/state', async () => {
	const { SvelteURL } = await import('svelte/reactivity');
	const url = new SvelteURL('http://localhost/engines/');
	return {
		page: {
			url,
			get params() {
				return { engine_id: url.pathname.split('/')[2] };
			}
		}
	};
});

const IMPACT = {
	managed_bindings: 0,
	native_catalogs: 0,
	grants: 0,
	metrics: 0,
	docs: 0,
	saved_queries_targeting: 0,
	running_executions: 0
};

function run(engineId: string, catalog: string) {
	return {
		id: '00000000-0000-0000-0000-0000000000f1',
		engine_id: engineId,
		started_at: '2026-01-01T00:00:00Z',
		finished_at: '2026-01-01T00:00:01Z',
		dry_run: true,
		actions: [
			{ catalog, kind: 'create' as const, reason: 'missing', result: 'skipped_dry_run' as const }
		],
		adopted: []
	};
}

/** Engine A and B, each with its own name and a drift report of its own. */
function serveEngines(slowEngineA = 0, slowDriftOfA = 0) {
	server.use(
		http.get('/engines/{id}', async ({ params, response }) => {
			if (params.id === A && slowEngineA) await delay(slowEngineA);
			return response(200).json(
				makeEngine({
					id: String(params.id),
					name: params.id === A ? 'engine-a' : 'engine-b',
					class: 'federated'
				})
			);
		}),
		http.get('/engines/{id}/impact', ({ response }) => response(200).json(IMPACT)),
		http.get('/engines/{id}/bindings', ({ response }) => response(200).json([])),
		http.get('/engines/{id}/observations', ({ response }) => response(200).json([])),
		http.get('/engines/{id}/reconcile-runs', ({ response }) => response(200).json([])),
		http.post('/engines/{id}/reconcile', async ({ params, response }) => {
			if (params.id === A && slowDriftOfA) await delay(slowDriftOfA);
			return response(200).json(
				run(String(params.id), `catalog-of-${params.id === A ? 'a' : 'b'}`)
			);
		})
	);
}

// #1223: the route reuses this component when the engine id changes, so nothing
// of the previous engine may stay on screen or act on the next one.
describe('engine detail when the engine changes (#1223)', () => {
	beforeEach(() => {
		localStorage.clear();
		(page.url as URL).pathname = `/engines/${A}`;
		(page.url as URL).search = '?tab=reconcile';
	});

	it("clears the previous engine's drift report and its Apply", async () => {
		serveEngines();
		renderPage(EngineDetailPage, { me: makeMe(), url: `/engines/${A}?tab=reconcile` });
		await screen.findByText('engine-a');

		await fireEvent.click(await screen.findByRole('button', { name: 'Check drift' }));
		expect(await screen.findByText('catalog-of-a')).toBeTruthy();
		expect(screen.getByRole<HTMLButtonElement>('button', { name: /^Apply/ }).disabled).toBe(false);

		(page.url as URL).pathname = `/engines/${B}`;
		await screen.findByText('engine-b');

		expect(screen.queryByText('catalog-of-a')).toBeNull();
		expect(screen.getByRole<HTMLButtonElement>('button', { name: /^Apply/ }).disabled).toBe(true);
	});

	it("ignores a late response of the previous engine's drift check", async () => {
		serveEngines(0, 250);
		renderPage(EngineDetailPage, { me: makeMe(), url: `/engines/${A}?tab=reconcile` });
		await screen.findByText('engine-a');

		await fireEvent.click(await screen.findByRole('button', { name: 'Check drift' }));
		(page.url as URL).pathname = `/engines/${B}`;
		await screen.findByText('engine-b');

		await delay(400);
		expect(screen.queryByText('catalog-of-a')).toBeNull();
		expect(screen.getByRole<HTMLButtonElement>('button', { name: /^Apply/ }).disabled).toBe(true);
	});

	it("keeps the current engine when the previous engine's load answers last", async () => {
		serveEngines(300);
		renderPage(EngineDetailPage, { me: makeMe(), url: `/engines/${A}?tab=reconcile` });
		// A is still loading; the user goes straight to B.
		(page.url as URL).pathname = `/engines/${B}`;
		await screen.findByText('engine-b');

		await delay(450);
		await waitFor(() => expect(screen.queryByText('engine-a')).toBeNull());
		expect(screen.getByText('engine-b')).toBeTruthy();
	});
});

// #1230: an engine page offers what allowed_actions lists, nothing else.
describe('engine detail actions (#1230)', () => {
	beforeEach(() => {
		localStorage.clear();
		(page.url as URL).pathname = `/engines/${A}`;
		(page.url as URL).search = '';
	});

	function serveOne(engine: ReturnType<typeof makeEngine>) {
		serveEngines();
		server.use(http.get('/engines/{id}', ({ response }) => response(200).json(engine)));
	}

	it('hides Test, Disable and Delete from a view-only user', async () => {
		serveOne(asViewer(makeEngine({ id: A, name: 'engine-a', class: 'federated' })));
		renderPage(EngineDetailPage, { me: makeMe(), url: `/engines/${A}` });
		await screen.findByText('engine-a');

		for (const name of ['Test', 'Disable', 'Delete']) {
			expect(screen.queryByRole('button', { name })).toBeNull();
		}
	});

	it('hides the drift check from a user without reconcile', async () => {
		serveOne(
			makeEngine({
				id: A,
				name: 'engine-a',
				class: 'federated',
				allowed_actions: ['view', 'update', 'delete', 'test']
			})
		);
		(page.url as URL).search = '?tab=reconcile';
		renderPage(EngineDetailPage, { me: makeMe(), url: `/engines/${A}?tab=reconcile` });
		await screen.findByText('engine-a');

		expect(screen.queryByRole('button', { name: 'Check drift' })).toBeNull();
		expect(screen.getByRole('button', { name: 'Test' })).toBeTruthy();
	});

	it('offers every action to a user who has them', async () => {
		serveOne(makeEngine({ id: A, name: 'engine-a', class: 'federated' }));
		renderPage(EngineDetailPage, { me: makeMe(), url: `/engines/${A}` });
		await screen.findByText('engine-a');

		for (const name of ['Test', 'Disable', 'Delete']) {
			expect(screen.getByRole('button', { name })).toBeTruthy();
		}
	});
});
