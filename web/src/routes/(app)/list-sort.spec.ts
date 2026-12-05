import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('$app/state', async () => ({ page: (await import('../../test/nav.svelte')).testPage }));
// The mocked navigation moves the mocked URL, as the router moves the real one.
vi.mock('$app/navigation', async () => {
	const { setTestUrl } = await import('../../test/nav.svelte');
	return {
		goto: vi.fn(async (target: string | URL) => {
			const next = new URL(String(target), 'http://localhost');
			setTestUrl(`${next.pathname}${next.search}`);
		})
	};
});

import { http, server } from '../../test/server';
import {
	makeBindingSupport,
	makeConnection,
	makeEngine,
	makeMe,
	makeProvider,
	makeSpace,
	makeWorkspace
} from '../../test/factories';
import { setTestUrl, testPage } from '../../test/nav.svelte';
import { authStore } from '#lib/stores/auth.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import ContentPage from './content/+page.svelte';
import ConnectionsPage from './connections/+page.svelte';
import EnginesPage from './engines/+page.svelte';
import UsersPage from './settings/users/+page.svelte';

// The order of the cells in the first column, top to bottom.
const firstColumn = () =>
	screen
		.getAllByRole('row')
		.slice(1)
		.map((row) => within(row).getAllByRole('cell')[0].textContent?.trim());

