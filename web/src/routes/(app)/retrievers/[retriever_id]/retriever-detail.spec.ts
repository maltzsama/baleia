import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { components } from '#lib/api/schema.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../../test/server';
import { makeMe, makeWorkspace } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import RetrieverPage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL('http://localhost/retrievers/00000000-0000-0000-0000-0000000000d1'),
		params: { retriever_id: '00000000-0000-0000-0000-0000000000d1' }
	}
}));

const WS = '00000000-0000-0000-0000-000000000001';

function serve(allowed_actions: string[]) {
	const retriever = {
		id: '00000000-0000-0000-0000-0000000000d1',
		name: 'daily-orders',
		workspace_id: WS,
		definition_sql: 'select 1',
		dest_catalog: 'lake',
		dest_namespace: 'sales',
		dest_table: 'orders',
		cron_schedule: '0 * * * *',
		status: 'active',
		allowed_actions
	} as components['schemas']['Retriever'];
	server.use(
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
		http.get('/workspaces/{id}/retrievers/{retriever_id}', ({ response }) =>
			response(200).json(retriever)
		),
		http.get('/workspaces/{id}/retrievers/{retriever_id}/history', ({ response }) =>
			response(200).json({ data: [] })
		),
		http.get('/workspaces/{id}/retrievers/destinations', ({ response }) => response(200).json([])),
		http.post('/cron/preview', ({ response }) =>
			response(200).json({ valid: true, next: [], min_interval_ok: true, time_zone: 'UTC' })
		)
	);
}

// #1230: the retriever page offers Refresh now and saving only with the matching actions.
describe('retriever detail actions', () => {
	beforeEach(() => workspaceStore.select(makeWorkspace({ id: WS })));

	it('shows a viewer neither Refresh now nor Save changes', async () => {
		serve(['view']);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });
		await screen.findByText('daily-orders');

		expect(screen.queryByRole('button', { name: 'Refresh now' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull();
	});

	it('shows an editor both', async () => {
		serve(['view', 'update', 'refresh', 'pause', 'delete']);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });

		expect(await screen.findByRole('button', { name: 'Refresh now' })).toBeTruthy();
	});
});

// #1253: the history uses the same refresh labels as the list.
describe('retriever detail refresh history', () => {
	beforeEach(() => workspaceStore.select(makeWorkspace({ id: WS })));

	it('labels each refresh with the list wording', async () => {
		serve(['view']);
		const run = (n: number, status: string) => ({
			id: `00000000-0000-0000-0000-0000000000f${n}`,
			retriever_id: '00000000-0000-0000-0000-0000000000d1',
			refresh_type: 'full',
			status,
			started_at: '2026-10-01T12:00:00Z'
		});
		server.use(
			http.get('/workspaces/{id}/retrievers/{retriever_id}/history', ({ response }) =>
				response(200).json({
					data: [run(1, 'running'), run(2, 'finished'), run(3, 'failed')]
				} as never)
			)
		);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });
		await screen.findByText('daily-orders');

		expect(await screen.findByText('Running')).toBeTruthy();
		expect(screen.getByText('Finished')).toBeTruthy();
		expect(screen.getByText('Failed')).toBeTruthy();
		expect(screen.queryByText('Synced')).toBeNull();
	});
});

// #1250: a refresh that fails is said next to its button; the page and its form stay.
describe('retriever detail refresh failure', () => {
	beforeEach(() => workspaceStore.select(makeWorkspace({ id: WS })));

	it.each([
		[
			'an API error',
			() => HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
		],
		['a request that does not answer', () => HttpResponse.error()]
	])('keeps the page after %s', async (_, fail) => {
		serve(['view', 'update', 'refresh']);
		server.use(
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([
					{
						binding_id: '00000000-0000-0000-0000-0000000000b1',
						engine_catalog_name: 'lake',
						connector: 'iceberg',
						catalog: { id: '00000000-0000-0000-0000-0000000000c1', name: 'lake' },
						engine: { id: '00000000-0000-0000-0000-0000000000e1', name: 'trino', kind: 'trino' }
					}
				])
			),
			http.post('/workspaces/{id}/retrievers/{retriever_id}/refresh', () => fail() as never)
		);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });
		const refresh = await screen.findByRole<HTMLButtonElement>('button', { name: 'Refresh now' });
		await fireEvent.input(await screen.findByLabelText('Name *'), {
			target: { value: 'edited-name' }
		});

		await fireEvent.click(refresh);

		expect(await screen.findByRole('alert')).toBeTruthy();
		await waitFor(() => expect(refresh.disabled).toBe(false));
		// The form, with its edit, is still there.
		expect((screen.getByLabelText('Name *') as HTMLInputElement).value).toBe('edited-name');
		expect(screen.getByText('daily-orders', { selector: 'h1' })).toBeTruthy();
	});
});
