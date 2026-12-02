import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../../test/server';
import { makeMe, makeWorkspace } from '../../../../../test/factories';
import { renderPage } from '../../../../../test/render';
import { setTestUrl, testPage } from '../../../../../test/nav.svelte';

const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({ goto: nav.goto }));
vi.mock('$app/state', async () => ({
	page: (await import('../../../../../test/nav.svelte')).testPage
}));

import WorkspacePage from './+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';

// #1235: the tab lives in the URL through SvelteKit navigation.
describe('workspace settings tabs', () => {
	beforeEach(() => {
		nav.goto.mockClear();
		testPage.params.workspace_id = WS;
		setTestUrl(`/settings/workspaces/${WS}?from=menu`);
		const workspace = makeWorkspace({ id: WS });
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([workspace])),
			http.get('/workspaces/{id}/targets', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/impact', ({ response }) =>
				response(200).json({
					saved_queries: 0,
					metrics: 0,
					spaces: 0,
					running_executions: 0,
					default_target_affected: false
				})
			),
			http.get('/workspaces/{id}/catalog-access', ({ response }) => response(200).json([])),
			http.get('/catalog-grants', ({ response }) => response(200).json([]))
		);
	});

	it('navigates with SvelteKit and keeps the other parameters', async () => {
		renderPage(WorkspacePage, { me: makeMe() });
		const tab = await screen.findByRole('tab', { name: 'Default target' });

		await fireEvent.click(tab);

		expect(nav.goto).toHaveBeenCalledWith(`/settings/workspaces/${WS}?from=menu&tab=target`, {
			replaceState: true,
			keepFocus: true,
			noScroll: true
		});
	});

	it('follows the URL when Back or Forward changes the tab', async () => {
		renderPage(WorkspacePage, { me: makeMe() });
		await screen.findByRole('tab', { name: 'Default target' });

		setTestUrl(`/settings/workspaces/${WS}?from=menu&tab=target`);
		await waitFor(() =>
			expect(screen.getByRole('tab', { name: 'Default target', selected: true })).toBeTruthy()
		);
		setTestUrl(`/settings/workspaces/${WS}?from=menu`);
		await waitFor(() =>
			expect(screen.getByRole('tab', { name: 'General', selected: true })).toBeTruthy()
		);
	});
});
