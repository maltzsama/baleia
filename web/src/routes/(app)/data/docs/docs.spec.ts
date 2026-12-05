import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../../test/server';
import { clearMetadataCache } from '#lib/metadata/client.js';
import { makeMetadataCatalog, makeWorkspace } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';

const goto = vi.hoisted(() => vi.fn());
vi.mock('$app/navigation', () => ({ goto }));

import DocsPage from './+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const CATALOG = '00000000-0000-0000-0000-0000000000a2';

function doc(column: string | null) {
	return {
		id: column ? 'd-col' : 'd-table',
		catalog_id: CATALOG,
		namespace: ['sales'],
		table: 'orders',
		column,
		description: 'Revenue notes',
		tags: [] as string[],
		updated_by: 'u',
		updated_at: '2026-01-01T00:00:00Z',
		score: 1
	};
}

// The catalog filter lists the catalog too; only the results name it as a label.
const namedLake = () => screen.queryAllByText('lake').filter((el) => el.tagName !== 'OPTION');

// #474: a column result opens the explorer on that column; a table result
// opens the table only.
describe('data docs', () => {
	beforeEach(() => {
		goto.mockReset();
		clearMetadataCache();
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([makeMetadataCatalog({ id: CATALOG, name: 'lake' })])
			),
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/semantic/tags', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/principals', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/semantic/docs/search', ({ response }) =>
				response(200).json([doc('order note'), doc(null)])
			)
		);
	});

	// #1251: a result names its catalog; a catalog the caller cannot see is unavailable.
	it('shows the catalog of a result by name', async () => {
		renderPage(DocsPage);
		await fireEvent.input(screen.getByLabelText('Search'), { target: { value: 'revenue' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));

		await screen.findAllByRole('button', { name: /sales\.orders/ });
		expect(namedLake()).toHaveLength(2);
		expect(screen.queryByText(CATALOG)).toBeNull();
	});

	it('keeps the id of a named catalog one click away', async () => {
		renderPage(DocsPage);
		await fireEvent.input(screen.getByLabelText('Search'), { target: { value: 'revenue' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));

		await screen.findAllByRole('button', { name: /sales\.orders/ });
		expect(namedLake()).toHaveLength(2);
		expect(screen.getAllByRole('button', { name: 'Copy id' })).toHaveLength(2);
	});

	it('says the catalog is unavailable when the caller cannot see it', async () => {
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) => response(200).json([]))
		);
		renderPage(DocsPage);
		await fireEvent.input(screen.getByLabelText('Search'), { target: { value: 'revenue' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));

		expect((await screen.findAllByText('Unavailable')).length).toBe(2);
		expect(screen.queryByText('lake')).toBeNull();
	});

	it.each([
		[0, 'order note'],
		[1, null]
	])('opens result %i with column %s', async (index, column) => {
		renderPage(DocsPage);
		await fireEvent.input(screen.getByLabelText('Search'), { target: { value: 'revenue' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));
		await waitFor(() =>
			expect(screen.getAllByRole('button', { name: /sales\.orders/ })).toHaveLength(2)
		);

		await fireEvent.click(screen.getAllByRole('button', { name: /sales\.orders/ })[index]);
		// The search itself also writes its filters to the URL (#1265).
		const opened = goto.mock.calls
			.map((call) => new URL(String(call[0]), 'http://localhost'))
			.filter((target) => target.pathname === '/data');
		expect(opened).toHaveLength(1);
		const url = opened[0];
		expect(url.searchParams.get('catalog')).toBe(CATALOG);
		expect(url.searchParams.get('table')).toBe('orders');
		expect(url.searchParams.get('column')).toBe(column);
	});
});

// #1245: Enter submits the search like its button.
describe('data docs search by keyboard', () => {
	it('searches on Enter', async () => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		const asked: (string | null)[] = [];
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) => response(200).json([])),
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/semantic/tags', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/principals', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/semantic/docs/search', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams.get('q'));
				return response(200).json([]);
			})
		);
		renderPage(DocsPage);
		const field = await screen.findByLabelText('Search');
		await fireEvent.input(field, { target: { value: 'revenue' } });
		await fireEvent.keyDown(field, { key: 'Enter' });

		await waitFor(() => expect(asked).toEqual(['revenue']));
	});
});

