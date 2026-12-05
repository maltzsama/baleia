import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it } from 'vitest';
import {
	asViewer,
	makeBindingSupport,
	makeCatalog,
	makeCatalogBinding,
	makeConnection,
	makeEngine,
	makeProvider,
	makeTestResult
} from '../../../test/factories';
import { http, server } from '../../../test/server';
import { authStore } from '#lib/stores/auth.svelte.js';
import { makeMe } from '../../../test/factories';
import ConnectionsPage from './+page.svelte';

const CONNECTION = '00000000-0000-0000-0000-0000000000e1';
const CATALOG = '00000000-0000-0000-0000-0000000000e2';
const ENGINE = '00000000-0000-0000-0000-000000000004';
const OTHER_CONNECTION = '00000000-0000-0000-0000-000000000009';

function mockApi() {
	server.use(
		http.get('/catalog-connections', ({ response }) =>
			response(200).json([makeConnection({ id: CONNECTION, name: 'Warehouse' })])
		),
		http.get('/connection-providers', ({ response }) => response(200).json([makeProvider()])),
		http.get('/engines', ({ response }) =>
			response(200).json([
				makeEngine({
					id: ENGINE,
					name: 'warehouse',
					kind: 'testengine',
					connection_id: OTHER_CONNECTION
				})
			])
		),
		http.get('/engines/{id}/binding-support', ({ response }) =>
			response(200).json({ testdb: makeBindingSupport() })
		),
		http.get('/connections/{connection_id}/catalogs', ({ response }) =>
			response(200).json([makeCatalog({ id: CATALOG, connection_id: CONNECTION, name: 'lake' })])
		),
		http.get('/catalogs/{id}/bindings', ({ response }) =>
			response(200).json([makeCatalogBinding({ id: 'b1', catalog_id: CATALOG })])
		),
		http.get('/catalog-connections/{id}/impact', ({ response }) =>
			response(200).json({ catalogs: 1, bindings: 1, running_executions: 0 })
		),
		http.delete('/catalog-connections/{id}', ({ response }) => response(204).empty())
	);
}

