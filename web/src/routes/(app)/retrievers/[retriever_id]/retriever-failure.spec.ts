import { fireEvent, screen, within } from '@testing-library/svelte';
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
const run = (n: number, status: string, error_code?: string, error_message?: string) => ({
	id: `00000000-0000-0000-0000-0000000000f${n}`,
	retriever_id: '00000000-0000-0000-0000-0000000000d1',
	refresh_type: 'full',
	status,
	error_code,
	error_message,
	started_at: `2026-10-0${n}T12:00:00Z`
});

function serve(allowed_actions: string[], history: ReturnType<typeof run>[]) {
	const retriever = {
		id: '00000000-0000-0000-0000-0000000000d1',
		name: 'daily-orders',
		workspace_id: WS,
		definition_sql: 'select 1',
		dest_catalog: 'lake',
		dest_namespace: 'sales',
		dest_table: 'orders',
		cron_schedule: '0 * * * *',
		status: 'error',
		error_code: history[0]?.error_code,
		allowed_actions
	} as components['schemas']['Retriever'];
	server.use(
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
		http.get('/workspaces/{id}/retrievers/{retriever_id}', ({ response }) =>
			response(200).json(retriever)
		),
		http.get('/workspaces/{id}/retrievers/{retriever_id}/history', ({ response }) =>
			response(200).json({ data: history } as never)
		),
		http.get('/workspaces/{id}/retrievers/destinations', ({ response }) => response(200).json([])),
		http.post('/cron/preview', ({ response }) =>
			response(200).json({ valid: true, next: [], min_interval_ok: true, time_zone: 'UTC' })
		)
	);
}

// #1269: a failed refresh says why in plain words and offers the next steps.
describe('retriever refresh failures', () => {
	beforeEach(() => workspaceStore.select(makeWorkspace({ id: WS })));

	it('explains the latest failure with the catalog wording and keeps the engine message as a detail', async () => {
		serve(
			['view', 'update', 'refresh'],
			[
				run(
					2,
					'failed',
					'permission_denied',
					'Access Denied: Cannot select from table lake.sales.raw'
				)
			]
		);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });

		const panel = await screen.findByRole('group', { name: 'Why this refresh failed' });
		expect(within(panel).getByText('Access was denied')).toBeTruthy();
		expect(within(panel).getByText(/grant the owner access/)).toBeTruthy();
		// The engine's words are a detail, never the headline.
		expect(within(panel).getByText(/Cannot select from table lake.sales.raw/)).toBeTruthy();
		const buttons = within(panel)
			.getAllByRole('button')
			.map((b) => b.textContent?.trim());
		expect(buttons).toEqual(['Edit the retriever', 'Refresh again']);
	});

	it('offers to refresh first when the engine was the problem', async () => {
		serve(
			['view', 'update', 'refresh'],
			[run(2, 'failed', 'timeout', 'Query exceeded the time limit')]
		);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });

		const panel = await screen.findByRole('group', { name: 'Why this refresh failed' });
		expect(within(panel).getByText('The refresh took too long')).toBeTruthy();
		const buttons = within(panel)
			.getAllByRole('button')
			.map((b) => b.textContent?.trim());
		expect(buttons).toEqual(['Refresh again', 'Edit the retriever']);
	});

	it('offers to refresh first after a cancellation, which the catalog has no wording for', async () => {
		serve(
			['view', 'update', 'refresh'],
			[run(2, 'failed', 'cancelled', 'cancelled by the engine')]
		);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });

		const panel = await screen.findByRole('group', { name: 'Why this refresh failed' });
		expect(within(panel).getByText('The refresh failed')).toBeTruthy();
		const buttons = within(panel)
			.getAllByRole('button')
			.map((b) => b.textContent?.trim());
		expect(buttons).toEqual(['Refresh again', 'Edit the retriever']);
	});

	it('says the refresh failed when the worker stored a code the page does not know', async () => {
		serve(['view', 'update'], [run(2, 'failed', 'refresh_failed', 'boom')]);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });

		const panel = await screen.findByRole('group', { name: 'Why this refresh failed' });
		expect(within(panel).getByText('The refresh failed')).toBeTruthy();
		// Without the refresh action, only editing is offered.
		expect(within(panel).queryByRole('button', { name: 'Refresh again' })).toBeNull();
	});

	it('offers a viewer the reason and no action', async () => {
		serve(['view'], [run(2, 'failed', 'syntax', 'line 1:8: mismatched input')]);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });

		const panel = await screen.findByRole('group', { name: 'Why this refresh failed' });
		expect(within(panel).getByText('The definition has a SQL error')).toBeTruthy();
		expect(within(panel).queryAllByRole('button')).toHaveLength(0);
	});

	it('shows no explanation while the latest run did not fail, and opens an older one on request', async () => {
		serve(
			['view', 'update', 'refresh'],
			[run(3, 'finished'), run(2, 'failed', 'not_found', 'Table does not exist')]
		);
		renderPage(RetrieverPage, { me: makeMe(), url: '/retrievers/x' });
		await screen.findByText('daily-orders');

		expect(screen.queryByRole('group', { name: 'Why this refresh failed' })).toBeNull();
		await fireEvent.click(await screen.findByRole('button', { name: 'Why it failed' }));
		expect(await screen.findByText('A table or column was not found')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Hide the reason' }));
		expect(screen.queryByText('A table or column was not found')).toBeNull();
	});
});
