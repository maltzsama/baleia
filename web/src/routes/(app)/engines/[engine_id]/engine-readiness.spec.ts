import { fireEvent, screen, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../test/server';
import {
	makeCatalog,
	makeCatalogBinding,
	makeConnection,
	makeEngine,
	makeMe,
	makeProvider
} from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import type { components } from '../../../../lib/api/schema';

const ENGINE = '00000000-0000-0000-0000-000000000004';
const state = vi.hoisted(() => ({ tab: '' }));
vi.mock('$app/state', () => ({
	page: {
		get url() {
			return new URL(`http://localhost/engines/x?tab=${state.tab}`);
		},
		params: { engine_id: '00000000-0000-0000-0000-000000000004' }
	}
}));

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

import EngineDetailPage from './+page.svelte';

type Readiness = components['schemas']['EngineReadiness'];
type Binding = components['schemas']['CatalogBinding'];

const followed = makeEngine({
	id: ENGINE,
	name: 'lake',
	kind: 'testsql',
	identity_mode: 'per_user',
	catalog_connection_id: '00000000-0000-0000-0000-0000000000c1'
});

function binding(name: string, n: number, overrides: Partial<Binding> = {}): Binding {
	return makeCatalogBinding({
		id: `00000000-0000-0000-0000-00000000b00${n}`,
		catalog_id: `00000000-0000-0000-0000-00000000c00${n}`,
		engine_catalog_name: name,
		mode: 'adopted',
		allowed_actions: ['view', 'update', 'sync'],
		...overrides
	});
}

function serve({
	engine = followed,
	readiness = { state: 'ready' } as Readiness,
	bindings = [] as Binding[],
	tls = 'true'
} = {}) {
	server.use(
		http.get('/engines/{id}', ({ response }) => response(200).json(engine)),
		http.get('/engines/{id}/impact', ({ response }) =>
			response(200).json({
				managed_bindings: 0,
				native_catalogs: 0,
				grants: 0,
				metrics: 0,
				docs: 0,
				saved_queries_targeting: 0,
				running_executions: 0
			})
		),
		http.get('/engines/{id}/bindings', ({ response }) => response(200).json(bindings)),
		http.get('/engines/{id}/observations', ({ response }) => response(200).json([])),
		http.get('/engines/{id}/reconcile-runs', ({ response }) => response(200).json([])),
		http.get('/engines/{id}/readiness', ({ response }) => response(200).json(readiness)),
		http.get('/connection-providers', ({ response }) =>
			response(200).json([
				makeProvider({
					kind: 'testsql',
					status: { state: 'experimental' },
					config_schema: [
						{
							key: 'secure',
							label: 'TLS',
							type: 'bool',
							required: false,
							secret: false,
							default: 'true',
							user_token_exposed_when_off: true
						}
					]
				})
			])
		),
		http.get('/catalog-connections/{id}', ({ response }) =>
			response(200).json(makeConnection({ config: { secure: tls } }))
		)
	);
}

function open(tab = '') {
	state.tab = tab;
	renderPage(EngineDetailPage, { me: makeMe(), url: `/engines/${ENGINE}` });
}

describe('engine that reaches its users with their own token', () => {
	beforeEach(() => localStorage.clear());

	it('says it is blocked, why and what to fix, and checks again', async () => {
		serve({ readiness: { state: 'blocked' } });
		open();

		expect(await screen.findByText('Blocked: nobody can use this engine')).toBeTruthy();
		expect(screen.getByText(/set mode = "binding"/)).toBeTruthy();
		expect(await screen.findByText('Experimental')).toBeTruthy();
		expect(screen.queryByText(/Without TLS/)).toBeNull();

		server.use(
			http.get('/engines/{id}/readiness', ({ response }) => response(200).json({ state: 'ready' }))
		);
		await fireEvent.click(screen.getByRole('button', { name: 'Check again' }));
		expect(await screen.findByText('You can run queries on this engine.')).toBeTruthy();
	});

	it('says why it was not checked', async () => {
		serve({ readiness: { state: 'not_checked', code: 'user_sign_in_required' } });
		open();

		expect(await screen.findByText('Not checked')).toBeTruthy();
		expect(screen.getByText(/This is a local account/)).toBeTruthy();
	});

	it('shows the failure of the check without losing the page', async () => {
		serve();
		server.use(
			http.get('/engines/{id}/readiness', ({ response }) =>
				response(404).json({ code: 'not_found', message: 'engine not found' })
			)
		);
		open();

		expect(await screen.findByText('Could not check the engine')).toBeTruthy();
		expect(screen.getByText('Guarantees')).toBeTruthy();

		server.use(
			http.get('/engines/{id}/readiness', ({ response }) => response(200).json({ state: 'ready' }))
		);
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(await screen.findByText('You can run queries on this engine.')).toBeTruthy();
	});

	it('warns while the connection has TLS off', async () => {
		serve({ tls: 'false' });
		open();

		expect(await screen.findByText(/Without TLS/)).toBeTruthy();
	});

	it('shows none of it on another kind of engine', async () => {
		// Its bindings and readiness would say otherwise, were they asked for.
		serve({
			engine: makeEngine({ id: ENGINE, identity_mode: 'connection' }),
			bindings: [binding('sales', 1, { enabled: false })],
			tls: 'false'
		});
		let asked = false;
		server.use(
			http.get('/engines/{id}/readiness', ({ response }) => {
				asked = true;
				return response(200).json({ state: 'blocked' });
			})
		);
		open('catalogs');

		expect(await screen.findByText('sales')).toBeTruthy();
		expect(screen.queryByText('Availability')).toBeNull();
		expect(screen.queryByRole('button', { name: /Put back/ })).toBeNull();
		expect(screen.queryByText('Experimental')).toBeNull();
		expect(screen.queryByText(/Without TLS/)).toBeNull();
		await fireEvent.click(screen.getByRole('tab', { name: 'Overview' }));
		expect(await screen.findByText('Guarantees')).toBeTruthy();
		expect(asked).toBe(false);
	});
});

describe('catalogs of an engine that follows a connection', () => {
	beforeEach(() => localStorage.clear());

	const row = async (name: string) =>
		(await screen.findByText(name, { selector: 'td' })).closest('tr') as HTMLElement;

	let engineReads = 0;
	beforeEach(() => (engineReads = 0));

	function catalogs({ disabled = '' } = {}) {
		server.use(
			http.get('/catalogs/{catalog_id}', ({ params, response }) =>
				response(200).json({
					...makeCatalog({
						id: String(params.catalog_id),
						enabled: params.catalog_id !== disabled
					}),
					origin: 'source',
					needs_attention: false,
					table_health: false,
					read_only: false,
					bindings: [
						{
							id: '00000000-0000-0000-0000-00000000d001',
							engine: {
								id: '00000000-0000-0000-0000-00000000e001',
								name: 'warehouse',
								kind: 'testsql',
								class: 'federated'
							},
							engine_catalog_name: 'c',
							mode: 'managed',
							lifecycle_state: 'active'
						}
					]
				})
			),
			http.get('/engines', ({ response }) => {
				engineReads++;
				return response(200).json([
					followed,
					makeEngine({ id: '00000000-0000-0000-0000-00000000e001', name: 'warehouse' })
				]);
			})
		);
	}

	it('says why each catalog is unavailable', async () => {
		serve({
			bindings: [
				binding('withheld_one', 1, { withheld_reason: 'data_policies' }),
				binding('missing_one', 2, {
					sync_status: 'error',
					last_error_code: 'catalog_not_on_engine'
				}),
				binding('off_one', 3, { enabled: false, lifecycle_state: 'disabled' }),
				binding('disabled_one', 4, { enabled: false, lifecycle_state: 'disabled' }),
				binding('fine_one', 5),
				binding('withheld_two', 6, { withheld_reason: 'data_policies' })
			]
		});
		catalogs({ disabled: '00000000-0000-0000-0000-00000000c004' });
		open('catalogs');

		const withheld = within(await row('withheld_one'));
		expect(withheld.getByText(/data policies that this engine does not apply/)).toBeTruthy();
		expect(await withheld.findByText('It stays available on warehouse.')).toBeTruthy();
		expect(withheld.queryByRole('button', { name: /Check/ })).toBeNull();
		expect(within(await row('missing_one')).getByText(/SQE has no catalog/)).toBeTruthy();
		const off = within(await row('off_one'));
		expect(await off.findByText('Taken off this engine by an administrator')).toBeTruthy();
		const disabled = within(await row('disabled_one'));
		expect(await disabled.findByText('The catalog is disabled')).toBeTruthy();
		expect(disabled.queryByRole('button', { name: /Put back/ })).toBeNull();
		expect(within(await row('fine_one')).getByText('Available')).toBeTruthy();
		const second = within(await row('withheld_two'));
		expect(await second.findByText('It stays available on warehouse.')).toBeTruthy();
		expect(engineReads).toBe(1);
		for (const name of [
			'withheld_one',
			'missing_one',
			'off_one',
			'disabled_one',
			'fine_one',
			'withheld_two'
		]) {
			expect(within(await row(name)).queryByRole('button', { name: /Delete/ }), name).toBeNull();
		}
	});

	it('does not say who took a catalog off when it cannot tell, and tries again', async () => {
		serve({ bindings: [binding('sales', 1, { enabled: false })] });
		server.use(
			http.get('/catalogs/{catalog_id}', ({ response }) =>
				response(404).json({ code: 'not_found', message: 'catalog not found' })
			)
		);
		open('catalogs');

		const sales = within(await row('sales'));
		expect(await sales.findByText('Could not load the details of this catalog.')).toBeTruthy();
		expect(sales.getByText('Off this engine')).toBeTruthy();
		expect(sales.queryByRole('button', { name: /Put back/ })).toBeNull();

		catalogs();
		await fireEvent.click(sales.getByRole('button', { name: 'Retry sales' }));
		expect(
			await within(await row('sales')).findByRole('button', { name: 'Put back sales' })
		).toBeTruthy();
		expect(screen.queryByText('Could not load the details of this catalog.')).toBeNull();
	});

	it('takes a catalog off only after saying what follows', async () => {
		let body: unknown;
		serve({ bindings: [binding('sales', 1)] });
		server.use(
			http.patch('/bindings/{id}', async ({ request, response }) => {
				body = await request.json();
				return response(200).json(binding('sales', 1, { enabled: false }));
			})
		);
		open('catalogs');

		await fireEvent.click(await screen.findByRole('button', { name: 'Take off sales' }));
		const dialog = within(await screen.findByRole('dialog'));
		expect(dialog.getByText(/the catalog sync does not/)).toBeTruthy();
		expect(body).toBeUndefined();
		await fireEvent.click(dialog.getByRole('button', { name: 'Take off' }));
		await vi.waitFor(() => expect(body).toEqual({ enabled: false }));
	});

	it('puts a catalog back after a confirmation', async () => {
		let body: unknown;
		serve({ bindings: [binding('sales', 1, { enabled: false })] });
		catalogs();
		server.use(
			http.patch('/bindings/{id}', async ({ request, response }) => {
				body = await request.json();
				return response(200).json(binding('sales', 1));
			})
		);
		open('catalogs');

		await fireEvent.click(await screen.findByRole('button', { name: 'Put back sales' }));
		const dialog = within(await screen.findByRole('dialog'));
		expect(dialog.getByText(/can query it on this engine again/)).toBeTruthy();
		await fireEvent.click(dialog.getByRole('button', { name: 'Put back' }));
		await vi.waitFor(() => expect(body).toEqual({ enabled: true }));
	});

	it('checks a catalog and says when the engine cannot tell', async () => {
		serve({ bindings: [binding('sales', 1)] });
		server.use(
			http.post('/bindings/{id}/sync', ({ response }) =>
				response(409).json(binding('sales', 1, { last_error_code: 'engine_unavailable' }))
			)
		);
		open('catalogs');

		await fireEvent.click(await screen.findByRole('button', { name: 'Check sales' }));
		expect(
			await screen.findByText('The engine could not say whether it has this catalog.')
		).toBeTruthy();
	});

	it('says to sign in when a local account checks a catalog', async () => {
		serve({ bindings: [binding('sales', 1)] });
		server.use(
			http.post('/bindings/{id}/sync', ({ response }) =>
				response(409).json(binding('sales', 1, { last_error_code: 'user_sign_in_required' }))
			)
		);
		open('catalogs');

		await fireEvent.click(await screen.findByRole('button', { name: 'Check sales' }));
		expect((await screen.findByRole('alert')).textContent).toContain(
			'Sign in with an account of the identity provider'
		);
	});

	it('offers no action to who may not change the engine', async () => {
		serve({
			engine: { ...followed, allowed_actions: ['view'] },
			bindings: [binding('sales', 1)]
		});
		open('catalogs');

		expect(await screen.findByText('Available')).toBeTruthy();
		expect(screen.queryByRole('button', { name: /sales/ })).toBeNull();
	});
});
