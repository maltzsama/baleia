import { screen } from '@testing-library/svelte';
import type { components } from '#lib/api/schema.js';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../test/server';
import { makeMe, makeWorkspace } from '../../../test/factories';
import { renderPage } from '../../../test/render';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

import RetrieversPage from './+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';

describe('retrievers page', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })]))
		);
	});

	// #1084: a failing list renders the catalog copy with a retry, never the
	// raw server message.
	it('shows the localized load failure with retry', async () => {
		server.use(
			http.get('/workspaces/{id}/retrievers', () =>
				HttpResponse.json(
					{ code: 'service_unavailable', message: 'scheduler unavailable' },
					{ status: 503 }
				)
			)
		);
		renderPage(RetrieversPage, { me: makeMe(), url: '/retrievers' });

		expect(await screen.findByText('Could not load retrievers')).toBeTruthy();
		expect(screen.getByText('The service is unavailable.')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy();
		expect(screen.queryByText(/scheduler unavailable/)).toBeNull();
	});
});

// #1230: the list offers what allowed_actions lists for the workspace and for each retriever.
describe('retrievers page actions', () => {
	const retriever = (allowed_actions: string[]): components['schemas']['Retriever'] =>
		({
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
		}) as components['schemas']['Retriever'];

	function serve(workspaceActions: string[], actions: string[]) {
		const ws = makeWorkspace({ id: WS, allowed_actions: workspaceActions as never });
		workspaceStore.select(ws);
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([ws])),
			http.get('/workspaces/{id}/retrievers', ({ response }) =>
				response(200).json([retriever(actions)])
			)
		);
	}

	it('hides creating, refreshing, pausing, editing and deleting from a viewer', async () => {
		serve(['view'], ['view']);
		renderPage(RetrieversPage, { me: makeMe(), url: '/retrievers' });
		await screen.findByText('daily-orders');

		for (const name of ['New retriever', 'Refresh now', 'Pause', 'Edit', 'Delete']) {
			expect(screen.queryByRole('button', { name })).toBeNull();
		}
	});

	it('offers every action to an editor', async () => {
		serve(['view', 'edit_content'], ['view', 'update', 'delete', 'refresh', 'pause']);
		renderPage(RetrieversPage, { me: makeMe(), url: '/retrievers' });
		await screen.findByText('daily-orders');

		for (const name of ['New retriever', 'Refresh now', 'Pause', 'Edit', 'Delete']) {
			expect(screen.getByRole('button', { name })).toBeTruthy();
		}
	});
});

// #1253: the last refresh has its own labels; "Active" is the schedule's.
describe('retrievers page last refresh', () => {
	it('labels running, finished, failed and unknown refreshes apart from the schedule', async () => {
		const ws = makeWorkspace({ id: WS });
		workspaceStore.select(ws);
		const row = (name: string, last: string) =>
			({
				id: `00000000-0000-0000-0000-${String(name.length).padStart(12, '0')}`,
				name,
				workspace_id: WS,
				definition_sql: 'select 1',
				dest_catalog: 'lake',
				dest_namespace: 'sales',
				dest_table: name,
				cron_schedule: '0 * * * *',
				status: 'paused',
				last_refresh_status: last,
				allowed_actions: ['view']
			}) as components['schemas']['Retriever'];
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([ws])),
			http.get('/workspaces/{id}/retrievers', ({ response }) =>
				response(200).json([
					row('a-running', 'running'),
					row('bb-finished', 'finished'),
					row('ccc-failed', 'failed'),
					row('dddd-odd', 'cancelled')
				])
			)
		);
		renderPage(RetrieversPage, { me: makeMe(), url: '/retrievers' });
		await screen.findByText('a-running');

		const column = screen
			.getAllByRole('columnheader')
			.findIndex((header) => header.textContent?.trim() === 'Last refresh');
		expect(column).toBeGreaterThan(-1);
		const refreshCell = (name: string) =>
			screen.getByText(name).closest('tr')!.querySelectorAll('td')[column];
		expect(refreshCell('a-running').textContent).toContain('Running');
		expect(refreshCell('bb-finished').textContent).toContain('Finished');
		expect(refreshCell('ccc-failed').textContent).toContain('Failed');
		expect(refreshCell('dddd-odd').textContent).toContain('Unknown');
		// The schedule says paused, and nothing in the refresh column says Active.
		expect(screen.queryAllByText('Active')).toHaveLength(0);
		expect(screen.getAllByText('Paused').length).toBe(4);
	});
});
