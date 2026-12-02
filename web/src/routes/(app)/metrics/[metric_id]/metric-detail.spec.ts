import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { clearMetadataCache } from '$lib/metadata/client';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import { http, server } from '../../../../test/server';
import {
	makeCatalogBinding,
	makeMetadataCatalog,
	makeMe,
	makeSemanticMetric,
	makeSpace,
	makeWorkspace
} from '../../../../test/factories';
import { renderPage } from '../../../../test/render';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL('http://localhost/metrics/00000000-0000-0000-0000-0000000000a9'),
		params: { metric_id: '00000000-0000-0000-0000-0000000000a9' }
	}
}));

import MetricPage from './+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';

function serve(metric = makeSemanticMetric({ allowed_actions: ['view', 'update', 'certify'] })) {
	server.use(
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
		http.get('/workspaces/{id}/spaces', ({ response }) => response(200).json([makeSpace()])),
		http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
		http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
		http.get('/workspaces/{id}/semantic/metrics/{metric_id}', ({ response }) =>
			response(200).json(metric)
		),
		http.get('/workspaces/{id}/semantic/models', ({ response }) => response(200).json([])),
		http.get('/catalogs/{id}/bindings', ({ response }) =>
			response(200).json([makeCatalogBinding()])
		),
		http.get('/workspaces/{id}/semantic/metrics/{metric_id}/sql', ({ response }) =>
			response(200).json({ sql: 'SELECT 1', portable: true })
		),
		http.get('/workspaces/{id}/metadata/catalogs', ({ response }) => response(200).json([])),
		http.post('/audit/resolve', ({ response }) => response(200).json({}))
	);
}

// #1250: certifying is a click: its failure is said next to it and it can be repeated.
describe('metric detail certify', () => {
	beforeEach(() => workspaceStore.select(makeWorkspace({ id: WS })));

	it.each([
		[
			'an API error',
			() => HttpResponse.json({ code: 'forbidden', message: 'no' }, { status: 403 })
		],
		['a request that does not answer', () => HttpResponse.error()]
	])('says why certifying failed after %s, and certifies on the next try', async (_, fail) => {
		let failing = true;
		serve();
		server.use(
			http.patch('/workspaces/{id}/semantic/metrics/{metric_id}', ({ response }) =>
				failing
					? (fail() as never)
					: response(200).json(
							makeSemanticMetric({ certified: true, allowed_actions: ['view', 'certify'] })
						)
			)
		);
		renderPage(MetricPage, { me: makeMe(), url: '/metrics/x' });

		const certify = await screen.findByRole<HTMLButtonElement>('button', { name: 'Certify' });
		await fireEvent.click(certify);
		expect(await screen.findByRole('alert')).toBeTruthy();
		await waitFor(() => expect(certify.disabled).toBe(false));
		// The page and the metric stay.
		expect(screen.getByRole('heading', { name: 'Revenue' })).toBeTruthy();

		failing = false;
		await fireEvent.click(certify);
		await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
		expect(await screen.findByRole('button', { name: 'Remove certification' })).toBeTruthy();
	});
});

