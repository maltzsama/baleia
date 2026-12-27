import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import { authStore } from '#lib/stores/auth.svelte.js';
import { http, server } from '../../../test/server';
import { makeConnection, makeEngine, makeMe, makeProvider } from '../../../test/factories';
import EnginesPage from './+page.svelte';
import type { EngineCapabilities } from '#lib/engines/client.js';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

function caps(overrides: Partial<EngineCapabilities> = {}): EngineCapabilities {
	return {
		dialect: 'trino',
		identity_modes: ['impersonation', 'connection'],
		read_only: 'enforced',
		supports_cancel: true,
		cancel_scope: 'any_process',
		transactions: true,
		multiple_result_sets: true,
		multiple_catalogs: true,
		namespace_depth: 3,
		session_schema: true,
		supports_explain: true,
		supports_time_travel: true,
		supports_catalog_ddl: true,
		monitoring: true,
		iceberg_maintenance: true,
		arrow_native: true,
		max_identifier_length: 255,
		identifier_case: 'lower',
		...overrides
	};
}

describe('engines list', () => {
	it('shows the three read-only chip variants from capabilities, not kind literals', async () => {
		server.use(
			http.get('/engines', ({ response }) =>
				response(200).json([
					makeEngine({
						id: '00000000-0000-0000-0000-0000000000a1',
						name: 'trino',
						capabilities: caps(),
						health: { status: 'ok', checked_at: '2026-01-01T00:00:00Z', error_code: null }
					}),
					makeEngine({
						id: '00000000-0000-0000-0000-0000000000a2',
						name: 'analytics_pg',
						kind: 'postgresql',
						class: 'direct',
						credentials_read_only: true,
						capabilities: caps({ dialect: 'postgresql', read_only: 'none' }),
						health: {
							status: 'unreachable',
							checked_at: '2026-01-01T00:00:00Z',
							error_code: 'unreachable'
						}
					}),
					makeEngine({
						id: '00000000-0000-0000-0000-0000000000a3',
						name: 'local_sqlite',
						kind: 'sqlite',
						class: 'direct',
						credentials_read_only: false,
						capabilities: caps({ dialect: 'sqlite', read_only: 'none' })
					})
				])
			),
			http.get('/connection-providers', ({ response }) => response(200).json([]))
		);

		render(EnginesPage);

		await waitFor(() => expect(screen.getAllByText('trino').length).toBeGreaterThan(0));
		expect(screen.getByText('Read-only enforced')).toBeTruthy();
		expect(screen.getByText('Read-only via credentials')).toBeTruthy();
		expect(screen.getByText('Read-only not available')).toBeTruthy();
		expect(screen.queryByText('Register engine')).toBeNull();
		expect(screen.getAllByText('Unreachable').length).toBeGreaterThan(0);
	});

	it('offers standalone registration for a supported federated engine kind', async () => {
		authStore.set(makeMe());
		server.use(
			http.get('/engines', ({ response }) =>
				response(200).json([makeEngine({ capabilities: caps() })])
			),
			http.get('/connection-providers', ({ response }) =>
				response(200).json([
					makeProvider({
						kind: 'trino',
						label: 'Trino',
						family: 'engine',
						roles: ['federated_engine'],
						access_modes: []
					})
				])
			)
		);

		render(EnginesPage);

		expect(await screen.findByText('Register engine')).toBeTruthy();
	});

	it('registers the engine and its backing connection in one request', async () => {
		authStore.set(makeMe());
		let submitted: unknown;
		server.use(
			http.get('/engines', ({ response }) => response(200).json([])),
			http.get('/connection-providers', ({ response }) =>
				response(200).json([
					makeProvider({
						kind: 'trino',
						label: 'Trino',
						family: 'engine',
						roles: ['federated_engine'],
						access_modes: [],
						config_schema: [
							{ key: 'url', label: 'URL', type: 'url', required: true, secret: false }
						]
					})
				])
			),
			http.post('/engines', async ({ request, response }) => {
				submitted = await request.json();
				return response(201).json(makeEngine({ name: 'trino-production' }));
			})
		);
		render(EnginesPage);

		await screen.findByText('No engines yet');
		// One action in the empty state: the header does not repeat it.
		expect(screen.getAllByRole('button', { name: 'Register engine' })).toHaveLength(1);
		await fireEvent.click(screen.getByRole('button', { name: 'Register engine' }));
		expect(screen.queryByLabelText('Connection name')).toBeNull();
		const kind = screen.getByRole('combobox', { name: 'Engine kind' });
		expect(kind.textContent).toContain('Trino');
		expect(kind.querySelector('img, svg')).not.toBeNull();
		await fireEvent.input(screen.getByLabelText('Engine name'), {
			target: { value: 'trino-production' }
		});
		await fireEvent.input(screen.getByLabelText('URL *'), {
			target: { value: 'https://trino.example.test:8443' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Register', hidden: true }));

		await waitFor(() =>
			expect(submitted).toMatchObject({
				name: 'trino-production',
				connection: {
					name: 'trino-production',
					type: 'trino',
					config: { url: 'https://trino.example.test:8443' }
				}
			})
		);
	});
	// #476: filters that match nothing can be cleared; no engine at all
	// points to the next step.
	it('clears filters that match nothing', async () => {
		server.use(
			http.get('/engines', ({ response }) =>
				response(200).json([makeEngine({ name: 'main_cluster', capabilities: caps() })])
			),
			http.get('/connection-providers', ({ response }) => response(200).json([]))
		);
		render(EnginesPage);
		await screen.findByText('main_cluster');

		await fireEvent.change(screen.getByLabelText('Class'), { target: { value: 'direct' } });
		expect(await screen.findByText('No engine matches')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
		expect(await screen.findByText('main_cluster')).toBeTruthy();
	});

	it('offers a new connection when there is no engine and nothing to register from', async () => {
		authStore.set(makeMe());
		server.use(
			http.get('/engines', ({ response }) => response(200).json([])),
			http.get('/connection-providers', ({ response }) => response(200).json([]))
		);
		render(EnginesPage);

		expect(await screen.findByText('No engines yet')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'New connection' })).toBeTruthy();
	});

	// #1425: a deployment without Trino has no engine registered by itself.
	it('shows an empty state with next steps when there is no Trino', async () => {
		authStore.set(makeMe());
		server.use(
			http.get('/engines', ({ response }) => response(200).json([])),
			http.get('/connection-providers', ({ response }) =>
				response(200).json([makeProvider({ kind: 'trino', label: 'Trino' })])
			)
		);
		render(EnginesPage);

		expect(await screen.findByText('No engines yet')).toBeTruthy();
		expect(screen.getByText(/Without Trino, add a database connection/)).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Register engine' })).toBeTruthy();
		expect(screen.getByRole('button', { name: 'New connection' })).toBeTruthy();
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('lists a direct engine alone without an error', async () => {
		server.use(
			http.get('/engines', ({ response }) =>
				response(200).json([
					makeEngine({ name: 'analytics_pg', kind: 'postgresql', class: 'direct' })
				])
			),
			http.get('/connection-providers', ({ response }) => response(200).json([]))
		);
		render(EnginesPage);

		expect(await screen.findByText('analytics_pg')).toBeTruthy();
		expect(screen.queryByRole('alert')).toBeNull();
	});
});

// #1449: an engine that takes its catalogs from a connection. The page reads
// that, and the TLS risk, from the provider; the kind here is made up.
const experimental = makeProvider({
	kind: 'lakeengine',
	label: 'Lake Engine',
	family: 'engine',
	roles: ['federated_engine'],
	access_modes: [],
	status: { state: 'experimental' },
	catalog_connection_types: ['lakecatalog'],
	config_schema: [
		{ key: 'host', label: 'Host', type: 'text', required: true, secret: false },
		{
			key: 'tls',
			label: 'TLS',
			type: 'bool',
			required: false,
			secret: false,
			default: 'true',
			help: 'Keep the token safe',
			user_token_exposed_when_off: true
		}
	]
});
const source = makeConnection({
	id: '00000000-0000-0000-0000-0000000000b1',
	name: 'lake',
	type: 'lakecatalog'
});

async function openForm(providers = [experimental], connections = [source]) {
	authStore.set(makeMe());
	server.use(
		http.get('/engines', ({ response }) => response(200).json([])),
		http.get('/connection-providers', ({ response }) => response(200).json(providers)),
		http.get('/catalog-connections', ({ response }) => response(200).json(connections))
	);
	render(EnginesPage);
	await screen.findByText('No engines yet');
	await fireEvent.click(screen.getByRole('button', { name: 'Register engine' }));
}

async function fill() {
	await fireEvent.input(screen.getByLabelText('Engine name'), { target: { value: 'lake-sql' } });
	await fireEvent.input(screen.getByLabelText('Host *'), { target: { value: 'sql.example.test' } });
}

const register = () =>
	fireEvent.click(screen.getByRole('button', { name: 'Register', hidden: true }));

// Every field and button of the dialog has a name a screen reader can say.
function expectNamedControls() {
	const dialog = within(screen.getByRole('dialog', { hidden: true }));
	for (const role of ['textbox', 'combobox', 'checkbox', 'button']) {
		const all = dialog.queryAllByRole(role, { hidden: true });
		const named = dialog.queryAllByRole(role, { hidden: true, name: /\S/ });
		expect(named, role).toHaveLength(all.length);
	}
}

describe('registering an engine over a catalog connection', () => {
	it('sends the chosen connection, offering only those the user may change', async () => {
		let submitted: unknown;
		server.use(
			http.post('/engines', async ({ request, response }) => {
				submitted = await request.json();
				return response(201).json(makeEngine({ name: 'lake-sql' }));
			})
		);
		await openForm(
			[experimental],
			[
				source,
				makeConnection({ name: 'view-only', type: 'lakecatalog', allowed_actions: ['view'] }),
				makeConnection({ name: 'other-type', type: 'testdb' })
			]
		);
		expect(screen.getByText('Experimental: it may change.')).toBeTruthy();
		const select = await screen.findByLabelText('Catalog connection *');
		expect(
			within(select)
				.getAllByRole('option', { hidden: true })
				.map((o) => o.textContent)
		).toEqual(['Choose…', 'lake']);
		await fill();

		await register();
		expect(screen.getByRole('alert', { hidden: true }).textContent).toContain(
			'Choose the catalog connection.'
		);
		expect(submitted).toBeUndefined();

		await fireEvent.change(select, { target: { value: source.id } });
		expectNamedControls();
		await register();
		await waitFor(() =>
			expect(submitted).toMatchObject({
				name: 'lake-sql',
				catalog_connection_id: source.id,
				connection: { type: 'lakeengine', config: { host: 'sql.example.test', tls: 'true' } }
			})
		);
	});

	it('says when there is no connection to choose and links to add one', async () => {
		await openForm([experimental], []);
		expect(await screen.findByText(/No connection that you may change/)).toBeTruthy();
		const link = screen.getByRole('link', { name: 'Add a connection', hidden: true });
		expect(link.getAttribute('href')).toContain('connections/new');
		expect(screen.queryByLabelText('Catalog connection *')).toBeNull();
	});

	it('warns while TLS is off', async () => {
		await openForm();
		const tls = screen.getByRole('checkbox', { name: 'TLS', hidden: true }) as HTMLInputElement;
		expect(tls.checked).toBe(true);
		expect(screen.queryByRole('alert', { hidden: true })).toBeNull();
		await fireEvent.click(tls);
		expect(screen.getByRole('alert', { hidden: true }).textContent).toContain(
			'access token crosses the network unencrypted'
		);
		expect(screen.queryByText('Keep the token safe')).toBeNull();
		await fireEvent.click(tls);
		expect(screen.getByText('Keep the token safe')).toBeTruthy();
		expect(screen.queryByRole('alert', { hidden: true })).toBeNull();
	});

	it.each([
		['engine_unreachable', 422, 'Engine unreachable', 'tls: bad certificate'],
		['conflict', 409, 'Name already in use', 'a connection with this name already exists'],
		['validation_error', 422, 'Registration refused', 'must be a connection you manage']
	] as const)('keeps the form and explains %s', async (code, status, title, reason) => {
		server.use(
			http.post('/engines', ({ response }) =>
				response.untyped(
					Response.json({ code, message: 'refused', errors: [{ message: reason }] }, { status })
				)
			)
		);
		await openForm();
		await fireEvent.change(await screen.findByLabelText('Catalog connection *'), {
			target: { value: source.id }
		});
		await fill();
		await register();

		const alert = await screen.findByRole('alert', { hidden: true });
		expect(alert.textContent).toContain(title);
		expect(alert.textContent).toContain(reason);
		expect((screen.getByLabelText('Host *') as HTMLInputElement).value).toBe('sql.example.test');
		expect((screen.getByLabelText('Catalog connection *') as HTMLSelectElement).value).toBe(
			source.id
		);
	});

	it('drops the refusal of the last attempt when a field is missing', async () => {
		server.use(
			http.post('/engines', ({ response }) =>
				response.untyped(Response.json({ code: 'conflict', message: 'taken' }, { status: 409 }))
			)
		);
		await openForm();
		await fireEvent.change(await screen.findByLabelText('Catalog connection *'), {
			target: { value: source.id }
		});
		await fill();
		await register();
		await screen.findByText('Name already in use');

		await fireEvent.input(screen.getByLabelText('Host *'), { target: { value: '' } });
		await register();
		expect(screen.queryByText('Name already in use')).toBeNull();
		expect(screen.getAllByRole('alert', { hidden: true })).toHaveLength(1);
	});

	it('asks another provider for no connection and sends none', async () => {
		let submitted: Record<string, unknown> | undefined;
		server.use(
			http.post('/engines', async ({ request, response }) => {
				submitted = await request.json();
				return response(201).json(makeEngine());
			})
		);
		await openForm([{ ...experimental, catalog_connection_types: undefined }]);
		expect(screen.queryByLabelText('Catalog connection *')).toBeNull();
		await fill();
		await register();
		await waitFor(() => expect(submitted).toBeDefined());
		expect(submitted).not.toHaveProperty('catalog_connection_id');
	});

	it('offers only what the API lists', async () => {
		await openForm([
			makeProvider({ kind: 'plain', label: 'Plain', family: 'engine' }),
			makeProvider({ kind: 'source', label: 'Source only', roles: ['metadata'] })
		]);
		await fireEvent.click(screen.getByRole('combobox', { name: 'Engine kind', hidden: true }));
		expect(
			screen.getAllByRole('option', { hidden: true }).map((o) => o.textContent?.trim())
		).toEqual(['Plain']);
		expect(screen.queryByText('Experimental: it may change.')).toBeNull();
	});

	it('marks an experimental engine in the list', async () => {
		server.use(
			http.get('/engines', ({ response }) =>
				response(200).json([makeEngine({ kind: 'lakeengine', capabilities: caps() })])
			),
			http.get('/connection-providers', ({ response }) => response(200).json([experimental]))
		);
		render(EnginesPage);
		expect((await screen.findAllByText('Experimental')).length).toBeGreaterThan(0);
	});
});