describe('connections page', () => {
	beforeEach(() => {
		mockApi();
	});

	it('lists the connection with its catalog, bindings and provider label', async () => {
		render(ConnectionsPage);

		expect(await screen.findByText('Warehouse')).toBeTruthy();
		// Once on the card, once as an option of the type filter.
		expect(screen.getAllByText(/Test Database/)).toHaveLength(2);
		// Catalogs and bindings fill each card after the list (#477).
		expect(await screen.findByText('lake')).toBeTruthy();
		expect(screen.getByText(/1 binding/)).toBeTruthy();
	});

	it('asks for the catalog configuration a type declares when adding a catalog', async () => {
		const bodies: Record<string, unknown>[] = [];
		server.use(
			http.get('/connection-providers', ({ response }) =>
				response(200).json([
					makeProvider({
						catalog_schema: [
							{ key: 'topics', label: 'Topics', type: 'text', required: true, secret: false }
						]
					})
				])
			),
			http.post('/connections/{connection_id}/catalogs', async ({ request, response }) => {
				bodies.push((await request.json()) as Record<string, unknown>);
				return response(201).json([makeCatalog({ connection_id: CONNECTION, name: 'events' })]);
			})
		);
		render(ConnectionsPage);
		await fireEvent.click(await screen.findByRole('button', { name: 'Add catalog' }));
		await fireEvent.input(screen.getByLabelText('Catalog or warehouse name'), {
			target: { value: 'events' }
		});
		// The card's button opened the dialog; its own is the last one.
		const buttons = screen.getAllByRole('button', { name: 'Add catalog' });
		const add = buttons[buttons.length - 1] as HTMLButtonElement;
		// A required catalog value holds the dialog.
		expect(add.disabled).toBe(true);
		await fireEvent.input(screen.getByLabelText('Topics *'), { target: { value: 'orders' } });
		expect(add.disabled).toBe(false);
		await fireEvent.click(add);

		await waitFor(() => expect(bodies).toHaveLength(1));
		expect(bodies[0]).toMatchObject({ config: { topics: 'orders' } });
		// The dialog closes and the page reloads its cards.
		await waitFor(() => expect(screen.queryByLabelText('Topics *')).toBeNull());
		expect(await screen.findByText('lake')).toBeTruthy();
		expect(await screen.findByText(/1 binding/)).toBeTruthy();
	});

	// #1259: a test from the list shows every check, as the details page does.
	it('shows each check of a test from the list, with what to fix', async () => {
		server.use(
			http.post('/catalog-connections/{id}/test', ({ response }) =>
				response(200).json(
					makeTestResult({
						success: false,
						error_code: 'auth_failed',
						checks: [
							{ name: 'metadata', ok: true },
							{ name: 'direct_engine', ok: false, error_code: 'auth_failed' },
							{ name: 'bind:trino', ok: true, skipped: true }
						]
					})
				)
			)
		);
		render(ConnectionsPage);
		await screen.findByText('Warehouse');
		await fireEvent.click(screen.getByRole('button', { name: 'Test' }));

		expect(await screen.findByText('direct_engine')).toBeTruthy();
		expect(screen.getByText('bind:trino')).toBeTruthy();
		expect(screen.getByText(/credentials were rejected/)).toBeTruthy();
		expect(screen.getByText('Skipped')).toBeTruthy();
	});

	it('searches by name, type and host, and filters by type', async () => {
		server.use(
			http.get('/catalog-connections', ({ response }) =>
				response(200).json([
					makeConnection({
						id: CONNECTION,
						name: 'Warehouse',
						config: { host: 'db.warehouse.internal' }
					}),
					makeConnection({
						id: OTHER_CONNECTION,
						name: 'Lake',
						type: 'iceberg',
						url: 'https://lake.example/catalog',
						config: {}
					})
				])
			)
		);
		render(ConnectionsPage);
		await screen.findByText('Warehouse');
		const search = screen.getByPlaceholderText('Search by name, type or host…');

		await fireEvent.input(search, { target: { value: 'warehouse.internal' } });
		expect(screen.queryByText('Lake')).toBeNull();
		expect(screen.getByText('Warehouse')).toBeTruthy();

		await fireEvent.input(search, { target: { value: 'lake.example' } });
		expect(screen.queryByText('Warehouse')).toBeNull();
		expect(screen.getByText('Lake')).toBeTruthy();

		await fireEvent.input(search, { target: { value: '' } });
		await fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'iceberg' } });
		expect(screen.queryByText('Warehouse')).toBeNull();
		expect(screen.getByText('Lake')).toBeTruthy();
	});

	it('drops the type filter once no connection of that type is left', async () => {
		let lakeGone = false;
		server.use(
			http.get('/catalog-connections', ({ response }) =>
				response(200).json([
					makeConnection({ id: CONNECTION, name: 'Warehouse' }),
					...(lakeGone
						? []
						: [
								makeConnection({
									id: OTHER_CONNECTION,
									name: 'Lake',
									type: 'iceberg',
									config: {}
								})
							])
				])
			),
			http.delete('/catalog-connections/{id}', ({ response }) => {
				lakeGone = true;
				return response(204).empty();
			})
		);
		render(ConnectionsPage);
		await screen.findByText('Warehouse');
		await fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'iceberg' } });
		expect(screen.queryByText('Warehouse')).toBeNull();

		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		// The dialog waits for the catalogs and the impact before confirming.
		await screen.findByText(/catalog\(s\) and their bindings/);
		await fireEvent.input(await screen.findByLabelText('Type "Lake" to confirm'), {
			target: { value: 'Lake' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Remove connection' }));

		expect(await screen.findByText('Warehouse')).toBeTruthy();
		expect((screen.getByLabelText('Type') as HTMLSelectElement).value).toBe('');
	});

	it('confirms deletion with the resource name and removes the card', async () => {
		render(ConnectionsPage);
		await screen.findByText('Warehouse');

		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		// The dialog waits for the catalogs and the impact before confirming.
		expect(await screen.findByText(/1 catalog\(s\) and their bindings/)).toBeTruthy();
		await fireEvent.input(screen.getByLabelText('Type "Warehouse" to confirm'), {
			target: { value: 'Warehouse' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Remove connection' }));

		await waitFor(() => expect(screen.queryByText('Warehouse')).toBeNull());
	});

	// #1164: the card's catalogs load in the background; a dialog opened before
	// they arrive must not confirm without listing them.
	it('waits for the card catalogs before the deletion can be confirmed', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/connections/{connection_id}/catalogs', async ({ response }) => {
				await gate;
				return response(200).json([
					makeCatalog({ id: CATALOG, connection_id: CONNECTION, name: 'lake' })
				]);
			})
		);
		render(ConnectionsPage);
		await screen.findByText('Warehouse');
		expect(screen.getByRole('status', { name: 'Loading catalogs' })).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		const confirm = screen.getByRole('button', { name: 'Remove connection' }) as HTMLButtonElement;
		await fireEvent.input(screen.getByLabelText('Type "Warehouse" to confirm'), {
			target: { value: 'Warehouse' }
		});
		// The lookup has not answered yet: the name alone does not unlock it.
		expect(confirm.disabled).toBe(true);

		release();
		expect(
			await screen.findByText(/1 catalog\(s\) and their bindings will be removed: lake/)
		).toBeTruthy();
		expect(confirm.disabled).toBe(false);
	});

	// #1164: the impact endpoint is authoritative. An engine attached after the
	// page loaded is not in the cached list, so removal stays blocked.
	it('blocks removal when the fresh impact reports an engine', async () => {
		server.use(
			http.get('/catalog-connections/{id}/impact', ({ response }) =>
				response(200).json({
					engine: { id: ENGINE, name: 'warehouse' },
					catalogs: 1,
					bindings: 1,
					running_executions: 0
				})
			)
		);
		render(ConnectionsPage);
		await screen.findByText('Warehouse');

		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		expect(await screen.findByText('Its engine warehouse must be deleted first.')).toBeTruthy();
		expect(
			screen.getByRole('link', { name: 'Go to engine warehouse' }).getAttribute('href')
		).toContain(`/engines/${ENGINE}`);
		await fireEvent.input(screen.getByLabelText('Type "Warehouse" to confirm'), {
			target: { value: 'Warehouse' }
		});
		const confirm = screen.getByRole('button', { name: 'Remove connection' }) as HTMLButtonElement;
		expect(confirm.disabled).toBe(true);
	});

	it('has no standalone engine registration: a direct engine comes with its connection', async () => {
		render(ConnectionsPage);
		await screen.findByText('Warehouse');

		expect(screen.queryByRole('button', { name: 'Register engine' })).toBeNull();
	});

	// #476: no connections at all is onboarding; a search with no match is not.
	it('offers to create the first connection when there is none', async () => {
		authStore.set(makeMe());
		server.use(http.get('/catalog-connections', ({ response }) => response(200).json([])));
		render(ConnectionsPage);

		expect(await screen.findByText('No connections yet')).toBeTruthy();
		// The page header has one too; the empty state adds the onboarding one.
		expect(screen.getAllByRole('button', { name: 'New connection' })).toHaveLength(2);
	});

	it('says the search matched nothing and lets it be cleared', async () => {
		render(ConnectionsPage);
		await screen.findByText('Warehouse');
		await fireEvent.input(screen.getByPlaceholderText('Search by name, type or host…'), {
			target: { value: 'nothing' }
		});

		expect(await screen.findByText('No connection matches “nothing”')).toBeTruthy();
		expect(screen.queryByText('No connections yet')).toBeNull();
		await fireEvent.click(screen.getByRole('button', { name: 'Clear search' }));
		expect(await screen.findByText('Warehouse')).toBeTruthy();
	});

	// #477: the list shows before every lookup ends; one card failing does not
	// hide the others or pretend to have no bindings.
	it('fills each card on its own, with limited concurrency', async () => {
		const ids = ['a', 'b', 'c', 'd', 'e', 'f'].map(
			(x) => `00000000-0000-0000-0000-0000000000${x}0`
		);
		let inFlight = 0;
		let peak = 0;
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/catalog-connections', ({ response }) =>
				response(200).json(ids.map((id, i) => makeConnection({ id, name: `Conn ${i}` })))
			),
			http.get('/connections/{connection_id}/catalogs', async ({ params, response }) => {
				inFlight++;
				peak = Math.max(peak, inFlight);
				await gate;
				inFlight--;
				if (params.connection_id === ids[1]) {
					return response(404).json({ code: 'not_found', message: 'gone' });
				}
				return response(200).json([
					makeCatalog({ id: `${params.connection_id}-cat`, name: `cat-${params.connection_id}` })
				]);
			}),
			http.get('/catalogs/{id}/bindings', ({ params, response }) =>
				params.id === `${ids[2]}-cat`
					? response(404).json({ code: 'not_found', message: 'gone' })
					: response(200).json([])
			)
		);
		render(ConnectionsPage);

		// Every card is on screen while the catalogs are still loading.
		expect(await screen.findByText('Conn 5')).toBeTruthy();
		expect(screen.getAllByRole('status', { name: 'Loading catalogs' }).length).toBe(6);
		release();

		expect(await screen.findByText('Could not load the catalogs.')).toBeTruthy();
		expect(await screen.findByText(`cat-${ids[0]}`)).toBeTruthy();
		expect(screen.getByText('· bindings unavailable')).toBeTruthy();
		expect(peak).toBeLessThanOrEqual(4);
	});
});

