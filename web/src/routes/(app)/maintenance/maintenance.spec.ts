import { render, screen, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { clearMetadataCache } from '#lib/metadata/client.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../test/server';
import { setTestUrl } from '../../../test/nav.svelte';
import {
	makeMaintenanceRun,
	makeMetadataCatalog,
	makeSearchResult,
	makeTableDetail,
	makeTableMaintenance,
	makeWorkspace
} from '../../../test/factories';

// The page reads its table from the URL-backed selection store (#29).
vi.mock('$app/state', async () => ({ page: (await import('../../../test/nav.svelte')).testPage }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

import MaintenancePage from './+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const CATALOG = '00000000-0000-0000-0000-0000000000c1';
const URL = `/maintenance?catalog=${CATALOG}&ns=sales&table=orders`;

function useBackend({
	found = true,
	readOnly = false
}: { found?: boolean; readOnly?: boolean } = {}) {
	server.use(
		http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
			response(200).json([
				makeMetadataCatalog({
					id: CATALOG,
					origin: 'source',
					table_health: true,
					read_only: readOnly
				})
			])
		),
		http.get('/workspaces/{id}/metadata/search', ({ response }) =>
			response(200).json(found ? [makeSearchResult()] : [])
		),
		http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/tables', ({ response }) =>
			response(200).json({
				freshness: { metadata_synced_at: null },
				items: [],
				next_cursor: null
			})
		),
		http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
			response(200).json(makeTableDetail())
		),
		http.get('/catalogs/{catalog_id}/tables/{namespace}/{table}/maintenance', ({ response }) =>
			response(200).json(makeTableMaintenance({ properties: {} }))
		),
		http.get('/audit/events', ({ response }) => response(200).json({ items: [] }))
	);
}

describe('maintenance page', () => {
	beforeEach(() => {
		clearMetadataCache();
		workspaceStore.select(makeWorkspace({ id: WS }));
	});

	it('renders the maintenance of the table named in the URL', async () => {
		useBackend();
		setTestUrl(URL);
		render(MaintenancePage);

		expect(await screen.findByRole('heading', { level: 1, name: 'Maintenance' })).toBeTruthy();
		expect(await screen.findByText('"lake_t"."sales"."orders"')).toBeTruthy();
		expect(await screen.findByText(/has no maintenance parameters/)).toBeTruthy();
	});

	// #1084: a failing lookup renders the catalog copy with a retry, never the
	// raw engine message.
	it('shows the localized load failure with retry', async () => {
		useBackend();
		server.use(
			http.get('/workspaces/{id}/metadata/search', () =>
				HttpResponse.json(
					{ code: 'service_unavailable', message: 'trino coordinator unreachable' },
					{ status: 503 }
				)
			)
		);
		setTestUrl(URL);
		render(MaintenancePage);

		expect(await screen.findByText('Could not load maintenance')).toBeTruthy();
		expect(screen.getByText('The service is unavailable.')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy();
		expect(screen.queryByText(/trino coordinator unreachable/)).toBeNull();
	});

	it('says so when the catalog is read-only (#996)', async () => {
		useBackend({ readOnly: true });
		setTestUrl(URL);
		render(MaintenancePage);

		const note = await screen.findByRole('note');
		expect(note.textContent).toContain('read-only');
	});

	it('shows the latest run next to the table name', async () => {
		useBackend();
		server.use(
			http.get('/catalogs/{catalog_id}/tables/{namespace}/{table}/maintenance', ({ response }) =>
				response(200).json(
					makeTableMaintenance({
						properties: {},
						runs: [
							makeMaintenanceRun({
								operations: ['expire_snapshots'],
								trigger: 'automatic'
							})
						]
					})
				)
			)
		);
		setTestUrl(URL);
		render(MaintenancePage);

		const summary = await screen.findByTestId('last-run');
		expect(await within(summary).findByText('Expire snapshots')).toBeTruthy();
		expect(within(summary).getByText('Automatic')).toBeTruthy();
	});

	it('offers the way back to monitoring when the URL names no table', async () => {
		setTestUrl('/maintenance');
		render(MaintenancePage);

		expect(await screen.findByText('Select a table')).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Back to monitoring' }).getAttribute('href')).toBe(
			'/monitoring'
		);
		expect(screen.getByRole('link', { name: 'Monitoring' }).getAttribute('href')).toBe(
			'/monitoring'
		);
	});

	it('reports a table the catalog does not have', async () => {
		useBackend({ found: false });
		setTestUrl(URL);
		render(MaintenancePage);

		expect(await screen.findByText('Table not found')).toBeTruthy();
	});
});
