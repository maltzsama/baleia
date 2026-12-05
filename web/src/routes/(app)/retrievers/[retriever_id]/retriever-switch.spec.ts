import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { components } from '#lib/api/schema.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../../test/server';
import { makeMe, makeWorkspace } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';

const route = vi.hoisted(() => ({ params: null as null | Map<string, string> }));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/state', async () => {
	// A reactive map behind the params object, so a navigation re-runs the page's effects.
	const { SvelteMap } = await import('svelte/reactivity');
	const map = new SvelteMap<string, string>([['retriever_id', 'a']]);
	route.params = map;
	return {
		page: {
			url: new URL('http://localhost/retrievers/a'),
			params: new Proxy({}, { get: (_, key) => map.get(String(key)) })
		}
	};
});

import RetrieverPage from './+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const A = '00000000-0000-0000-0000-0000000000a1';
const B = '00000000-0000-0000-0000-0000000000b2';

function retriever(id: string, name: string) {
	return {
		id,
		name,
		workspace_id: WS,
		definition_sql: 'select 1',
		dest_catalog: 'lake',
		dest_namespace: 'sales',
		dest_table: 'orders',
		cron_schedule: '0 * * * *',
		status: 'active',
		allowed_actions: ['view', 'update', 'refresh']
	} as components['schemas']['Retriever'];
}

// A refresh that failed for one retriever must not be shown under the next one.
describe('retriever detail after switching retrievers', () => {
	beforeEach(() => {
		route.params?.set('retriever_id', A);
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([])
			),
			http.get('/workspaces/{id}/retrievers/{retriever_id}', ({ params, response }) =>
				response(200).json(
					params.retriever_id === A ? retriever(A, 'first') : retriever(B, 'second')
				)
			),
			http.get('/workspaces/{id}/retrievers/{retriever_id}/history', ({ response }) =>
				response(200).json({ data: [] })
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({ valid: true, next: [], min_interval_ok: true, time_zone: 'UTC' })
			),
			http.post('/workspaces/{id}/retrievers/{retriever_id}/refresh', () =>
				HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
			)
		);
	});

	it('clears the refresh error of the retriever that was left', async () => {
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/a' });
		await fireEvent.click(await screen.findByRole('button', { name: 'Refresh now' }));
		expect(await screen.findByRole('alert')).toBeTruthy();

		route.params?.set('retriever_id', B);

		expect(await screen.findByRole('heading', { name: 'second' })).toBeTruthy();
		await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
	});
	// The refresh of the retriever that was left must stop, and must not lock the next one.
	it('stops polling the retriever that was left and frees the refresh button', async () => {
		const historyCalls: string[] = [];
		server.use(
			http.post('/workspaces/{id}/retrievers/{retriever_id}/refresh', ({ response }) =>
				response(202).json({ status: 'running' } as never)
			),
			http.get('/workspaces/{id}/retrievers/{retriever_id}/history', ({ params, response }) => {
				historyCalls.push(String(params.retriever_id));
				return response(200).json({
					data: [
						{
							id: '00000000-0000-0000-0000-0000000000f1',
							retriever_id: String(params.retriever_id),
							refresh_type: 'full',
							status: 'running',
							started_at: '2026-10-01T12:00:00Z'
						}
					]
				} as never);
			})
		);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/a' });
		await fireEvent.click(await screen.findByRole('button', { name: 'Refresh now' }));
		await waitFor(() => expect(historyCalls.filter((id) => id === A).length).toBeGreaterThan(1));

		route.params?.set('retriever_id', B);
		await screen.findByRole('heading', { name: 'second' });
		const button = await screen.findByRole<HTMLButtonElement>('button', { name: 'Refresh now' });
		expect(button.disabled).toBe(false);

		const seen = historyCalls.filter((id) => id === A).length;
		await new Promise((resolve) => setTimeout(resolve, 1600));
		expect(historyCalls.filter((id) => id === A).length).toBe(seen);
	});
});
