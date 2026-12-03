import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../test/server';
import { makeEngine, makeMe } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import { setTestUrl, testPage } from '../../../../test/nav.svelte';

const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({ goto: nav.goto }));
vi.mock('$app/state', async () => ({
	page: (await import('../../../../test/nav.svelte')).testPage
}));

import EngineDetailPage from './+page.svelte';

const ENGINE = '00000000-0000-0000-0000-0000000000a1';

// #1235: the tab lives in the URL through SvelteKit navigation: other
// parameters stay, and Back and Forward show the tab the URL names.
describe('engine detail tabs', () => {
	beforeEach(() => {
		localStorage.clear();
		nav.goto.mockClear();
		testPage.params.engine_id = ENGINE;
		setTestUrl(`/engines/${ENGINE}?ws=w1`);
		server.use(
			http.get('/engines/{id}', ({ response }) =>
				response(200).json(makeEngine({ id: ENGINE, name: 'engine-a', class: 'federated' }))
			),
			http.get('/engines/{id}/impact', ({ response }) =>
				response(200).json({
					managed_bindings: 0,
					native_catalogs: 0,
					grants: 0,
					metrics: 0,
					docs: 0,
					saved_queries_targeting: 0,
					running_executions: 0
				})
			),
			http.get('/engines/{id}/bindings', ({ response }) => response(200).json([])),
			http.get('/engines/{id}/observations', ({ response }) => response(200).json([])),
			http.get('/engines/{id}/reconcile-runs', ({ response }) => response(200).json([]))
		);
	});

	it('navigates with SvelteKit and keeps the other parameters', async () => {
		renderPage(EngineDetailPage, { me: makeMe() });
		await screen.findByText('engine-a');

		await fireEvent.click(screen.getByRole('tab', { name: 'Catalogs' }));

		expect(nav.goto).toHaveBeenCalledWith(`/engines/${ENGINE}?ws=w1&tab=catalogs`, {
			replaceState: true,
			keepFocus: true,
			noScroll: true
		});
		expect(screen.getByRole('tab', { name: 'Catalogs', selected: true })).toBeTruthy();
	});

	it('follows the URL when Back or Forward changes the tab', async () => {
		setTestUrl(`/engines/${ENGINE}?ws=w1&tab=catalogs`);
		renderPage(EngineDetailPage, { me: makeMe() });
		await screen.findByText('engine-a');
		expect(screen.getByRole('tab', { name: 'Catalogs', selected: true })).toBeTruthy();

		setTestUrl(`/engines/${ENGINE}?ws=w1&tab=reconcile`);
		await waitFor(() =>
			expect(screen.getByRole('tab', { name: /Reconcile/, selected: true })).toBeTruthy()
		);

		setTestUrl(`/engines/${ENGINE}?ws=w1`);
		await waitFor(() =>
			expect(screen.getByRole('tab', { name: 'Overview', selected: true })).toBeTruthy()
		);
	});

	// #1258: the Settings tab exists for an engine kind that has settings.
	it('has a Settings tab for a Trino engine, and opens it from the URL', async () => {
		setTestUrl(`/engines/${ENGINE}?ws=w1&tab=settings`);
		renderPage(EngineDetailPage, { me: makeMe() });
		await screen.findByText('engine-a');
		expect(screen.getByRole('tab', { name: 'Settings', selected: true })).toBeTruthy();
		expect(screen.getByRole('heading', { name: 'Data policies' })).toBeTruthy();
		expect(screen.getByRole('heading', { name: 'Cost routing' })).toBeTruthy();
	});

	it('has no Settings tab for another kind, and falls back to Overview', async () => {
		server.use(
			http.get('/engines/{id}', ({ response }) =>
				response(200).json(
					makeEngine({ id: ENGINE, name: 'engine-a', kind: 'postgresql', class: 'direct' })
				)
			)
		);
		setTestUrl(`/engines/${ENGINE}?ws=w1&tab=settings`);
		renderPage(EngineDetailPage, { me: makeMe() });
		await screen.findByText('engine-a');
		expect(screen.queryByRole('tab', { name: 'Settings' })).toBeNull();
		expect(screen.getByRole('tab', { name: 'Overview', selected: true })).toBeTruthy();
	});
});
