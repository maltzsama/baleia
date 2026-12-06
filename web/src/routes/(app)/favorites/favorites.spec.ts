import { cleanup, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { authStore } from '#lib/stores/auth.svelte.js';
import { favorites, type Favorite } from '#lib/stores/favorites.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../test/server';
import { makeMe, makeWorkspace } from '../../../test/factories';
import { renderPage } from '../../../test/render';
import FavoritesPage from './+page.svelte';

const W1 = '00000000-0000-0000-0000-0000000000a1';
const W2 = '00000000-0000-0000-0000-0000000000a2';
const ME = '00000000-0000-0000-0000-000000000003';

const query: Favorite = {
	kind: 'saved_query',
	resource_id: '00000000-0000-0000-0000-0000000000b1',
	name: 'Revenue by month',
	space_id: '00000000-0000-0000-0000-0000000000d1',
	created_at: '2026-01-01T00:00:00Z'
};
const table: Favorite = {
	kind: 'table',
	resource_id: '00000000-0000-0000-0000-0000000000b2',
	name: 'orders',
	catalog_id: '00000000-0000-0000-0000-0000000000c1',
	namespace: ['sales'],
	created_at: '2026-01-02T00:00:00Z'
};

function serve(items: Record<string, Favorite[]> = {}) {
	server.use(
		http.get('/workspaces/{id}/favorites', ({ params, response }) =>
			response(200).json({ data: items[params.id] ?? [] })
		)
	);
}

function mount() {
	workspaceStore.select(makeWorkspace({ id: W1 }));
	return renderPage(FavoritesPage, { me: makeMe({ id: ME }) });
}

describe('Favorites page', () => {
	beforeEach(() => authStore.set(makeMe({ id: ME })));
	afterEach(() => {
		cleanup();
		favorites.clear();
	});

	it('links to starred tables and saved queries', async () => {
		serve({ [W1]: [table, query] });
		mount();

		const favoritesSection = await screen.findByRole('region', { name: 'Favorites' });
		const links = await within(favoritesSection).findAllByRole('link');
		expect(links.map((a) => a.textContent)).toEqual(['orders', 'Revenue by month']);
		const tableUrl = new URL(links[0].getAttribute('href') ?? '', 'http://x');
		expect(tableUrl.pathname).toBe('/data');
		expect(tableUrl.searchParams.getAll('ns')).toEqual(['sales']);
		expect(tableUrl.searchParams.get('table')).toBe('orders');
		expect(links[1].getAttribute('href')).toBe(`/sql/q/${query.resource_id}`);
	});

	it('shows an empty state when nothing is starred', async () => {
		serve();
		mount();
		expect(await screen.findByText('No favorites yet')).toBeTruthy();
	});

	it('shows only the selected workspace after switching', async () => {
		serve({ [W1]: [query], [W2]: [table] });
		mount();
		await screen.findByText(query.name);
		workspaceStore.select(makeWorkspace({ id: W2 }));
		await screen.findByText(table.name);
		expect(screen.queryByText(query.name)).toBeNull();
	});
});
