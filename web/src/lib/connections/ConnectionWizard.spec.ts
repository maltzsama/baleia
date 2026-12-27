import { fireEvent, render, screen } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import {
	makeBindingSupport,
	makeCatalog,
	makeCategory,
	makeCreatedConnection,
	makeEngine,
	makeProvider,
	makeTestResult,
	makeWorkspace
} from '../../test/factories';
import { http, server } from '../../test/server';
import ConnectionWizard from './ConnectionWizard.svelte';

const ENGINE = '00000000-0000-0000-0000-000000000004';
const OTHER_CONNECTION = '00000000-0000-0000-0000-000000000009';

function mockApi() {
	server.use(
		http.get('/connection-providers', ({ response }) => response(200).json([makeProvider()])),
		http.get('/connection-categories', ({ response }) => response(200).json([makeCategory()])),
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
		http.post('/catalog-connections/test', ({ response }) => response(200).json(makeTestResult())),
		// The creation request registers everything: no second request creates
		// the engine or the catalogs, and an unmocked one fails the test.
		http.post('/catalog-connections', ({ response }) =>
			response(201).json(makeCreatedConnection())
		),
		http.get('/connections/{connection_id}/catalogs', ({ response }) =>
			response(200).json([makeCatalog()])
		),
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()]))
	);
}

async function fillConfiguration() {
	await fireEvent.click(await screen.findByText('Test Database'));
	await fireEvent.input(screen.getByLabelText('Connection name *'), {
		target: { value: 'analytics' }
	});
	await fireEvent.input(screen.getByLabelText('Host *'), { target: { value: 'db' } });
	await fireEvent.input(screen.getByLabelText('Database *'), {
		target: { value: 'analytics' }
	});
	await fireEvent.input(screen.getByLabelText('Password *'), {
		target: { value: 'secret' }
	});
}

async function reachTestStep() {
	await fillConfiguration();
	await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
	await fireEvent.click(screen.getByRole('radio', { name: /^Direct/ }));
	await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
}

