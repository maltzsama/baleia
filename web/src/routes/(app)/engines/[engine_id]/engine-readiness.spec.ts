import { fireEvent, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../test/server';
import {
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
		expect(screen.queryByText('Experimental')).toBeNull();
		expect(screen.queryByText(/Without TLS/)).toBeNull();
		await fireEvent.click(screen.getByRole('tab', { name: 'Overview' }));
		expect(await screen.findByText('Guarantees')).toBeTruthy();
		expect(asked).toBe(false);
	});
});