// #1251: who and where are shown by name, one batch for the page, with a safe fallback.
describe('metric detail names', () => {
	const OWNER = '00000000-0000-0000-0000-0000000000b1';
	const CERTIFIER = '00000000-0000-0000-0000-0000000000b2';
	const CATALOG = '00000000-0000-0000-0000-0000000000e2';

	beforeEach(() => {
		clearMetadataCache();
		workspaceStore.select(makeWorkspace({ id: WS }));
	});

	function serveNames(resolved: Record<string, { name: string }>, catalogs = true) {
		const asked: { users?: string[] }[] = [];
		serve(
			makeSemanticMetric({
				allowed_actions: ['view'],
				owner_user_id: OWNER,
				certified: true,
				certified_by: CERTIFIER,
				catalog_id: CATALOG
			})
		);
		server.use(
			http.post('/audit/resolve', async ({ request, response }) => {
				asked.push((await request.json()) as { users?: string[] });
				return response(200).json({ users: resolved });
			}),
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json(catalogs ? [makeMetadataCatalog({ id: CATALOG, name: 'lake' })] : [])
			)
		);
		return asked;
	}

	it('shows the owner, the certifier and the catalog by name, in one request', async () => {
		const asked = serveNames({ [OWNER]: { name: 'Ada' }, [CERTIFIER]: { name: 'Grace' } });
		renderPage(MetricPage, { me: makeMe(), url: '/metrics/x' });

		expect(await screen.findByText('Ada')).toBeTruthy();
		expect(screen.getByText('Grace')).toBeTruthy();
		const catalog = screen.getByRole('link', { name: 'lake' });
		expect(catalog.getAttribute('href')).toBe(`/catalogs/${CATALOG}`);
		expect(screen.queryByText(OWNER)).toBeNull();
		expect(asked).toHaveLength(1);
		expect(asked[0].users).toEqual([OWNER, CERTIFIER]);
	});

	it('says a person or catalog is unavailable instead of revealing anything', async () => {
		serveNames({ [OWNER]: { name: 'Ada' } }, false);
		renderPage(MetricPage, { me: makeMe(), url: '/metrics/x' });

		expect(await screen.findByText('Ada')).toBeTruthy();
		// The certifier and the catalog are not visible to this caller.
		expect(await screen.findAllByText('Unavailable')).toHaveLength(2);
		expect(screen.getByText(CERTIFIER)).toBeTruthy();
		expect(screen.queryByRole('link', { name: 'lake' })).toBeNull();
	});

	// Certifying changes who certified it, and that person needs a name too.
	it('names the certifier after certifying', async () => {
		serve(
			makeSemanticMetric({
				allowed_actions: ['view', 'update', 'certify'],
				owner_user_id: OWNER,
				catalog_id: CATALOG
			})
		);
		server.use(
			http.post('/audit/resolve', async ({ request, response }) => {
				const body = (await request.json()) as { users?: string[] };
				return response(200).json({
					users: body.users?.includes(CERTIFIER) ? { [CERTIFIER]: { name: 'Grace' } } : {}
				});
			}),
			http.patch('/workspaces/{id}/semantic/metrics/{metric_id}', ({ response }) =>
				response(200).json(
					makeSemanticMetric({
						certified: true,
						certified_by: CERTIFIER,
						owner_user_id: OWNER,
						catalog_id: CATALOG,
						allowed_actions: ['view', 'certify']
					})
				)
			)
		);
		renderPage(MetricPage, { me: makeMe(), url: '/metrics/x' });

		await fireEvent.click(await screen.findByRole('button', { name: 'Certify' }));

		expect(await screen.findByText('Grace')).toBeTruthy();
		expect(screen.queryByText(CERTIFIER)).toBeNull();
	});

	// The lookup the first load started may finish after the one certifying started.
	it('keeps the new certifier named when the first lookup answers last', async () => {
		let release!: () => void;
		const gate = new Promise<void>((resolve) => (release = resolve));
		serve(
			makeSemanticMetric({
				allowed_actions: ['view', 'update', 'certify'],
				owner_user_id: OWNER,
				catalog_id: CATALOG
			})
		);
		server.use(
			http.post('/audit/resolve', async ({ request, response }) => {
				const body = (await request.json()) as { users?: string[] };
				if (body.users?.includes(CERTIFIER)) {
					return response(200).json({ users: { [CERTIFIER]: { name: 'Grace' } } });
				}
				await gate;
				return response(200).json({ users: { [OWNER]: { name: 'Ada' } } });
			}),
			http.patch('/workspaces/{id}/semantic/metrics/{metric_id}', ({ response }) =>
				response(200).json(
					makeSemanticMetric({
						certified: true,
						certified_by: CERTIFIER,
						owner_user_id: OWNER,
						catalog_id: CATALOG,
						allowed_actions: ['view', 'certify']
					})
				)
			)
		);
		renderPage(MetricPage, { me: makeMe(), url: '/metrics/x' });

		await fireEvent.click(await screen.findByRole('button', { name: 'Certify' }));
		expect(await screen.findByText('Grace')).toBeTruthy();
		release();
		await new Promise((resolve) => setTimeout(resolve, 50));

		expect(screen.getByText('Grace')).toBeTruthy();
		expect(screen.queryByText(CERTIFIER)).toBeNull();
	});

	it('copies the id of a named resource', async () => {
		serveNames({ [OWNER]: { name: 'Ada' }, [CERTIFIER]: { name: 'Grace' } });
		renderPage(MetricPage, { me: makeMe(), url: '/metrics/x' });
		await screen.findByText('Ada');

		expect(screen.getAllByRole('button', { name: 'Copy id' }).length).toBe(3);
	});
});
