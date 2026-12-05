import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { authStore } from '#lib/stores/auth.svelte.js';
import { favorites, type Favorite } from '#lib/stores/favorites.svelte.js';
import type { components } from '#lib/api/schema.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../test/server';
import { makeExecution, makeMe, makeMetadataCatalog, makeWorkspace } from '../../../test/factories';
import { renderPage } from '../../../test/render';
import HomePage from './+page.svelte';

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

type Serve = {
	favorites?: Record<string, Favorite[]>;
	runs?: ReturnType<typeof makeExecution>[];
	failed?: ReturnType<typeof makeExecution>[];
	catalogs?: ReturnType<typeof makeMetadataCatalog>[];
	runsFail?: boolean;
	asked?: URLSearchParams[];
};

function serve(options: Serve = {}) {
	server.use(
		http.get('/workspaces/{id}/favorites', ({ params, response }) =>
			response(200).json({ data: options.favorites?.[params.id as string] ?? [] })
		),
		http.get('/workspaces/{id}/executions', ({ request, response }) => {
			const url = new URL(request.url);
			options.asked?.push(url.searchParams);
			if (options.runsFail && url.searchParams.get('status') !== 'failed') {
				return HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 });
			}
			const rows = url.searchParams.get('status') === 'failed' ? options.failed : options.runs;
			return response(200).json({ data: rows ?? [], next_cursor: null });
		}),
		http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
			response(200).json(options.catalogs ?? [makeMetadataCatalog()])
		)
	);
}

type Action = NonNullable<components['schemas']['Workspace']['allowed_actions']>[number];

function mount(allowed: Action[] = ['run', 'create_space'], workspaceId = W1) {
	workspaceStore.select(
		makeWorkspace({ id: workspaceId, name: 'Analytics', allowed_actions: allowed })
	);
	return renderPage(HomePage, { me: makeMe({ id: ME }) });
}

