import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import { http, server } from '../../../../test/server';
import {
	makeCatalogBinding,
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
		)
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
