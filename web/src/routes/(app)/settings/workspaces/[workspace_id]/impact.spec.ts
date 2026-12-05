import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { delay } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { http, server } from '../../../../../test/server';
import { makeMe, makeWorkspace, makeWorkspaceTarget } from '../../../../../test/factories';
import { renderPage } from '../../../../../test/render';
import WorkspacePage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL('http://localhost/settings/workspaces/00000000-0000-0000-0000-000000000001'),
		params: { workspace_id: '00000000-0000-0000-0000-000000000001' }
	}
}));

const CATALOG = '00000000-0000-0000-0000-0000000000c1';
const url = '/settings/workspaces/00000000-0000-0000-0000-000000000001';

const ZERO = {
	saved_queries: 0,
	metrics: 0,
	spaces: 0,
	running_executions: 0,
	default_target_affected: false
};

function serveBase() {
	server.use(
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()])),
		http.get('/workspaces/{id}/targets', ({ response }) =>
			response(200).json([makeWorkspaceTarget()])
		),
		http.get('/workspaces/{id}/catalog-access', ({ response }) =>
			response(200).json([
				{ catalog_id: CATALOG, catalog_name: 'lake', granted_at: '2026-01-01T00:00:00Z' }
			])
		),
		http.get('/catalog-grants', ({ response }) => response(200).json([]))
	);
}

// #1232: a workspace dialog never shows zeros for an impact it does not know.
describe('workspace impact dialogs (#1232)', () => {
	beforeEach(() => {
		localStorage.clear();
		serveBase();
	});

	describe('revoking a catalog', () => {
		beforeEach(() => {
			(page.url as URL).search = '?tab=catalogs';
		});

		async function openRevoke() {
			renderPage(WorkspacePage, { me: makeMe(), url: `${url}?tab=catalogs` });
			await fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }));
			return within(await screen.findByRole('dialog', { name: 'Revoke catalog access' }));
		}

		it('waits for the impact and shows no zeros while it loads', async () => {
			server.use(
				http.get('/workspaces/{id}/catalog-access/{catalog_id}/impact', async ({ response }) => {
					await delay(150);
					return response(200).json({ ...ZERO, saved_queries: 3, metrics: 2 });
				})
			);
			const dialog = await openRevoke();

			expect(dialog.queryByText(/0 saved quer/)).toBeNull();
			expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Revoke' }).disabled).toBe(true);

			expect(await dialog.findByText(/3 saved quer\(ies\) target this catalog/)).toBeTruthy();
			expect(dialog.getByText('2 metric(s) use it.')).toBeTruthy();
			expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Revoke' }).disabled).toBe(
				false
			);
		});

		it('shows an error with Try again instead of zeros when the impact fails', async () => {
			let fail = true;
			server.use(
				http.get('/workspaces/{id}/catalog-access/{catalog_id}/impact', ({ response }) =>
					fail
						? response(404).json({ code: 'not_found', message: 'gone' })
						: response(200).json({ ...ZERO, saved_queries: 1 })
				)
			);
			const dialog = await openRevoke();

			expect(await dialog.findByText('The resource was not found.')).toBeTruthy();
			expect(dialog.queryByText(/0 saved quer/)).toBeNull();
			expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Revoke' }).disabled).toBe(true);

			fail = false;
			await fireEvent.click(dialog.getByRole('button', { name: 'Try again' }));
			expect(await dialog.findByText(/1 saved quer\(ies\) target this catalog/)).toBeTruthy();
			expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Revoke' }).disabled).toBe(
				false
			);
		});

		// #1282: a failed revoke shows the localized message of the API error.
		it('shows the localized API error when the revoke fails', async () => {
			server.use(
				http.get('/workspaces/{id}/catalog-access/{catalog_id}/impact', ({ response }) =>
					response(200).json(ZERO)
				),
				http.delete('/workspaces/{id}/catalog-access/{catalog_id}', ({ response }) =>
					response(404).json({ code: 'not_found', message: 'gone' })
				)
			);
			const dialog = await openRevoke();
			await dialog.findByText(/0 saved quer\(ies\) target this catalog/);

			await fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }));
			expect(await dialog.findByText('The resource was not found.')).toBeTruthy();
			expect(dialog.queryByText('Could not revoke access')).toBeNull();
		});

		it('shows a real zero impact as zero', async () => {
			server.use(
				http.get('/workspaces/{id}/catalog-access/{catalog_id}/impact', ({ response }) =>
					response(200).json(ZERO)
				)
			);
			const dialog = await openRevoke();

			expect(await dialog.findByText(/0 saved quer\(ies\) target this catalog/)).toBeTruthy();
			expect(dialog.getByText('0 metric(s) use it.')).toBeTruthy();
			expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Revoke' }).disabled).toBe(
				false
			);
		});
	});

	describe('deleting the workspace', () => {
		beforeEach(() => {
			(page.url as URL).search = '';
			// Only a shared workspace can be deleted.
			server.use(
				http.get('/workspaces', ({ response }) =>
					response(200).json([makeWorkspace({ type: 'shared', name: 'Team' })])
				)
			);
		});

		async function openDelete() {
			renderPage(WorkspacePage, { me: makeMe(), url });
			await fireEvent.click(await screen.findByRole('button', { name: 'Delete workspace' }));
			return within(await screen.findByRole('dialog', { name: 'Delete workspace' }));
		}

		it('blocks confirmation and shows no zeros when the impact fails', async () => {
			server.use(
				http.get('/workspaces/{id}/impact', ({ response }) =>
					response(404).json({ code: 'not_found', message: 'gone' })
				)
			);
			const dialog = await openDelete();

			expect(await dialog.findByText('The resource was not found.')).toBeTruthy();
			expect(dialog.queryByText(/0 space/)).toBeNull();
			await fireEvent.input(dialog.getByLabelText('Type "Team" to confirm'), {
				target: { value: 'Team' }
			});
			expect(
				dialog.getByRole<HTMLButtonElement>('button', { name: 'Delete workspace' }).disabled
			).toBe(true);
		});

		it('loads the impact when it opens and shows it', async () => {
			let calls = 0;
			server.use(
				http.get('/workspaces/{id}/impact', ({ response }) => {
					calls++;
					return response(200).json({ ...ZERO, spaces: 2, saved_queries: 5, metrics: 1 });
				})
			);
			renderPage(WorkspacePage, { me: makeMe(), url });
			await fireEvent.click(await screen.findByRole('button', { name: 'Delete workspace' }));
			expect(calls).toBe(1);
			const dialog = within(await screen.findByRole('dialog', { name: 'Delete workspace' }));

			expect(
				await dialog.findByText('2 space(s), 5 saved quer(ies) and 1 metric(s) are deleted.')
			).toBeTruthy();
			await fireEvent.input(dialog.getByLabelText('Type "Team" to confirm'), {
				target: { value: 'Team' }
			});
			await waitFor(() =>
				expect(
					dialog.getByRole<HTMLButtonElement>('button', { name: 'Delete workspace' }).disabled
				).toBe(false)
			);
		});
	});
});
