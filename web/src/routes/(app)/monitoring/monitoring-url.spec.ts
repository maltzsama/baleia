import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse, http as mswHttp } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('$app/state', async () => ({ page: (await import('../../../test/nav.svelte')).testPage }));
// The mocked navigation moves the mocked URL, as the router moves the real one.
vi.mock('$app/navigation', async () => {
	const { setTestUrl } = await import('../../../test/nav.svelte');
	return {
		goto: vi.fn(async (target: string | URL) => {
			const next = new URL(String(target), 'http://localhost');
			setTestUrl(`${next.pathname}${next.search}`);
		})
	};
});

import { goto } from '$app/navigation';
import { http, server } from '../../../test/server';
import { makeMe, makeWorkspace } from '../../../test/factories';
import { setTestUrl, testPage } from '../../../test/nav.svelte';
import { authStore } from '$lib/stores/auth.svelte';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import MonitoringPage from './+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const A = '00000000-0000-0000-0000-0000000000a1';
const B = '00000000-0000-0000-0000-0000000000b2';

const seen: { engine: string; state: string | null; q: string | null }[] = [];

// #1265: the view is in the URL, so a reload, a shared link and Back restore it.
describe('monitoring view in the URL (#1265)', () => {
	beforeEach(() => {
		seen.length = 0;
		vi.mocked(goto).mockClear();
		setTestUrl('/monitoring');
		authStore.set(makeMe());
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/monitoring/engines', ({ response }) =>
				response(200).json([
					{ id: A, name: 'engine-a', kind: 'trino', class: 'federated' },
					{ id: B, name: 'engine-b', kind: 'trino', class: 'federated' }
				])
			),
			http.get('/engines/{id}/monitoring/cluster', ({ response }) =>
				response(200).json({ series: [] })
			),
			http.get('/engines/{id}/queues', ({ params, response }) =>
				response(200).json({ engine_id: String(params.id), classes: [] })
			),
			http.get('/engines/{id}/monitoring/queries', ({ params, request, response }) => {
				const url = new URL(request.url);
				seen.push({
					engine: String(params.id),
					state: url.searchParams.get('state'),
					q: url.searchParams.get('q')
				});
				return response(200).json({ items: [] });
			}),
			mswHttp.get(
				'/api/v1/engines/:id/monitoring/events',
				() =>
					new HttpResponse(new ReadableStream({ start() {} }), {
						status: 200,
						headers: { 'Content-Type': 'text/event-stream' }
					})
			)
		);
	});

	it('opens on the engine, tab and filters of the link', async () => {
		setTestUrl(`/monitoring?engine=${B}&tab=queries&state=failed&q=orders`);
		render(MonitoringPage);
		await waitFor(() => expect(seen.length).toBeGreaterThan(0));
		expect(seen[0]).toEqual({ engine: B, state: 'failed', q: 'orders' });
		expect(screen.getByRole('tab', { name: 'Queries' }).getAttribute('aria-selected')).toBe('true');
	});

	it('falls back for values it does not know', async () => {
		setTestUrl(`/monitoring?engine=gone&tab=bogus&state=bogus&scope=bogus`);
		render(MonitoringPage);
		await waitFor(() =>
			expect(screen.getByRole('tab', { name: 'Cluster' }).getAttribute('aria-selected')).toBe(
				'true'
			)
		);
		const select = (await screen.findByLabelText('Engine')) as HTMLSelectElement;
		expect(select.value).toBe(A);
	});

	it('adds a history entry for a tab and replaces it for a filter, keeping other parameters', async () => {
		setTestUrl(`/monitoring?ws=${WS}`);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await waitFor(() => expect(goto).toHaveBeenCalled());
		const [tabTarget, tabOptions] = vi.mocked(goto).mock.calls[0];
		expect(String(tabTarget)).toContain('tab=queries');
		expect(String(tabTarget)).toContain(`ws=${WS}`);
		expect(tabOptions).toMatchObject({ replaceState: false });

		vi.mocked(goto).mockClear();
		await fireEvent.input(await screen.findByLabelText('SQL contains'), {
			target: { value: 'orders' }
		});
		// Typing does not write the URL: only the applied search does.
		expect(goto).not.toHaveBeenCalled();
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));
		await waitFor(() => expect(goto).toHaveBeenCalledTimes(1));
		const [filterTarget, filterOptions] = vi.mocked(goto).mock.calls[0];
		expect(String(filterTarget)).toContain('q=orders');
		expect(filterOptions).toMatchObject({ replaceState: true });
	});

	it('follows Back and Forward to another view', async () => {
		setTestUrl('/monitoring?tab=queries');
		render(MonitoringPage);
		await waitFor(() => expect(seen.length).toBeGreaterThan(0));

		setTestUrl('/monitoring?tab=queries&state=running');
		await waitFor(() => expect(seen.some((call) => call.state === 'running')).toBe(true));
		expect((screen.getByLabelText('State') as HTMLSelectElement).value).toBe('running');

		setTestUrl('/monitoring');
		await waitFor(() =>
			expect(screen.getByRole('tab', { name: 'Cluster' }).getAttribute('aria-selected')).toBe(
				'true'
			)
		);
		expect(testPage.url.search).toBe('');
	});

	it('writes what was applied, not text typed since', async () => {
		setTestUrl('/monitoring?tab=queries&q=orders');
		render(MonitoringPage);
		await waitFor(() => expect(seen.length).toBeGreaterThan(0));
		await fireEvent.input(await screen.findByLabelText('SQL contains'), {
			target: { value: 'customers' }
		});
		await fireEvent.click(screen.getByRole('tab', { name: 'Iceberg health' }));
		await waitFor(() => expect(testPage.url.searchParams.get('tab')).toBe('tables'));
		expect(testPage.url.searchParams.get('q')).toBe('orders');
	});

	it('returns to the first engine when Back leaves the URL without one', async () => {
		setTestUrl(`/monitoring?engine=${B}`);
		render(MonitoringPage);
		const select = (await screen.findByLabelText('Engine')) as HTMLSelectElement;
		await waitFor(() => expect(select.value).toBe(B));

		setTestUrl('/monitoring');
		await waitFor(() => expect(select.value).toBe(A));
	});

	it('does not show everyone to someone who may not see it', async () => {
		authStore.set(makeMe({ global_actions: [] }));
		setTestUrl('/monitoring?tab=queries&scope=all');
		render(MonitoringPage);
		await waitFor(() => expect(seen.length).toBeGreaterThan(0));
		expect(screen.queryByRole('option', { name: 'Everyone' })).toBeNull();
	});
});
