import { screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../../test/server';
import { makeMe, makeWorkspace } from '../../../../../test/factories';
import { renderPage } from '../../../../../test/render';
import WorkspacePage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL('http://localhost/settings/workspaces/00000000-0000-0000-0000-000000000001'),
		params: { workspace_id: '00000000-0000-0000-0000-000000000001' }
	}
}));

const WS = '00000000-0000-0000-0000-000000000001';
const TEAM = '00000000-0000-0000-0000-0000000000d1';
const USER = '00000000-0000-0000-0000-0000000000d2';
const url = `/settings/workspaces/${WS}`;

// #1251: the owner is shown by name, and says so when its name is not available.
describe('workspace owner', () => {
	function serve(owner: { owner_team_id?: string; owner_user_id?: string }) {
		const workspace = makeWorkspace({
			id: WS,
			name: 'Analytics',
			allowed_actions: ['view', 'update'],
			...owner
		});
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([workspace])),
			http.get('/workspaces/{id}', ({ response }) => response(200).json(workspace)),
			http.get('/workspaces/{id}/targets', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/catalog-access', ({ response }) => response(200).json([])),
			http.get('/catalog-grants', ({ response }) => response(200).json([]))
		);
	}

	beforeEach(() => localStorage.clear());

	it('shows an owning team by name', async () => {
		serve({ owner_team_id: TEAM });
		server.use(
			http.get('/teams', ({ response }) =>
				response(200).json([
					{
						id: TEAM,
						name: 'Data platform',
						description: '',
						created_at: '2026-01-01T00:00:00Z',
						allowed_actions: ['view']
					}
				] as never)
			)
		);
		renderPage(WorkspacePage, { me: makeMe(), url });

		expect(await screen.findByText('Data platform')).toBeTruthy();
		expect(screen.queryByText(TEAM)).toBeNull();
	});

	it('shows an owning person by name', async () => {
		serve({ owner_user_id: USER });
		server.use(
			http.post('/audit/resolve', ({ response }) =>
				response(200).json({ users: { [USER]: { name: 'Ada' } } })
			)
		);
		renderPage(WorkspacePage, { me: makeMe(), url });

		expect(await screen.findByText('Ada')).toBeTruthy();
	});

	it('says the owner is unavailable when no name can be shown', async () => {
		serve({ owner_user_id: USER });
		server.use(http.post('/audit/resolve', ({ response }) => response(200).json({ users: {} })));
		renderPage(WorkspacePage, { me: makeMe(), url });

		expect(await screen.findByText('Unavailable')).toBeTruthy();
		expect(screen.getByText(USER)).toBeTruthy();
	});
});
