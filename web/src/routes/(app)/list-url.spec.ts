import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse, delay } from 'msw';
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

import { goto } from '$app/navigation';
import { http, server } from '../../test/server';
import {
	makeBindingSupport,
	makeConnection,
	makeEngine,
	makeMe,
	makeProvider,
	makeSemanticModel,
	makeSpace,
	makeWorkspace
} from '../../test/factories';
import { setTestUrl, testPage } from '../../test/nav.svelte';
import { authStore } from '$lib/stores/auth.svelte';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import ConnectionsPage from './connections/+page.svelte';
import EnginesPage from './engines/+page.svelte';
import MetricsPage from './metrics/+page.svelte';
import ModelsPage from './models/+page.svelte';
import DocsPage from './data/docs/+page.svelte';
import ContentPage from './content/+page.svelte';
import TrashPage from './content/trash/+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const SPACE = '00000000-0000-0000-0000-0000000000a5';

/** The URLs the page wrote, and how (replace or add). */
function writes() {
	return vi.mocked(goto).mock.calls.map(([target, options]) => ({
		url: new URL(String(target), 'http://localhost'),
		replace: (options as { replaceState?: boolean } | undefined)?.replaceState
	}));
}

function workspaceHandlers() {
	server.use(
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
		http.get('/workspaces/{id}/spaces', ({ response }) =>
			response(200).json([makeSpace({ id: SPACE })])
		),
		http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
		http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
	);
}

