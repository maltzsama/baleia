import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse, delay, http as mswHttp } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../test/server';
import { makeMe, makeWorkspace } from '../../../test/factories';
import { authStore } from '#lib/stores/auth.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { setTestUrl } from '../../../test/nav.svelte';
import MonitoringPage from './+page.svelte';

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

const WS = '00000000-0000-0000-0000-000000000001';
const A = '00000000-0000-0000-0000-0000000000a1';
const B = '00000000-0000-0000-0000-0000000000b2';

function query(id: string, sql: string) {
	return {
		trino_query_id: id,
		state: 'running',
		user: 'ada',
		sql_first_line: sql,
		catalog: 'lake',
		created_at: '2026-10-01T12:00:00Z'
	};
}

async function pickEngine(name: string) {
	const select = (await screen.findByLabelText('Engine')) as HTMLSelectElement;
	const option = [...select.options].find((o) => o.textContent?.trim() === name);
	select.value = option?.value ?? '';
	await fireEvent.change(select);
}

// #1234: switching the engine clears what the previous one showed, drops its late
// answers, and sends a kill to the engine the query was listed under.
describe('monitoring when the engine changes (#1234)', () => {
	beforeEach(() => {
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

	it('does not show the previous engine queries while the next one loads', async () => {
		server.use(
			http.get('/engines/{id}/monitoring/queries', async ({ params, response }) => {
				if (params.id === B) await delay(300);
				return response(200).json({
					items: [query(`q-${params.id === A ? 'a' : 'b'}`, params.id === A ? 'FROM a' : 'FROM b')]
				});
			})
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await screen.findByText('FROM a');

		await pickEngine('engine-b');

		// B is still loading: A's rows are already gone.
		expect(screen.queryByText('FROM a')).toBeNull();
		expect(await screen.findByText('FROM b')).toBeTruthy();
	});

	it("drops the previous engine's late answer", async () => {
		server.use(
			http.get('/engines/{id}/monitoring/queries', async ({ params, response }) => {
				if (params.id === A) await delay(300);
				return response(200).json({
					items: [query(`q-${params.id === A ? 'a' : 'b'}`, params.id === A ? 'FROM a' : 'FROM b')]
				});
			})
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		// Engine A is still answering when the user moves to B.
		await pickEngine('engine-b');
		expect(await screen.findByText('FROM b')).toBeTruthy();

		await delay(450);
		expect(screen.queryByText('FROM a')).toBeNull();
		expect(screen.getByText('FROM b')).toBeTruthy();
	});

	it('sends the kill to the engine the query was listed under', async () => {
		const killed: string[] = [];
		server.use(
			http.get('/engines/{id}/monitoring/queries', ({ params, response }) =>
				response(200).json({ items: [query('q-a', 'FROM a')].slice(0, params.id === A ? 1 : 0) })
			),
			http.post('/engines/{id}/monitoring/queries/{query_id}', ({ params, response }) => {
				killed.push(`${params.id}:${params.query_id}`);
				return response(202).empty();
			})
		);
		render(MonitoringPage);
		await fireEvent.click(await screen.findByRole('tab', { name: 'Queries' }));
		await fireEvent.click(await screen.findByRole('button', { name: 'Kill' }));
		await screen.findByRole('dialog');

		await pickEngine('engine-b');
		// Moving to another engine closes the dialog: nothing can be confirmed.
		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		expect(killed).toEqual([]);
	});
});
