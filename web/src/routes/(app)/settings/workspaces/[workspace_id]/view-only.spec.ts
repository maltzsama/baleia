import { screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../../test/server';
import { makeMe, makeWorkspace } from '../../../../../test/factories';
import { renderPage } from '../../../../../test/render';
import WorkspacePage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
const search = vi.hoisted(() => ({ value: '?tab=target' }));
vi.mock('$app/state', () => ({
	page: {
		get url() {
			return new URL(
				`http://localhost/settings/workspaces/00000000-0000-0000-0000-000000000001${search.value}`
			);
		},
		params: { workspace_id: '00000000-0000-0000-0000-000000000001' }
	}
}));

const GRANT = {
	catalog_id: '00000000-0000-0000-0000-0000000000c1',
	catalog_name: 'lake',
	granted_at: '2026-01-01T00:00:00Z'
};

function serve(actions: string[]) {
	const workspace = makeWorkspace({ allowed_actions: actions as never });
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
		http.get('/workspaces/{id}/catalog-access', ({ response }) => response(200).json([GRANT])),
		http.get('/catalog-grants', ({ response }) => response(200).json([]))
	);
}

// #1230: the default target needs set_defaults and a revoke needs manage_grants.
describe('workspace settings actions', () => {
	it('keeps the default target read-only without set_defaults', async () => {
		search.value = '?tab=target';
		serve(['view']);
		renderPage(WorkspacePage, { me: makeMe() });

		const target = await screen.findByLabelText('Default target');
		expect((target as HTMLSelectElement).disabled).toBe(true);
		expect(screen.queryByRole('button', { name: 'Save' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Clear' })).toBeNull();
	});

	it('saves the default target with set_defaults', async () => {
		search.value = '?tab=target';
		serve(['view', 'set_defaults']);
		renderPage(WorkspacePage, { me: makeMe() });

		expect(await screen.findByRole('button', { name: 'Save' })).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Clear' })).toBeTruthy();
	});

	it('hides Revoke without manage_grants', async () => {
		search.value = '?tab=catalogs';
		serve(['view', 'set_defaults']);
		renderPage(WorkspacePage, { me: makeMe() });

		await screen.findByText('lake');
		expect(screen.queryByRole('button', { name: 'Revoke' })).toBeNull();
	});

	it('shows Revoke with manage_grants', async () => {
		search.value = '?tab=catalogs';
		serve(['view', 'manage_grants']);
		renderPage(WorkspacePage, { me: makeMe() });

		expect(await screen.findByRole('button', { name: 'Revoke' })).toBeTruthy();
	});
});
