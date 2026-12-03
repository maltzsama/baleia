import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import { http, server } from '../../../../test/server';
import { clearMetadataCache } from '$lib/metadata/client';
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
		tags: [],
		updated_by: 'u',
		updated_at: '2026-01-01T00:00:00Z',
		score: 1
	};
}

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

		expect((await screen.findAllByText('lake')).length).toBe(2);
		expect(screen.queryByText(CATALOG)).toBeNull();
	});

	it('keeps the id of a named catalog one click away', async () => {
		renderPage(DocsPage);
		await fireEvent.input(screen.getByLabelText('Search'), { target: { value: 'revenue' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));

		await screen.findAllByText('lake');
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
