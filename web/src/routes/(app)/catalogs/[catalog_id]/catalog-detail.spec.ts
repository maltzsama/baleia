import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { tick } from 'svelte';
import { beforeEach, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import * as catalogs from '$lib/catalogs/admin';
import { makeCatalog, makeCatalogBinding } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import { http, server } from '../../../../test/server';
import CatalogDetailPage from './+page.svelte';

const OLD = '00000000-0000-0000-0000-0000000000e2';
const CURRENT = '00000000-0000-0000-0000-0000000000e9';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', async () => {
	const { SvelteURL } = await import('svelte/reactivity');
	const url = new SvelteURL('http://localhost/catalogs/');
	return {
		page: {
			url,
			get params() {
				return { catalog_id: url.pathname.split('/')[2] };
			}
		}
	};
});

function summary(id: string) {
	return {
		...makeCatalog({ id, name: id === OLD ? 'old catalog' : 'current catalog' }),
		origin: 'source' as const,
		allowed_actions: ['view', 'grant'] as ('view' | 'grant')[],
		bindings: [],
		needs_attention: false,
		table_health: false,
		read_only: false
	};
}

beforeEach(() => {
	page.url.pathname = `/catalogs/${OLD}`;
	page.url.search = '';
	server.use(
		http.get('/catalogs/{catalog_id}', ({ params, response }) =>
			response(200).json(summary(params.catalog_id))
		),
		http.get('/engines', ({ response }) => response(200).json([])),
		http.get('/catalogs/{id}/bindings', ({ response }) => response(200).json([])),
		http.get('/catalogs/{catalog_id}/metadata/sync-runs', ({ response }) => response(200).json([])),
		http.get('/catalogs/{catalog_id}/grants', ({ response }) => response(200).json([])),
		http.get('/catalogs/{catalog_id}/impact', ({ response }) =>
			response(200).json({
				bindings: 0,
				grants: 0,
				saved_queries_targeting: 0,
				metrics: 0,
				docs: 0,
				running_executions: 0
			})
		),
		http.get('/catalog-grants', ({ response }) => response(200).json([])),
		http.get('/workspaces', ({ response }) => response(200).json([]))
	);
});

it('keeps the current catalog when an earlier catalog loads last', async () => {
	let release = () => {};
	const oldResponse = new Promise<void>((resolve) => (release = resolve));
	server.use(
		http.get('/catalogs/{catalog_id}', async ({ params, response }) => {
			if (params.catalog_id === OLD) await oldResponse;
			return response(200).json(summary(params.catalog_id));
		})
	);
	const get = vi.spyOn(catalogs, 'getCatalog');
	try {
		renderPage(CatalogDetailPage);
		await waitFor(() => expect(get).toHaveBeenCalledWith(OLD));
		page.url.pathname = `/catalogs/${CURRENT}`;
		await screen.findByRole('heading', { name: 'current catalog' });
		release();
		await get.mock.results[0].value;
		await tick();
		expect(screen.queryByRole('heading', { name: 'old catalog' })).toBeNull();
		expect(screen.getByRole('heading', { name: 'current catalog' })).toBeTruthy();
	} finally {
		release();
		get.mockRestore();
	}
});

it('drops the previous bindings and confirmation when the next catalog fails to load its bindings', async () => {
	page.url.search = '?tab=bindings';
	let release = () => {};
	const currentBindings = new Promise<void>((resolve) => (release = resolve));
	server.use(
		http.get('/catalogs/{id}/bindings', async ({ params, response }) => {
			if (params.id === OLD) {
				return response(200).json([
					makeCatalogBinding({ engine_catalog_name: 'old binding', mode: 'adopted' })
				]);
			}
			await currentBindings;
			return HttpResponse.json(
				{ code: 'service_unavailable', message: 'unavailable' },
				{ status: 503 }
			);
		})
	);
	try {
		renderPage(CatalogDetailPage);
		await screen.findByText('old binding');
		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		await screen.findByRole('dialog', { name: 'Delete catalog' });
		page.url.pathname = `/catalogs/${CURRENT}`;
		await tick();
		expect(screen.queryByRole('dialog', { name: 'Delete catalog' })).toBeNull();
		expect(screen.queryByText('old binding')).toBeNull();
		release();
		await screen.findByText('Could not load the catalog');
		expect(screen.queryByText('old binding')).toBeNull();
		expect(screen.queryByRole('button', { name: 'Add binding' })).toBeNull();
	} finally {
		release();
	}
});