// #1273: with no text the page browses the newest documentation, and every
// filter works with or without text.
describe('data docs browsing', () => {
	const OWNER = '00000000-0000-0000-0000-0000000000b1';
	let asked: URLSearchParams[] = [];
	let pages: ReturnType<typeof doc>[][] = [];

	function numbered(count: number, from = 0) {
		return Array.from({ length: count }, (_, index) => ({
			...doc(null),
			id: `doc-${from + index}`,
			table: `table_${from + index}`,
			tags: index === 0 ? ['finance'] : []
		}));
	}

	beforeEach(() => {
		asked = [];
		pages = [[{ ...doc(null), tags: ['finance'] }]];
		clearMetadataCache();
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([makeMetadataCatalog({ id: CATALOG, name: 'lake' })])
			),
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/semantic/tags', ({ response }) =>
				response(200).json([{ tag: 'finance', count: 2 }])
			),
			http.get('/workspaces/{id}/principals', ({ response }) =>
				response(200).json([{ id: OWNER, name: 'Ana', kind: 'user' } as never])
			),
			http.get('/workspaces/{id}/semantic/docs/search', ({ request, response }) => {
				const params = new URL(request.url).searchParams;
				asked.push(params);
				const offset = Number(params.get('offset') ?? 0);
				return response(200).json(pages[offset === 0 ? 0 : 1] ?? []);
			})
		);
	});

	it('shows the newest documentation when the page opens, without any text', async () => {
		renderPage(DocsPage);

		expect(await screen.findByText('Recently updated documentation')).toBeTruthy();
		expect(await screen.findByRole('button', { name: /sales\.orders/ })).toBeTruthy();
		expect(asked).toHaveLength(1);
		expect(asked[0].get('q')).toBeNull();
		expect(asked[0].get('offset')).toBe('0');
	});

	it('says there is no documentation yet when a workspace has none', async () => {
		pages = [[]];
		renderPage(DocsPage);
		expect(await screen.findByText('No documentation yet')).toBeTruthy();
	});

	it.each([
		['Tag', 'finance', 'tag', 'finance'],
		['Owner', OWNER, 'owner_id', OWNER],
		['Catalog', CATALOG, 'catalog_id', CATALOG]
	])('filters by %s with no text', async (label, value, param, expected) => {
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.orders/ });
		await waitFor(() => expect(screen.getByRole('option', { name: /Ana/ })).toBeTruthy());

		await fireEvent.change(screen.getByLabelText(label), { target: { value } });

		await waitFor(() => expect(asked).toHaveLength(2));
		expect(asked[1].get(param)).toBe(expected);
		expect(asked[1].get('q')).toBeNull();
	});

	it('filters by certification with no text', async () => {
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.orders/ });

		await fireEvent.click(screen.getByLabelText('Certified only'));

		await waitFor(() => expect(asked).toHaveLength(2));
		expect(asked[1].get('certified')).toBe('true');
		expect(asked[1].get('q')).toBeNull();
	});

	it('combines a filter with text and goes back to browsing when the text is cleared', async () => {
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.orders/ });
		const field = screen.getByLabelText('Search');

		await fireEvent.input(field, { target: { value: 'revenue' } });
		await fireEvent.keyDown(field, { key: 'Enter' });
		await waitFor(() => expect(asked).toHaveLength(2));
		expect(asked[1].get('q')).toBe('revenue');
		expect(screen.queryByText('Recently updated documentation')).toBeNull();

		await fireEvent.input(field, { target: { value: '' } });
		await waitFor(() => expect(asked).toHaveLength(3));
		expect(asked[2].get('q')).toBeNull();
		expect(await screen.findByText('Recently updated documentation')).toBeTruthy();
	});

	it('opens a view filtered by the tag the person selects', async () => {
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.orders/ });

		await fireEvent.click(
			screen.getByRole('button', { name: 'Show documentation tagged "finance"' })
		);

		await waitFor(() => expect(asked).toHaveLength(2));
		expect(asked[1].get('tag')).toBe('finance');
		expect((screen.getByLabelText('Tag') as HTMLSelectElement).value).toBe('finance');
	});

	it('clears every filter and the text in one step', async () => {
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.orders/ });
		await fireEvent.click(screen.getByLabelText('Certified only'));
		await waitFor(() => expect(asked).toHaveLength(2));

		await fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));

		await waitFor(() => expect(asked).toHaveLength(3));
		expect(asked[2].get('certified')).toBeNull();
		expect(screen.queryByRole('button', { name: 'Clear filters' })).toBeNull();
	});

	it('asks for more text instead of searching one character', async () => {
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.orders/ });

		await fireEvent.input(screen.getByLabelText('Search'), { target: { value: 'r' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));

		expect(await screen.findByText('Search the documentation')).toBeTruthy();
		expect(asked).toHaveLength(1);
	});

	it('pages with load more and stops when a page is short', async () => {
		pages = [numbered(50), numbered(3, 50)];
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.table_0/ });

		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));

		expect(await screen.findByRole('button', { name: /sales\.table_52/ })).toBeTruthy();
		expect(asked[1].get('offset')).toBe('50');
		expect(screen.getByRole('button', { name: /sales\.table_0/ })).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull();
	});

	it('keeps the results and offers a retry when the next page fails', async () => {
		pages = [numbered(50)];
		let failing = true;
		server.use(
			http.get('/workspaces/{id}/semantic/docs/search', ({ request, response }) => {
				const params = new URL(request.url).searchParams;
				asked.push(params);
				if (params.get('offset') !== '0') {
					return failing
						? HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
						: response(200).json(numbered(1, 50));
				}
				return response(200).json(numbered(50));
			})
		);
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.table_0/ });

		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		const alert = await screen.findByRole('alert');
		expect(alert.textContent).toContain('Could not load more documentation');
		expect(screen.getByRole('button', { name: /sales\.table_0/ })).toBeTruthy();

		failing = false;
		await fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }));
		expect(await screen.findByRole('button', { name: /sales\.table_50/ })).toBeTruthy();
		expect(asked.at(-1)?.get('offset')).toBe('50');
	});

	it('says the filter options failed, keeps the results and retries them', async () => {
		let failing = true;
		server.use(
			http.get('/workspaces/{id}/semantic/tags', ({ response }) =>
				failing
					? HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
					: response(200).json([{ tag: 'finance', count: 2 }])
			)
		);
		renderPage(DocsPage);

		const alert = await screen.findByRole('alert');
		expect(alert.textContent).toContain('Could not load every filter option');
		expect(await screen.findByRole('button', { name: /sales\.orders/ })).toBeTruthy();

		failing = false;
		await fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }));
		expect(await screen.findByRole('option', { name: 'finance (2)' })).toBeTruthy();
		await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
		expect(screen.getByRole('button', { name: /sales\.orders/ })).toBeTruthy();
	});

	it('pages the search that is shown, not what is being typed meanwhile', async () => {
		pages = [numbered(50), numbered(2, 50)];
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.table_0/ });

		await fireEvent.input(screen.getByLabelText('Search'), { target: { value: 'revenue' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));

		await screen.findByRole('button', { name: /sales\.table_51/ });
		expect(asked[1].get('q')).toBeNull();
		expect(asked[1].get('offset')).toBe('50');
		expect(screen.getByRole('button', { name: /sales\.table_0/ })).toBeTruthy();
	});

	it('goes back to browsing when a too-short search is cleared', async () => {
		renderPage(DocsPage);
		await screen.findByRole('button', { name: /sales\.orders/ });
		const field = screen.getByLabelText('Search');

		await fireEvent.input(field, { target: { value: 'r' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));
		await screen.findByText('Search the documentation');

		await fireEvent.input(field, { target: { value: '' } });
		expect(await screen.findByRole('button', { name: /sales\.orders/ })).toBeTruthy();
		expect(screen.queryByText('Search the documentation')).toBeNull();
	});
});