// #1265: the filters of each list are in the URL, so a reload or a shared link
// restores them, typing replaces the entry, and what is unknown falls back.
describe('list filters in the URL (#1265)', () => {
	beforeEach(() => {
		vi.mocked(goto).mockClear();
		setTestUrl('/');
		authStore.set(makeMe());
		workspaceStore.select(makeWorkspace({ id: WS }));
	});

	describe('connections', () => {
		beforeEach(() => {
			server.use(
				http.get('/catalog-connections', ({ response }) =>
					response(200).json([
						makeConnection({ id: '00000000-0000-0000-0000-0000000000e1', name: 'Warehouse' }),
						makeConnection({ id: '00000000-0000-0000-0000-0000000000e2', name: 'Reports' })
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

		it('opens on the search of the link', async () => {
			setTestUrl('/connections?q=ware');
			render(ConnectionsPage);
			expect(await screen.findByText('Warehouse')).toBeTruthy();
			expect(screen.queryByText('Reports')).toBeNull();
			expect(writes()).toEqual([]);
		});

		it('replaces the entry once typing pauses, and keeps other parameters', async () => {
			setTestUrl(`/connections?ws=${WS}`);
			render(ConnectionsPage);
			await screen.findByText('Warehouse');
			const field = screen.getByLabelText('Search by name, type or host…');
			await fireEvent.input(field, { target: { value: 'r' } });
			await fireEvent.input(field, { target: { value: 're' } });
			await fireEvent.input(field, { target: { value: 'rep' } });
			await waitFor(() => expect(writes()).toHaveLength(1));
			expect(writes()[0].replace).toBe(true);
			expect(writes()[0].url.searchParams.get('q')).toBe('rep');
			expect(writes()[0].url.searchParams.get('ws')).toBe(WS);
		});

		it('drops a type no connection has', async () => {
			setTestUrl('/connections?type=ghost');
			render(ConnectionsPage);
			expect(await screen.findByText('Warehouse')).toBeTruthy();
			await waitFor(() => expect(testPage.url.searchParams.get('type')).toBeNull());
		});

		it('keeps the type of a link when the list failed to load', async () => {
			server.use(
				http.get('/catalog-connections', () =>
					HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
				)
			);
			setTestUrl('/connections?type=testdb');
			render(ConnectionsPage);
			await screen.findByRole('button', { name: 'Try again' });
			await delay(350);
			expect(testPage.url.searchParams.get('type')).toBe('testdb');
		});

		it('follows Back to another search', async () => {
			setTestUrl('/connections?q=ware');
			render(ConnectionsPage);
			await screen.findByText('Warehouse');
			setTestUrl('/connections?q=rep');
			expect(await screen.findByText('Reports')).toBeTruthy();
			expect(screen.queryByText('Warehouse')).toBeNull();
		});
	});

	describe('engines', () => {
		beforeEach(() => {
			server.use(
				http.get('/engines', ({ response }) =>
					response(200).json([
						makeEngine({
							id: '00000000-0000-0000-0000-0000000000a1',
							name: 'trino-main',
							class: 'federated'
						}),
						makeEngine({
							id: '00000000-0000-0000-0000-0000000000a2',
							name: 'pg-analytics',
							kind: 'postgresql',
							class: 'direct'
						})
					])
				),
				http.get('/connection-providers', ({ response }) => response(200).json([]))
			);
		});

		it('opens on the filters of the link', async () => {
			setTestUrl('/engines?class=direct');
			render(EnginesPage);
			expect(await screen.findByText('pg-analytics')).toBeTruthy();
			expect(screen.queryByText('trino-main')).toBeNull();
		});

		it('ignores a value it does not offer', async () => {
			setTestUrl('/engines?class=bogus&health=bogus');
			render(EnginesPage);
			expect(await screen.findByText('pg-analytics')).toBeTruthy();
			expect(screen.getByText('trino-main')).toBeTruthy();
		});

		it('writes a filter the user picks', async () => {
			render(EnginesPage);
			await screen.findByText('trino-main');
			const select = screen.getByLabelText('Class') as HTMLSelectElement;
			select.value = 'direct';
			await fireEvent.change(select);
			await waitFor(() => expect(writes().at(-1)?.url.searchParams.get('class')).toBe('direct'));
			expect(writes().at(-1)?.replace).toBe(true);
		});
	});

	describe('metrics', () => {
		it('opens on the filters of the link and drops a space the workspace lacks', async () => {
			workspaceHandlers();
			const asked: URLSearchParams[] = [];
			server.use(
				http.get('/workspaces/{id}/semantic/metrics', ({ request, response }) => {
					asked.push(new URL(request.url).searchParams);
					return response(200).json([]);
				})
			);
			setTestUrl(`/metrics?q=rev&certified=yes&space=00000000-0000-0000-0000-00000000dead`);
			render(MetricsPage);
			await waitFor(() => expect(asked.length).toBeGreaterThan(0));
			expect(asked[0].get('q')).toBe('rev');
			expect(asked[0].get('certified')).toBe('true');
			expect(asked[0].get('space_id')).toBeNull();
			await waitFor(() => expect(testPage.url.searchParams.get('space')).toBeNull());
			expect(testPage.url.searchParams.get('q')).toBe('rev');
		});

		it('writes the filters when they are applied', async () => {
			workspaceHandlers();
			server.use(
				http.get('/workspaces/{id}/semantic/metrics', ({ response }) => response(200).json([]))
			);
			render(MetricsPage);
			const field = await screen.findByLabelText('Search');
			await fireEvent.input(field, { target: { value: 'revenue' } });
			// Typing alone does not write: the filters are applied on Enter or Apply.
			expect(writes()).toEqual([]);
			await fireEvent.keyDown(field, { key: 'Enter' });
			await waitFor(() => expect(testPage.url.searchParams.get('q')).toBe('revenue'));
		});
	});

	describe('models', () => {
		beforeEach(() => {
			workspaceHandlers();
			server.use(
				http.get('/workspaces/{id}/semantic/models', ({ response }) =>
					response(200).json([
						makeSemanticModel({ id: 'm1', slug: 'orders', label: 'Orders' }),
						makeSemanticModel({ id: 'm2', slug: 'users', label: 'Users' })
					])
				)
			);
		});

		it('opens on the search of the link', async () => {
			setTestUrl('/models?q=users');
			render(ModelsPage);
			expect(await screen.findByText('Users')).toBeTruthy();
			expect(screen.queryByText('Orders')).toBeNull();
		});

		it('replaces the entry once typing pauses', async () => {
			render(ModelsPage);
			await screen.findByText('Orders');
			const field = screen.getByLabelText('Search');
			await fireEvent.input(field, { target: { value: 'o' } });
			await fireEvent.input(field, { target: { value: 'or' } });
			await waitFor(() => expect(writes()).toHaveLength(1));
			expect(writes()[0].replace).toBe(true);
			expect(writes()[0].url.searchParams.get('q')).toBe('or');
		});
	});

	describe('data docs', () => {
		it('runs the search of the link', async () => {
			workspaceHandlers();
			const asked: URLSearchParams[] = [];
			server.use(
				http.get('/workspaces/{id}/metadata/catalogs', ({ response }) => response(200).json([])),
				http.get('/workspaces/{id}/semantic/tags', ({ response }) => response(200).json([])),
				http.get('/workspaces/{id}/principals', ({ response }) => response(200).json([])),
				http.get('/workspaces/{id}/semantic/docs/search', ({ request, response }) => {
					asked.push(new URL(request.url).searchParams);
					return response(200).json([]);
				})
			);
			setTestUrl('/data/docs?q=revenue&certified=1&tag=ghost');
			render(DocsPage);
			await waitFor(() => expect(asked.length).toBeGreaterThan(0));
			expect(asked[0].get('q')).toBe('revenue');
			expect(asked[0].get('certified')).toBe('true');
			// The tag list is one page of the workspace's tags, so a tag missing
			// from it is searched for, not dropped.
			expect(asked[0].get('tag')).toBe('ghost');
			expect((screen.getByLabelText('Tag') as HTMLSelectElement).value).toBe('ghost');
		});
	});

	describe('content search', () => {
		it('runs the search of the link and writes the next one', async () => {
			workspaceHandlers();
			const asked: string[] = [];
			server.use(
				http.get('/workspaces/{id}/content/search', ({ request, response }) => {
					asked.push(new URL(request.url).searchParams.get('q') ?? '');
					return response(200).json([]);
				})
			);
			setTestUrl('/content?q=orders');
			render(ContentPage);
			await waitFor(() => expect(asked).toEqual(['orders']));

			const field = screen.getByLabelText('Search content');
			await fireEvent.input(field, { target: { value: 'users' } });
			await fireEvent.keyDown(field, { key: 'Enter' });
			await waitFor(() => expect(testPage.url.searchParams.get('q')).toBe('users'));
			expect(writes().at(-1)?.replace).toBe(true);
		});

		it('keeps a search the URL cannot carry instead of emptying the box', async () => {
			workspaceHandlers();
			const asked: string[] = [];
			server.use(
				http.get('/workspaces/{id}/content/search', ({ request, response }) => {
					asked.push(new URL(request.url).searchParams.get('q') ?? '');
					return response(200).json([]);
				})
			);
			render(ContentPage);
			const long = 'x'.repeat(250);
			const field = await screen.findByLabelText('Search content');
			await fireEvent.input(field, { target: { value: long } });
			await fireEvent.keyDown(field, { key: 'Enter' });
			await waitFor(() => expect(asked).toEqual([long]));
			await delay(50);
			expect((field as HTMLInputElement).value).toBe(long);
			expect(testPage.url.searchParams.get('q')).toBeNull();
		});
	});

	describe('trash', () => {
		it('opens on the kind of the link', async () => {
			workspaceHandlers();
			const asked: (string | null)[] = [];
			server.use(
				http.get('/workspaces/{id}/trash', ({ request, response }) => {
					asked.push(new URL(request.url).searchParams.get('entity_type'));
					return response(200).json([]);
				})
			);
			setTestUrl('/content/trash?kind=semantic_metric');
			render(TrashPage);
			await waitFor(() => expect(asked).toEqual(['semantic_metric']));
		});

		it('ignores a kind it cannot restore', async () => {
			workspaceHandlers();
			const asked: (string | null)[] = [];
			server.use(
				http.get('/workspaces/{id}/trash', ({ request, response }) => {
					asked.push(new URL(request.url).searchParams.get('entity_type'));
					return response(200).json([]);
				})
			);
			setTestUrl('/content/trash?kind=folder');
			render(TrashPage);
			await waitFor(() => expect(asked).toEqual([null]));
		});
	});
});