describe('home page (#1213)', () => {
	beforeEach(() => authStore.set(makeMe({ id: ME })));
	afterEach(() => {
		cleanup();
		favorites.clear();
	});

	it('shows the favorites, the recent runs and the failed runs of the person', async () => {
		const asked: URLSearchParams[] = [];
		serve({
			favorites: { [W1]: [table, query] },
			runs: [makeExecution({ id: 'e1', sql: 'SELECT 1\nFROM x' })],
			failed: [makeExecution({ id: 'e2', status: 'failed', sql: 'SELECT boom' })],
			asked
		});
		mount();

		const favoritesSection = await screen.findByRole('region', { name: 'Favorites' });
		const links = await within(favoritesSection).findAllByRole('link');
		expect(links.map((a) => a.textContent)).toEqual(['orders', 'Revenue by month']);
		const tableUrl = new URL(links[0].getAttribute('href') ?? '', 'http://x');
		expect(tableUrl.pathname).toBe('/data');
		expect(tableUrl.searchParams.getAll('ns')).toEqual(['sales']);
		expect(tableUrl.searchParams.get('table')).toBe('orders');
		expect(links[1].getAttribute('href')).toBe(`/sql/q/${query.resource_id}`);

		expect(await screen.findByRole('link', { name: /SELECT 1/ })).toBeTruthy();
		expect(await screen.findByRole('link', { name: /SELECT boom/ })).toBeTruthy();
		// The link is named by what it shows (WCAG 2.5.3), never by a label of its own.
		const run = screen.getByRole('link', { name: /SELECT 1/ });
		expect(run.hasAttribute('aria-label')).toBe(false);
		// Only the person's own runs, the failed list narrowed by status.
		await waitFor(() => expect(asked.length).toBe(2));
		expect(asked.every((q) => q.get('user_id') === ME)).toBe(true);
		expect(asked.some((q) => q.get('status') === 'failed')).toBe(true);
		expect(asked.some((q) => q.get('status') === null)).toBe(true);
	});

	it('loads each section on its own: one failing does not hide the others', async () => {
		serve({ favorites: { [W1]: [query] }, runsFail: true, failed: [] });
		mount();
		expect(await screen.findByText('Revenue by month')).toBeTruthy();
		expect(await screen.findByText('Could not load your recent queries')).toBeTruthy();
		expect(await screen.findByText('None of your runs has failed.')).toBeTruthy();
	});

	it('retries a section that failed without reloading the page', async () => {
		let calls = 0;
		server.use(
			http.get('/workspaces/{id}/favorites', ({ response }) => response(200).json({ data: [] })),
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([makeMetadataCatalog()])
			),
			http.get('/workspaces/{id}/executions', ({ request, response }) => {
				if (new URL(request.url).searchParams.get('status') === 'failed') {
					return response(200).json({ data: [], next_cursor: null });
				}
				calls++;
				if (calls === 1)
					return HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 });
				return response(200).json({
					data: [makeExecution({ sql: 'SELECT 7' })],
					next_cursor: null
				});
			})
		);
		mount();
		const section = (await screen.findByText('Could not load your recent queries')).closest(
			'section'
		)!;
		await fireEvent.click(within(section).getByRole('button', { name: /try again/i }));
		expect(await screen.findByRole('link', { name: /SELECT 7/ })).toBeTruthy();
	});

	it('says what each empty section is', async () => {
		serve({ favorites: {}, runs: [], failed: [] });
		mount();
		expect(await screen.findByText('No favorites yet')).toBeTruthy();
		expect(await screen.findByText('You have not run a query in this workspace yet.')).toBeTruthy();
		expect(await screen.findByText('None of your runs has failed.')).toBeTruthy();
	});

	it('guides setup with only the steps this person may take', async () => {
		serve({ runs: [], catalogs: [] });
		mount(['run']);
		const steps = await screen.findByRole('region', { name: 'Getting started' });
		expect(within(steps).getByRole('link', { name: 'Connect a data source' })).toBeTruthy();
		expect(within(steps).getByRole('link', { name: 'Run your first query' })).toBeTruthy();
		// Nothing to look at until a catalog is granted.
		expect(within(steps).queryByRole('link', { name: 'Look at your data' })).toBeNull();
		cleanup();

		authStore.set(makeMe({ id: ME, global_actions: [] }));
		serve({ runs: [], catalogs: [] });
		workspaceStore.select(makeWorkspace({ id: W1, allowed_actions: [] }));
		renderPage(HomePage, { me: makeMe({ id: ME, global_actions: [] }) });
		await screen.findByText('You have not run a query in this workspace yet.');
		// A viewer who can neither connect nor run has nothing to be told to do.
		expect(screen.queryByRole('region', { name: 'Getting started' })).toBeNull();
	});

	it('leaves setup out once the workspace has data and the person has run something', async () => {
		serve({ runs: [makeExecution()], catalogs: [makeMetadataCatalog()] });
		mount();
		await screen.findByRole('link', { name: /SELECT/ });
		expect(screen.queryByRole('region', { name: 'Getting started' })).toBeNull();
	});

	it('never shows the items of the previous workspace after a switch', async () => {
		serve({
			favorites: { [W1]: [query], [W2]: [table] },
			runs: [makeExecution({ sql: 'SELECT in_first' })]
		});
		mount();
		expect(await screen.findByText('Revenue by month')).toBeTruthy();
		expect(await screen.findByRole('link', { name: /SELECT in_first/ })).toBeTruthy();

		server.use(
			http.get('/workspaces/{id}/executions', ({ request, response }) =>
				new URL(request.url).searchParams.get('status') === 'failed'
					? response(200).json({ data: [], next_cursor: null })
					: response(200).json({
							data: [makeExecution({ sql: 'SELECT in_second' })],
							next_cursor: null
						})
			)
		);
		workspaceStore.select(makeWorkspace({ id: W2, name: 'Finance', allowed_actions: ['run'] }));
		expect(await screen.findByText('orders')).toBeTruthy();
		expect(await screen.findByRole('link', { name: /SELECT in_second/ })).toBeTruthy();
		expect(screen.queryByText('Revenue by month')).toBeNull();
		expect(screen.queryByRole('link', { name: /SELECT in_first/ })).toBeNull();
	});

	it('keeps the setup steps when only the recent runs fail to load', async () => {
		serve({ catalogs: [], runsFail: true, failed: [] });
		mount(['run']);
		const steps = await screen.findByRole('region', { name: 'Getting started' });
		expect(within(steps).getByRole('link', { name: 'Connect a data source' })).toBeTruthy();
		expect(await screen.findByText('Could not load your recent queries')).toBeTruthy();
	});
});
