import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { tick } from 'svelte';
import { describe, expect, it, vi } from 'vitest';
import { authStore } from '#lib/stores/auth.svelte.js';
import * as catalogs from '#lib/catalogs/admin.js';
import { http, server } from '../../../test/server';
import { makeCatalog, makeMe } from '../../../test/factories';
import CatalogsPage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/catalogs'), params: {} }
}));

const summary = (overrides: Parameters<typeof makeCatalog>[0]) => ({
	...makeCatalog(overrides),
	origin: 'native',
	bindings: [],
	needs_attention: false,
	table_health: false,
	read_only: false
});

describe('catalogs page', () => {
	// #454: the list labels every metadata sync state, and "never" is not green.
	it('labels a catalog that never synced', async () => {
		server.use(
			http.get('/catalogs', ({ response }) =>
				response(200).json([
					summary({ id: 'c1', name: 'fresh', metadata_sync_status: 'never' }),
					summary({ id: 'c2', name: 'done', metadata_sync_status: 'finished' })
				])
			),
			http.get('/engines', ({ response }) => response(200).json([]))
		);
		render(CatalogsPage);

		expect(await screen.findByText('Never synced')).toBeTruthy();
		expect(screen.getByText('Synced')).toBeTruthy();
		expect(screen.queryByText('never')).toBeNull();
	});

	// #1084: the page headline and the catalog copy are localized; a raw engine
	// message is never shown, and the load is retryable.
	it('shows a retryable, catalog-backed error when the list fails', async () => {
		server.use(
			http.get('/catalogs', () =>
				HttpResponse.json(
					{ code: 'service_unavailable', message: 'trino coordinator unreachable' },
					{ status: 503 }
				)
			),
			http.get('/engines', ({ response }) => response(200).json([]))
		);
		render(CatalogsPage);

		expect(await screen.findByText('Could not load catalogs')).toBeTruthy();
		expect(screen.getByText('The service is unavailable.')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy();
		expect(screen.queryByText(/trino coordinator unreachable/)).toBeNull();
	});
});

// #476: an install with no catalog shows the next step; filters that match
// nothing offer to clear them instead.
describe('catalogs page empty states', () => {
	it('points to connections when there is no catalog', async () => {
		authStore.set(makeMe());
		server.use(
			http.get('/catalogs', ({ response }) => response(200).json([])),
			http.get('/engines', ({ response }) => response(200).json([]))
		);
		render(CatalogsPage);

		expect(await screen.findByText('No catalogs yet')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Go to connections' })).toBeTruthy();
	});

	it('clears filters that match nothing', async () => {
		server.use(
			http.get('/catalogs', ({ request, response }) =>
				response(200).json(
					new URL(request.url).searchParams.get('attention')
						? []
						: [summary({ id: 'c1', name: 'lake' })]
				)
			),
			http.get('/engines', ({ response }) => response(200).json([]))
		);
		render(CatalogsPage);
		expect(await screen.findByText('lake')).toBeTruthy();

		await fireEvent.click(screen.getByRole('checkbox'));
		expect(await screen.findByText('No catalog matches these filters')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
		expect(await screen.findByText('lake')).toBeTruthy();
	});
});

// #1167: a slower load for an earlier filter must not replace the newer one.
describe('catalogs page overlapping loads', () => {
	it('lets only the latest load update the list', async () => {
		let release = () => {};
		const first = new Promise<void>((resolve) => (release = resolve));
		let calls = 0;
		server.use(
			http.get('/catalogs', async ({ response }) => {
				if (++calls === 1) {
					await first;
					return response(200).json([summary({ id: 'c1', name: 'old result' })]);
				}
				return response(200).json([summary({ id: 'c2', name: 'new result' })]);
			}),
			http.get('/engines', ({ response }) => response(200).json([]))
		);
		const list = vi.spyOn(catalogs, 'listCatalogs');
		try {
			render(CatalogsPage);
			await waitFor(() => expect(list).toHaveBeenCalledTimes(1));

			await fireEvent.click(screen.getByRole('checkbox'));
			expect(await screen.findByText('new result')).toBeTruthy();

			// The earlier request finishes last and must change nothing.
			release();
			await list.mock.results[0].value;
			// Let the component's own continuation and DOM flush run.
			await tick();
			await new Promise((resolve) => setTimeout(resolve, 0));
			await tick();
			expect(screen.queryByText('old result')).toBeNull();
			expect(screen.getByText('new result')).toBeTruthy();
		} finally {
			release();
			list.mockRestore();
		}
	});
});

// #1245: Enter applies the search, and what the page says follows the filters
// that were applied, not the ones typed.
describe('catalogs page filters', () => {
	it('applies the search on Enter and words the empty state by what was applied', async () => {
		const asked: (string | null)[] = [];
		server.use(
			http.get('/catalogs', ({ request, response }) => {
				const q = new URL(request.url).searchParams.get('q');
				asked.push(q);
				return response(200).json([]);
			}),
			http.get('/engines', ({ response }) => response(200).json([]))
		);
		render(CatalogsPage);
		expect(await screen.findByText('No catalogs yet')).toBeTruthy();

		const field = screen.getByLabelText('Search');
		await fireEvent.input(field, { target: { value: 'lake' } });
		// Typed, not applied: nothing is requested and the message does not change.
		expect(screen.getByText('No catalogs yet')).toBeTruthy();
		expect(asked).toEqual([null]);

		await fireEvent.keyDown(field, { key: 'Enter' });
		expect(await screen.findByText('No catalog matches these filters')).toBeTruthy();
		expect(asked).toEqual([null, 'lake']);
	});
});
