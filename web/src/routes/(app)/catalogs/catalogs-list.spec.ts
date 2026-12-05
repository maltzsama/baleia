import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('$app/state', async () => ({ page: (await import('../../../test/nav.svelte')).testPage }));
// The mocked navigation moves the mocked URL, as the router moves the real one.
vi.mock('$app/navigation', async () => {
	const { setTestUrl } = await import('../../../test/nav.svelte');
	return {
		goto: vi.fn(async (target: string | URL) => {
			const next = new URL(String(target), 'http://localhost');
			setTestUrl(`${next.pathname}${next.search}`);
		})
	};
});

import { http, server } from '../../../test/server';
import { makeCatalog, makeMe } from '../../../test/factories';
import { setTestUrl, testPage } from '../../../test/nav.svelte';
import { authStore } from '#lib/stores/auth.svelte.js';
import CatalogsPage from './+page.svelte';

const summary = (id: string, name: string) => ({
	...makeCatalog({ id, name }),
	origin: 'native',
	bindings: [],
	needs_attention: false,
	table_health: false,
	read_only: false
});

const asked: URLSearchParams[] = [];

// #1267: the catalog list is sorted and paged by the server, and its main item
// is a link.
describe('catalogs list (#1267)', () => {
	beforeEach(() => {
		asked.length = 0;
		setTestUrl('/catalogs');
		authStore.set(makeMe());
		server.use(http.get('/engines', ({ response }) => response(200).json([])));
	});

	it('links the name of a catalog to it', async () => {
		server.use(
			http.get('/catalogs', ({ response }) => response(200).json([summary('c-1', 'lake')]))
		);
		render(CatalogsPage);
		const link = await screen.findByRole('link', { name: 'lake' });
		expect(link.getAttribute('href')).toBe('/catalogs/c-1');
	});

	it('asks the server to sort, flips the order and keeps it in the URL', async () => {
		server.use(
			http.get('/catalogs', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams);
				return response(200).json([summary('c-1', 'lake')]);
			})
		);
		render(CatalogsPage);
		await screen.findByRole('link', { name: 'lake' });
		expect(asked[0].get('sort')).toBe('name');
		expect(asked[0].get('order')).toBe('asc');

		const provider = screen.getByRole('columnheader', { name: /Provider/ });
		await fireEvent.click(within(provider).getByRole('button'));
		await waitFor(() => expect(asked.at(-1)?.get('sort')).toBe('provider'));
		expect(asked.at(-1)?.get('order')).toBe('asc');
		expect(provider.getAttribute('aria-sort')).toBe('ascending');
		expect(testPage.url.searchParams.get('sort')).toBe('provider');

		await fireEvent.click(within(provider).getByRole('button'));
		await waitFor(() => expect(asked.at(-1)?.get('order')).toBe('desc'));
		expect(testPage.url.searchParams.get('dir')).toBe('desc');
	});

	it('opens in the order of the link and ignores a column it does not offer', async () => {
		server.use(
			http.get('/catalogs', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams);
				return response(200).json([summary('c-1', 'lake')]);
			})
		);
		setTestUrl('/catalogs?sort=metadata_synced_at&dir=desc');
		const { unmount } = render(CatalogsPage);
		await screen.findByRole('link', { name: 'lake' });
		expect(asked[0].get('sort')).toBe('metadata_synced_at');
		expect(asked[0].get('order')).toBe('desc');
		unmount();

		asked.length = 0;
		setTestUrl('/catalogs?sort=password&dir=desc');
		render(CatalogsPage);
		await screen.findByRole('link', { name: 'lake' });
		expect(asked[0].get('sort')).toBe('name');
		expect(asked[0].get('order')).toBe('asc');
	});

	it('pages the list from the server and appends the next page in order', async () => {
		const page = (from: number, size: number) =>
			Array.from({ length: size }, (_, i) => summary(`c-${from + i}`, `catalog ${from + i}`));
		server.use(
			http.get('/catalogs', ({ request, response }) => {
				const params = new URL(request.url).searchParams;
				asked.push(params);
				const offset = Number(params.get('offset') ?? 0);
				return response(200).json(offset === 0 ? page(0, 50) : page(50, 3));
			})
		);
		render(CatalogsPage);
		await screen.findByRole('link', { name: 'catalog 0' });
		expect(asked[0].get('limit')).toBe('50');
		expect(screen.getByText('50+ catalogs')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		await screen.findByRole('link', { name: 'catalog 52' });
		expect(asked.at(-1)?.get('offset')).toBe('50');
		expect(asked.at(-1)?.get('sort')).toBe('name');
		expect(screen.getByText('53 catalogs')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull();
	});

	it('asks for the next page after the rows it read, even when they repeat', async () => {
		const page = (from: number) =>
			Array.from({ length: 50 }, (_, i) => summary(`c-${from + i}`, `catalog ${from + i}`));
		server.use(
			http.get('/catalogs', ({ request, response }) => {
				const params = new URL(request.url).searchParams;
				asked.push(params);
				// Rows were inserted before the first page: the second one repeats it.
				return response(200).json(page(0));
			})
		);
		render(CatalogsPage);
		await screen.findByRole('link', { name: 'catalog 0' });
		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		await waitFor(() => expect(asked).toHaveLength(2));
		// The first extra page has landed once the button can be used again.
		await waitFor(() =>
			expect(
				(screen.getByRole('button', { name: 'Load more' }) as HTMLButtonElement).disabled
			).toBe(false)
		);
		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		await waitFor(() => expect(asked).toHaveLength(3));
		expect(asked.map((p) => p.get('offset'))).toEqual(['0', '50', '100']);
	});
});