// #1267: lists sort the same way everywhere, and the sort is in the URL.
describe('list sorting (#1267)', () => {
	beforeEach(() => {
		setTestUrl('/');
		authStore.set(makeMe());
	});

	describe('engines', () => {
		beforeEach(() => {
			server.use(
				http.get('/engines', ({ response }) =>
					response(200).json([
						makeEngine({ id: 'e-b', name: 'trino-main', version: '470', catalog_count: 2 }),
						makeEngine({ id: 'e-a', name: 'pg-analytics', version: '16', catalog_count: 9 })
					])
				),
				http.get('/connection-providers', ({ response }) => response(200).json([]))
			);
		});

		it('links the engine and sorts a column, in the URL', async () => {
			setTestUrl('/engines');
			render(EnginesPage);
			expect((await screen.findByRole('link', { name: /pg-analytics/ })).getAttribute('href')).toBe(
				'/engines/e-a'
			);
			// Sorted by name by default.
			expect(firstColumn()[0]).toContain('pg-analytics');

			const catalogs = screen.getByRole('columnheader', { name: /Catalogs/ });
			await fireEvent.click(within(catalogs).getByRole('button'));
			await fireEvent.click(within(catalogs).getByRole('button'));
			expect(catalogs.getAttribute('aria-sort')).toBe('descending');
			expect(firstColumn()[0]).toContain('pg-analytics');
			await waitFor(() => expect(testPage.url.searchParams.get('sort')).toBe('catalogs'));
			expect(testPage.url.searchParams.get('dir')).toBe('desc');
		});

		it('opens in the order of the link', async () => {
			setTestUrl('/engines?sort=version&dir=desc');
			render(EnginesPage);
			await screen.findByRole('link', { name: /pg-analytics/ });
			expect(screen.getByRole('columnheader', { name: /Version/ }).getAttribute('aria-sort')).toBe(
				'descending'
			);
			// "470" before "16": numbers in text compare as numbers.
			expect(firstColumn()[0]).toContain('trino-main');
		});
	});

	describe('connections', () => {
		beforeEach(() => {
			server.use(
				http.get('/catalog-connections', ({ response }) =>
					response(200).json([
						makeConnection({ id: 'c-1', name: 'Warehouse', created_at: '2026-01-01T00:00:00Z' }),
						makeConnection({ id: 'c-2', name: 'Reports', created_at: '2026-03-01T00:00:00Z' }),
						makeConnection({ id: 'c-3', name: 'Archive', created_at: '2026-02-01T00:00:00Z' })
					])
				),
				http.get('/connection-providers', ({ response }) => response(200).json([makeProvider()])),
				http.get('/engines', ({ response }) => response(200).json([])),
				http.get('/connections/{connection_id}/catalogs', ({ response }) => response(200).json([])),
				http.get('/engines/{id}/binding-support', ({ response }) =>
					response(200).json({ testdb: makeBindingSupport() })
				)
			);
		});

		const names = () => screen.getAllByRole('link', { name: /Warehouse|Reports|Archive/ });

		it('lists by name, links each one, and sorts by what is asked', async () => {
			setTestUrl('/connections');
			render(ConnectionsPage);
			await screen.findByRole('link', { name: 'Warehouse' });
			expect(names().map((link) => link.textContent?.trim())).toEqual([
				'Archive',
				'Reports',
				'Warehouse'
			]);
			expect(screen.getByRole('link', { name: 'Reports' }).getAttribute('href')).toBe(
				'/connections/c-2'
			);

			const select = screen.getByLabelText('Sort connections') as HTMLSelectElement;
			select.value = 'newest';
			await fireEvent.change(select);
			expect(names().map((link) => link.textContent?.trim())).toEqual([
				'Reports',
				'Archive',
				'Warehouse'
			]);
			await waitFor(() => expect(testPage.url.searchParams.get('sort')).toBe('newest'));
		});

		it('opens in the order of the link', async () => {
			setTestUrl('/connections?sort=newest');
			render(ConnectionsPage);
			await screen.findByRole('link', { name: 'Warehouse' });
			expect(names()[0].textContent?.trim()).toBe('Reports');
		});
	});

	describe('users', () => {
		const user = (n: number) => ({
			id: `00000000-0000-0000-0000-${String(n).padStart(12, '0')}`,
			name: `User ${String(n).padStart(2, '0')}`,
			email: `user${n}@example.test`,
			role: 'member' as const,
			auth_provider: 'local' as const,
			status: 'active' as const,
			created_at: '2026-01-01T00:00:00Z'
		});

		it('sorts every user, not only the page, and pages the result', async () => {
			const all = Array.from({ length: 25 }, (_, i) => user(i + 1));
			server.use(
				http.get('/users', ({ response }) =>
					response(200).json({
						data: all,
						pagination: { page: 1, per_page: 200, total: 25, total_pages: 1 }
					})
				)
			);
			setTestUrl('/settings/users');
			render(UsersPage);
			await screen.findByText('User 01');
			expect(screen.getByText('Page 1 of 2')).toBeTruthy();
			expect(screen.getByText('25 users')).toBeTruthy();

			const name = screen.getByRole('columnheader', { name: /User/ });
			await fireEvent.click(within(name).getByRole('button'));
			await fireEvent.click(within(name).getByRole('button'));
			// Descending over all 25, so the first page holds the last names.
			expect(await screen.findByText('User 25')).toBeTruthy();
			expect(screen.queryByText('User 01')).toBeNull();
			expect(screen.getByText('Page 1 of 2')).toBeTruthy();
		});

		it('goes back to the first page when the search changes to a set of the same size', async () => {
			const all = Array.from({ length: 25 }, (_, i) => user(i + 1));
			server.use(
				http.get('/users', ({ response }) =>
					response(200).json({
						data: all,
						pagination: { page: 1, per_page: 200, total: 25, total_pages: 1 }
					})
				)
			);
			setTestUrl('/settings/users');
			render(UsersPage);
			await screen.findByText('User 01');
			await fireEvent.click(screen.getByRole('button', { name: 'Next' }));
			expect(screen.getByText('Page 2 of 2')).toBeTruthy();

			// Both searches match all 25 users.
			await fireEvent.input(screen.getByLabelText('Search'), { target: { value: 'user' } });
			expect(await screen.findByText('Page 1 of 2')).toBeTruthy();
		});
	});

	describe('content spaces', () => {
		const WS = '00000000-0000-0000-0000-000000000001';

		it('links each space and orders them by what is asked, in the URL', async () => {
			workspaceStore.select(makeWorkspace({ id: WS }));
			server.use(
				http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
				http.get('/workspaces/{id}/spaces', ({ response }) =>
					response(200).json([
						makeSpace({ id: 's-1', name: 'Marketing', updated_at: '2026-03-01T00:00:00Z' }),
						makeSpace({ id: 's-2', name: 'Finance', updated_at: '2026-01-01T00:00:00Z' })
					])
				),
				http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
				http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
			);
			setTestUrl('/content');
			render(ContentPage);
			const order = () =>
				screen
					.getAllByRole('link', { name: /Marketing|Finance/ })
					.map((l) => l.textContent?.trim());
			await screen.findByRole('link', { name: 'Finance' });
			expect(order()).toEqual(['Finance', 'Marketing']);
			expect(screen.getByRole('link', { name: 'Marketing' }).getAttribute('href')).toBe(
				'/content/spaces/s-1'
			);
			expect(screen.getByText('2 spaces')).toBeTruthy();

			const select = screen.getByLabelText('Sort by') as HTMLSelectElement;
			select.value = 'updated';
			await fireEvent.change(select);
			// Most recent first: Marketing was updated later.
			expect(order()).toEqual(['Marketing', 'Finance']);
			await waitFor(() => expect(testPage.url.searchParams.get('sort')).toBe('updated'));
		});

		it('runs the search of the URL on Back even when the box already holds that text', async () => {
			workspaceStore.select(makeWorkspace({ id: WS }));
			const asked: string[] = [];
			server.use(
				http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
				http.get('/workspaces/{id}/spaces', ({ response }) =>
					response(200).json([makeSpace({ id: 's-1', name: 'Marketing' })])
				),
				http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
				http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
				http.get('/workspaces/{id}/content/search', ({ request, response }) => {
					asked.push(new URL(request.url).searchParams.get('q') ?? '');
					return response(200).json([]);
				})
			);
			setTestUrl('/content?q=finance');
			render(ContentPage);
			await waitFor(() => expect(asked).toEqual(['finance']));

			const field = screen.getByLabelText('Search content');
			await fireEvent.input(field, { target: { value: 'marketing' } });
			await fireEvent.keyDown(field, { key: 'Enter' });
			await waitFor(() => expect(asked).toEqual(['finance', 'marketing']));

			// Typed again, not submitted: the box says what the URL is about to.
			await fireEvent.input(field, { target: { value: 'finance' } });
			setTestUrl('/content?q=finance');
			await waitFor(() => expect(asked).toEqual(['finance', 'marketing', 'finance']));
		});
	});
});