// #1170: the API expects one output per connector declared by the type; the
// dialog no longer offers a selector that cannot be honoured.
describe('connections page multi-output catalogs', () => {
	it('sends a distinct catalog per connector for a long name', async () => {
		mockApi();
		const bodies: Record<string, unknown>[] = [];
		server.use(
			http.get('/engines/{id}/binding-support', ({ response }) =>
				response(200).json({
					testdb: makeBindingSupport({ connectors: ['glue', 'hive_metastore'] })
				})
			),
			http.post('/connections/{connection_id}/catalogs', async ({ request, response }) => {
				bodies.push((await request.json()) as Record<string, unknown>);
				return response(201).json([]);
			})
		);
		render(ConnectionsPage);

		await fireEvent.click(await screen.findByRole('button', { name: 'Add catalog' }));
		await fireEvent.input(screen.getByLabelText('Catalog or warehouse name'), {
			target: { value: 'a'.repeat(62) }
		});

		expect(screen.queryByLabelText('Connector')).toBeNull();
		expect(screen.getByText(/Catalogs to create: /)).toBeTruthy();

		const buttons = screen.getAllByRole('button', { name: 'Add catalog' });
		await fireEvent.click(buttons[buttons.length - 1]);
		await waitFor(() => expect(bodies).toHaveLength(1));

		const sent = (bodies[0].catalogs as { trino_catalog_name: string }[]).map(
			(item) => item.trino_catalog_name
		);
		expect(sent).toHaveLength(2);
		expect(new Set(sent).size).toBe(2);
		for (const name of sent) expect(name).toMatch(/^[a-z][a-z0-9_]{0,61}$/);
	});
});

// #1230: the cards offer what each connection's allowed_actions list, and
// New connection follows the create_connection global action.
describe('connections page actions', () => {
	beforeEach(() => {
		mockApi();
		authStore.set(makeMe({ global_actions: [] }));
	});

	it('shows a view-only user the connection with Activity only', async () => {
		server.use(
			http.get('/catalog-connections', ({ response }) =>
				response(200).json([asViewer(makeConnection({ id: CONNECTION, name: 'Warehouse' }))])
			)
		);
		render(ConnectionsPage);
		await screen.findByText('Warehouse');

		for (const name of ['Edit', 'Test', 'Add catalog', 'Delete', 'New connection']) {
			expect(screen.queryByRole('button', { name })).toBeNull();
		}
		expect(screen.getByRole('button', { name: 'Activity' })).toBeTruthy();
	});

	it('offers New connection to a user with create_connection', async () => {
		authStore.set(makeMe({ global_actions: ['create_connection'] }));
		render(ConnectionsPage);
		await screen.findByText('Warehouse');

		expect(screen.getByRole('button', { name: 'New connection' })).toBeTruthy();
	});
});