describe('ConnectionWizard', () => {
	beforeEach(() => {
		mockApi();
	});

	// #1449: its catalog connection is asked for on the Engines page only.
	it('does not offer an engine that takes its catalogs from a connection', async () => {
		server.use(
			http.get('/connection-providers', ({ response }) =>
				response(200).json([
					makeProvider(),
					makeProvider({
						kind: 'lakeengine',
						label: 'Lake Engine',
						catalog_connection_types: ['lakecatalog']
					})
				])
			)
		);
		render(ConnectionWizard);
		expect(await screen.findByText('Test Database')).toBeTruthy();
		expect(screen.queryByText('Lake Engine')).toBeNull();
	});

	it('creates a connection only after a successful test', async () => {
		render(ConnectionWizard);
		await reachTestStep();

		const create = screen.getByRole('button', { name: 'Create' }) as HTMLButtonElement;
		expect(create.disabled).toBe(true);

		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();
		expect(create.disabled).toBe(false);

		await fireEvent.click(create);
		expect(await screen.findByText('Created')).toBeTruthy();
		expect(screen.getByRole('heading', { name: 'analytics' })).toBeTruthy();
	});

	it('invalidates a successful test when the settings change', async () => {
		render(ConnectionWizard);
		await reachTestStep();

		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Back' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Back' }));
		await fireEvent.input(screen.getByLabelText('Connection name *'), {
			target: { value: 'analytics-2' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));

		const create = screen.getByRole('button', { name: 'Create' }) as HTMLButtonElement;
		expect(create.disabled).toBe(true);
		expect(screen.queryByText('Tested')).toBeNull();
	});

	it('tests the bind with the warehouse the catalog will be created with', async () => {
		let sent: { intents?: string[]; warehouse?: string } | undefined;
		server.use(
			http.post('/catalog-connections/test', async ({ request, response }) => {
				sent = await request.json();
				return response(200).json(makeTestResult());
			})
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /Through a query engine/ }));
		await fireEvent.click(await screen.findByRole('checkbox', { name: /warehouse/ }));
		await fireEvent.input(screen.getByLabelText('Database name'), { target: { value: 'sales' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));

		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();
		expect(sent?.intents).toContain(`bind:${ENGINE}`);
		expect(sent?.warehouse).toBe('sales');
	});

	it('registers a direct connection with one request that names no engine', async () => {
		const bodies: Record<string, unknown>[] = [];
		server.use(
			http.post('/catalog-connections', async ({ request, response }) => {
				bodies.push((await request.json()) as Record<string, unknown>);
				return response(201).json(
					makeCreatedConnection({
						access_mode: 'direct',
						engine: makeEngine({ name: 'analytics', class: 'direct' }),
						catalogs: [makeCatalog()]
					})
				);
			})
		);
		render(ConnectionWizard);
		await reachTestStep();
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		expect(await screen.findByText('Created')).toBeTruthy();

		expect(bodies).toHaveLength(1);
		expect(bodies[0].access_mode).toBe('direct');
		expect(bodies[0].engine_ids).toBeUndefined();
		expect(bodies[0].catalog_registration).toBeUndefined();
	});

	it('registers a federated connection with its engines and catalogs in one request', async () => {
		const bodies: Record<string, unknown>[] = [];
		server.use(
			http.post('/catalog-connections', async ({ request, response }) => {
				bodies.push((await request.json()) as Record<string, unknown>);
				return response(201).json(
					makeCreatedConnection({ access_mode: 'federated', catalogs: [makeCatalog()] })
				);
			})
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /Through a query engine/ }));
		await fireEvent.click(await screen.findByRole('checkbox', { name: /warehouse/ }));
		await fireEvent.input(screen.getByLabelText('Database name'), { target: { value: 'sales' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		expect(await screen.findByText('Created')).toBeTruthy();

		expect(bodies).toHaveLength(1);
		expect(bodies[0].access_mode).toBe('federated');
		expect(bodies[0].engine_ids).toEqual([ENGINE]);
		expect(bodies[0].catalog_registration).toMatchObject({ warehouse: 'sales' });
	});

	it('says so when a committed catalog is not applied by the engine yet', async () => {
		server.use(
			http.post('/catalog-connections', ({ response }) =>
				response(201).json(
					makeCreatedConnection({
						access_mode: 'federated',
						catalogs: [makeCatalog({ name: 'analytics', sync_status: 'error' })]
					})
				)
			)
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /Through a query engine/ }));
		await fireEvent.click(await screen.findByRole('checkbox', { name: /warehouse/ }));
		await fireEvent.input(screen.getByLabelText('Database name'), { target: { value: 'sales' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));

		expect(await screen.findByText(/has not applied analytics yet/)).toBeTruthy();
		expect(screen.queryByText('The connection is ready.')).toBeNull();
		expect(screen.getByRole('link', { name: 'Review the connection' })).toBeTruthy();
	});

	it('sends the catalog configuration a type declares with the catalogs', async () => {
		const bodies: Record<string, unknown>[] = [];
		server.use(
			http.get('/connection-providers', ({ response }) =>
				response(200).json([
					makeProvider({
						catalog_schema: [
							{ key: 'topics', label: 'Topics', type: 'text', required: true, secret: false },
							{
								key: 'schema',
								label: 'Schema',
								type: 'text',
								required: false,
								secret: false,
								default: 'default'
							}
						]
					})
				])
			),
			http.post('/catalog-connections', async ({ request, response }) => {
				bodies.push((await request.json()) as Record<string, unknown>);
				return response(201).json(
					makeCreatedConnection({ access_mode: 'federated', catalogs: [makeCatalog()] })
				);
			})
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /Through a query engine/ }));
		await fireEvent.click(await screen.findByRole('checkbox', { name: /warehouse/ }));
		const next = screen.getByRole('button', { name: 'Continue' }) as HTMLButtonElement;
		// A required catalog value holds the step.
		expect(next.disabled).toBe(true);
		await fireEvent.input(screen.getByLabelText('Topics *'), { target: { value: 'orders' } });
		expect(next.disabled).toBe(false);
		await fireEvent.click(next);
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		expect(await screen.findByText('Created')).toBeTruthy();

		expect(bodies[0].catalog_registration).toMatchObject({
			config: { topics: 'orders', schema: 'default' }
		});
	});

	it('sends no catalog configuration for a type that declares none', async () => {
		const bodies: Record<string, unknown>[] = [];
		server.use(
			http.post('/catalog-connections', async ({ request, response }) => {
				bodies.push((await request.json()) as Record<string, unknown>);
				return response(201).json(
					makeCreatedConnection({ access_mode: 'federated', catalogs: [makeCatalog()] })
				);
			})
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /Through a query engine/ }));
		await fireEvent.click(await screen.findByRole('checkbox', { name: /warehouse/ }));
		expect(screen.queryByTestId('catalog-config')).toBeNull();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		expect(await screen.findByText('Created')).toBeTruthy();

		expect(bodies[0].catalog_registration).not.toHaveProperty('config');
	});

	it('opens the configuration of a provider listed without a catalog schema', async () => {
		// An API older than catalog_schema omits it during a rolling upgrade.
		const legacy: Record<string, unknown> = { ...makeProvider() };
		delete legacy.catalog_schema;
		server.use(
			http.get('/connection-providers', ({ response }) =>
				response(200).json([legacy as ReturnType<typeof makeProvider>])
			)
		);
		render(ConnectionWizard);
		await fireEvent.click(await screen.findByText('Test Database'));
		expect(screen.getByLabelText('Host *')).toBeTruthy();
	});

	it('counts an unchecked required catalog checkbox as false', async () => {
		const bodies: Record<string, unknown>[] = [];
		server.use(
			http.get('/connection-providers', ({ response }) =>
				response(200).json([
					makeProvider({
						catalog_schema: [
							{ key: 'compact', label: 'Compact', type: 'bool', required: true, secret: false }
						]
					})
				])
			),
			http.post('/catalog-connections', async ({ request, response }) => {
				bodies.push((await request.json()) as Record<string, unknown>);
				return response(201).json(
					makeCreatedConnection({ access_mode: 'federated', catalogs: [makeCatalog()] })
				);
			})
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /Through a query engine/ }));
		await fireEvent.click(await screen.findByRole('checkbox', { name: /warehouse/ }));
		const next = screen.getByRole('button', { name: 'Continue' }) as HTMLButtonElement;
		expect(next.disabled).toBe(false);
		await fireEvent.click(next);
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		expect(await screen.findByText('Created')).toBeTruthy();
		expect(bodies[0].catalog_registration).toMatchObject({ config: { compact: 'false' } });
	});

	it('asks for a new test when a catalog value changes after one', async () => {
		server.use(
			http.get('/connection-providers', ({ response }) =>
				response(200).json([
					makeProvider({
						catalog_schema: [
							{ key: 'topics', label: 'Topics', type: 'text', required: true, secret: false }
						]
					})
				])
			)
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /Through a query engine/ }));
		await fireEvent.click(await screen.findByRole('checkbox', { name: /warehouse/ }));
		await fireEvent.input(screen.getByLabelText('Topics *'), { target: { value: 'orders' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Back' }));
		await fireEvent.input(screen.getByLabelText('Topics *'), { target: { value: 'payments' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		expect(screen.queryByText('Tested')).toBeNull();
		expect((screen.getByRole('button', { name: 'Create' }) as HTMLButtonElement).disabled).toBe(
			true
		);
	});

	it('tests the bind with the catalog configuration the catalogs will get', async () => {
		const tests: Record<string, unknown>[] = [];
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
			http.post('/catalog-connections/test', async ({ request, response }) => {
				tests.push((await request.json()) as Record<string, unknown>);
				return response(200).json(makeTestResult());
			})
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /Through a query engine/ }));
		await fireEvent.click(await screen.findByRole('checkbox', { name: /warehouse/ }));
		await fireEvent.input(screen.getByLabelText('Topics *'), { target: { value: 'orders' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		expect(await screen.findByText('Tested')).toBeTruthy();

		expect(tests[0]).toMatchObject({ catalog_config: { topics: 'orders' } });
	});

	it('does not continue a federated connection without an engine', async () => {
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /Through a query engine/ }));
		const next = screen.getByRole('button', { name: 'Continue' }) as HTMLButtonElement;
		expect(next.disabled).toBe(true);
		await fireEvent.click(await screen.findByRole('checkbox', { name: /warehouse/ }));
		expect(next.disabled).toBe(false);
	});
});

// #1250: a grant that fails for any reason says so and can be tried again.
describe('ConnectionWizard grant access', () => {
	async function reachGrant() {
		mockApi();
		server.use(
			http.post('/catalog-connections', ({ response }) =>
				response(201).json(makeCreatedConnection({ catalogs: [makeCatalog()] }))
			)
		);
		render(ConnectionWizard);
		await reachTestStep();
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		await screen.findByText('Tested');
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		return await screen.findByRole('button', { name: 'Grant' });
	}

	it('says why a rejected request failed, and lets the grant be tried again', async () => {
		let failing = true;
		const grant = await reachGrant();
		server.use(
			http.post('/workspaces/{id}/catalog-access', ({ response }) =>
				failing
					? (HttpResponse.error() as never)
					: response(201).json({
							catalog_id: '00000000-0000-0000-0000-0000000000e2',
							granted_at: '2026-01-01T00:00:00Z'
						})
			)
		);

		await fireEvent.click(grant);
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect((grant as HTMLButtonElement).disabled).toBe(false);

		failing = false;
		await fireEvent.click(grant);
		expect(await screen.findByText(/1 grant/i)).toBeTruthy();
		expect(screen.queryByRole('alert')).toBeNull();
	});
});
