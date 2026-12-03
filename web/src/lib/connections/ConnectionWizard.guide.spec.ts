import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import {
	makeBindingSupport,
	makeCatalog,
	makeCategory,
	makeCreatedConnection,
	makeEngine,
	makeMetadataCatalog,
	makeProvider,
	makeTestResult,
	makeWorkspace
} from '../../test/factories';
import { http, server } from '../../test/server';
import ConnectionWizard from './ConnectionWizard.svelte';

const ENGINE = '00000000-0000-0000-0000-000000000004';
const OTHER_CONNECTION = '00000000-0000-0000-0000-000000000009';
const CATALOG = '00000000-0000-0000-0000-0000000000e2';
const WS = '00000000-0000-0000-0000-000000000001';

const testdb = makeProvider({ docs_path: 'connections/testdb' });
const other = makeProvider({
	kind: 'otherdb',
	label: 'Other Database',
	description: 'Reads events',
	roles: ['metadata'],
	access_modes: ['federated']
});
const planned = makeProvider({
	kind: 'soonbase',
	label: 'Soon Base',
	status: { state: 'planned' }
});

function mockApi(providers = [testdb, other, planned]) {
	server.use(
		http.get('/connection-providers', ({ response }) => response(200).json(providers)),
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
			response(200).json({ testdb: makeBindingSupport(), otherdb: makeBindingSupport() })
		),
		http.post('/catalog-connections/test', ({ response }) => response(200).json(makeTestResult())),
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
	await fireEvent.input(screen.getByLabelText('Database *'), { target: { value: 'analytics' } });
	await fireEvent.input(screen.getByLabelText('Password *'), { target: { value: 'secret' } });
}

describe('ConnectionWizard provider step (#1260)', () => {
	beforeEach(() => mockApi());

	it('searches providers by name, description and role, and counts them', async () => {
		render(ConnectionWizard);
		await screen.findByText('Test Database');
		expect(screen.getByText('3 providers')).toBeTruthy();

		const field = screen.getByLabelText('Search providers');
		await fireEvent.input(field, { target: { value: 'events' } });
		expect(screen.queryByText('Test Database')).toBeNull();
		expect(screen.getByText('Other Database')).toBeTruthy();
		expect(screen.getByText('1 provider')).toBeTruthy();

		// A role, as the person reads it.
		await fireEvent.input(field, { target: { value: 'query directly' } });
		expect(screen.getByText('Test Database')).toBeTruthy();
		expect(screen.queryByText('Other Database')).toBeNull();
	});

	it('says when nothing matches and clears the search', async () => {
		render(ConnectionWizard);
		await screen.findByText('Test Database');
		await fireEvent.input(screen.getByLabelText('Search providers'), {
			target: { value: 'zzz' }
		});
		expect(screen.getByText('No provider matches “zzz”')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Clear search' }));
		expect(screen.getByText('Test Database')).toBeTruthy();
	});

	it('links each provider to its page, or to the guides when it has none', async () => {
		render(ConnectionWizard);
		await screen.findByText('Test Database');
		const own = screen.getByRole('link', { name: /Documentation for Test Database/ });
		expect(own.getAttribute('href')).toBe('https://baleia.galileostd.io/docs/connections/testdb');
		expect(own.getAttribute('target')).toBe('_blank');
		expect(own.getAttribute('rel')).toBe('noopener noreferrer');
		expect(own.getAttribute('aria-label')).toContain('opens in a new tab');

		// Two providers have no page of their own: both point at the guides.
		const guides = screen.getAllByRole('link', { name: /Provider guides/ });
		expect(guides).toHaveLength(2);
		for (const link of guides) {
			expect(link.getAttribute('href')).toBe('https://baleia.galileostd.io/docs/connections');
		}
	});

	it('lets the search and the cards be used from the keyboard', async () => {
		render(ConnectionWizard);
		const card = (await screen.findByText('Test Database')).closest('button') as HTMLButtonElement;
		expect(card.tagName).toBe('BUTTON');
		expect(card.getAttribute('aria-pressed')).toBe('false');
		// A provider that cannot be created is not a control that does something.
		const soon = screen.getByText('Soon Base').closest('button') as HTMLButtonElement;
		expect(soon.disabled).toBe(true);
	});
});

describe('ConnectionWizard progress and going back (#1260)', () => {
	beforeEach(() => mockApi());

	it('shows where the person is and returns to a completed step with the values kept', async () => {
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));

		const progress = screen.getByRole('navigation', { name: 'Connection setup progress' });
		expect(progress.querySelector('[aria-current="step"]')?.textContent).toContain('3. Usage');

		// The first two steps are done and can be opened again.
		await fireEvent.click(within(progress).getByRole('button', { name: /Settings/ }));
		expect((screen.getByLabelText('Connection name *') as HTMLInputElement).value).toBe(
			'analytics'
		);
		expect((screen.getByLabelText('Host *') as HTMLInputElement).value).toBe('db');

		await fireEvent.click(
			within(screen.getByRole('navigation', { name: 'Connection setup progress' })).getByRole(
				'button',
				{ name: /Provider/ }
			)
		);
		expect(await screen.findByLabelText('Search providers')).toBeTruthy();
	});

	it('keeps the form when the same provider is chosen again', async () => {
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Back' }));
		await fireEvent.click((await screen.findByText('Test Database')).closest('button')!);
		expect(screen.queryByRole('dialog')).toBeNull();
		expect((screen.getByLabelText('Connection name *') as HTMLInputElement).value).toBe(
			'analytics'
		);
		expect((screen.getByLabelText('Password *') as HTMLInputElement).value).toBe('secret');
	});

	it('asks before another provider clears what was typed, and keeps it on cancel', async () => {
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Back' }));
		await fireEvent.click((await screen.findByText('Other Database')).closest('button')!);

		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByText('Change the provider?')).toBeTruthy();
		expect(within(dialog).getByText(/cleared/)).toBeTruthy();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		// Still on the provider step, nothing cleared.
		await fireEvent.click((await screen.findByText('Test Database')).closest('button')!);
		expect((screen.getByLabelText('Connection name *') as HTMLInputElement).value).toBe(
			'analytics'
		);
	});

	it('switches without asking when nothing was typed, and clears after a confirmation', async () => {
		const first = render(ConnectionWizard);
		await fireEvent.click((await screen.findByText('Test Database')).closest('button')!);
		await fireEvent.click(screen.getByRole('button', { name: 'Back' }));
		await fireEvent.click(screen.getByText('Other Database').closest('button')!);
		expect(screen.queryByRole('dialog')).toBeNull();
		expect(screen.getByRole('heading', { name: 'Other Database' })).toBeTruthy();
		first.unmount();

		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Back' }));
		await fireEvent.click((await screen.findByText('Other Database')).closest('button')!);
		const dialog = await screen.findByRole('dialog');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Change provider' }));
		expect(await screen.findByRole('heading', { name: 'Other Database' })).toBeTruthy();
		expect((screen.getByLabelText('Connection name *') as HTMLInputElement).value).toBe('');
	});
});

describe('ConnectionWizard loading providers (#1260)', () => {
	it('lets the person retry when the providers fail to load', async () => {
		let failing = true;
		mockApi();
		server.use(
			http.get('/connection-providers', ({ response }) =>
				failing
					? HttpResponse.json({ code: 'service_unavailable', message: 'down' }, { status: 503 })
					: response(200).json([testdb])
			)
		);
		render(ConnectionWizard);
		const retry = await screen.findByRole('button', { name: 'Retry' });
		failing = false;
		await fireEvent.click(retry);
		expect(await screen.findByText('Test Database')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull();
	});
});

describe('ConnectionWizard next actions (#1260)', () => {
	const full = ['view', 'run', 'manage_grants', 'update'] as const;

	async function create(opts: {
		workspaces?: ReturnType<typeof makeWorkspace>[];
		visible?: string[];
		created?: Parameters<typeof makeCreatedConnection>[0];
		nextActions?: boolean;
	}) {
		mockApi([testdb]);
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json(opts.workspaces ?? [])),
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json((opts.visible ?? []).map((id) => makeMetadataCatalog({ id })))
			),
			http.post('/workspaces/{id}/catalog-access', ({ response }) =>
				response(201).json({ catalog_id: CATALOG, granted_at: '2026-01-01T00:00:00Z' })
			),
			http.post('/catalog-connections', ({ response }) =>
				response(201).json(
					makeCreatedConnection({
						catalogs: [makeCatalog({ id: CATALOG })],
						engine: makeEngine({ id: ENGINE, name: 'analytics-engine' }),
						...opts.created
					})
				)
			)
		);
		render(ConnectionWizard, { props: { nextActions: opts.nextActions ?? true } });
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /^Direct/ }));
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		await screen.findByText('Tested');
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		await screen.findByText('Created');
	}

	it('offers both actions when the catalogs are ready and a workspace can use them', async () => {
		await create({
			workspaces: [makeWorkspace({ id: WS, name: 'Team', allowed_actions: [...full] })],
			visible: [CATALOG]
		});
		const explore = await screen.findByRole('link', { name: 'Explore data' });
		expect(explore.getAttribute('href')).toBe(`/data?ws=${WS}&catalog=${CATALOG}`);
		expect(screen.getByRole('link', { name: 'Write a query' }).getAttribute('href')).toBe(
			`/sql?ws=${WS}`
		);
		expect(screen.getAllByText('In the workspace Team')).toHaveLength(2);
	});

	it('explains that access is missing, and offers the actions after a grant', async () => {
		await create({
			workspaces: [makeWorkspace({ id: WS, name: 'Team', allowed_actions: [...full] })],
			visible: []
		});
		expect(await screen.findAllByText(/Grant access above/)).toHaveLength(2);
		expect(screen.queryByRole('link', { name: 'Explore data' })).toBeNull();

		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([makeMetadataCatalog({ id: CATALOG })])
			)
		);
		await fireEvent.click(screen.getByRole('button', { name: 'Grant' }));
		expect(await screen.findByRole('link', { name: 'Explore data' })).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Write a query' })).toBeTruthy();
	});

	it('tells the person to ask an administrator when they cannot grant', async () => {
		await create({ workspaces: [] });
		expect((await screen.findAllByText(/Ask a workspace administrator/)).length).toBe(2);
	});

	it('waits for the engine to apply the catalogs', async () => {
		await create({
			workspaces: [makeWorkspace({ id: WS, allowed_actions: [...full] })],
			visible: [CATALOG],
			created: { catalogs: [makeCatalog({ id: CATALOG, sync_status: 'pending' })] }
		});
		expect(await screen.findAllByText(/once the engine has applied the catalogs/)).toHaveLength(2);
		expect(screen.queryByRole('link', { name: 'Write a query' })).toBeNull();
	});

	it('explores a connection without an engine but cannot write a query on it', async () => {
		await create({
			workspaces: [makeWorkspace({ id: WS, allowed_actions: [...full] })],
			visible: [CATALOG],
			created: { engine: null }
		});
		expect(await screen.findByRole('link', { name: 'Explore data' })).toBeTruthy();
		expect(screen.queryByRole('link', { name: 'Write a query' })).toBeNull();
		expect(screen.getByText(/has no query engine to run SQL on/)).toBeTruthy();
	});

	it('does not offer a query where the person cannot run one', async () => {
		await create({
			workspaces: [
				makeWorkspace({
					id: WS,
					name: 'Reading room',
					allowed_actions: ['view', 'manage_grants']
				})
			],
			visible: [CATALOG]
		});
		expect(await screen.findByRole('link', { name: 'Explore data' })).toBeTruthy();
		expect(screen.queryByRole('link', { name: 'Write a query' })).toBeNull();
		expect(screen.getByText('You cannot run queries in Reading room.')).toBeTruthy();
	});

	it('stays out of the way when the host asks for no next actions', async () => {
		await create({
			workspaces: [makeWorkspace({ id: WS, allowed_actions: [...full] })],
			visible: [CATALOG],
			nextActions: false
		});
		expect(screen.queryByText('What to do next')).toBeNull();
		expect(screen.queryByRole('link', { name: 'Explore data' })).toBeNull();
	});

	it('offers the actions in a workspace where the person can query but not grant', async () => {
		await create({
			workspaces: [makeWorkspace({ id: WS, name: 'Analysts', allowed_actions: ['view', 'run'] })],
			visible: [CATALOG]
		});
		expect(await screen.findByRole('link', { name: 'Explore data' })).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Write a query' })).toBeTruthy();
		// They cannot grant, so there is no grant form.
		expect(screen.queryByRole('button', { name: 'Grant' })).toBeNull();
	});

	it('sends each action to a workspace that allows it', async () => {
		const reader = '00000000-0000-0000-0000-0000000000a1';
		await create({
			workspaces: [
				makeWorkspace({ id: reader, name: 'Reader', allowed_actions: ['view'] }),
				makeWorkspace({ id: WS, name: 'Runner', allowed_actions: ['view', 'run'] })
			],
			visible: [CATALOG]
		});
		const query = await screen.findByRole('link', { name: 'Write a query' });
		expect(query.getAttribute('href')).toBe(`/sql?ws=${WS}`);
		expect(screen.getByRole('link', { name: 'Explore data' })).toBeTruthy();
	});

	it('says it is checking before it says anything about access', async () => {
		let release = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		mockApi([testdb]);
		server.use(
			http.get('/workspaces', ({ response }) =>
				response(200).json([makeWorkspace({ id: WS, allowed_actions: [...full] })])
			),
			http.get('/workspaces/{id}/metadata/catalogs', async ({ response }) => {
				await gate;
				return response(200).json([makeMetadataCatalog({ id: CATALOG })]);
			}),
			http.post('/catalog-connections', ({ response }) =>
				response(201).json(
					makeCreatedConnection({
						catalogs: [makeCatalog({ id: CATALOG })],
						engine: makeEngine({ id: ENGINE })
					})
				)
			)
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /^Direct/ }));
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		await screen.findByText('Tested');
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));

		expect(await screen.findByText('Checking who can see the catalogs…')).toBeTruthy();
		expect(screen.queryByText(/Grant access above/)).toBeNull();
		release();
		expect(await screen.findByRole('link', { name: 'Explore data' })).toBeTruthy();
	});

	it('lets the person retry a failed access check without creating anything again', async () => {
		let failing = true;
		let created = 0;
		mockApi([testdb]);
		server.use(
			http.get('/workspaces', ({ response }) =>
				response(200).json([makeWorkspace({ id: WS, allowed_actions: [...full] })])
			),
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				failing
					? HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
					: response(200).json([makeMetadataCatalog({ id: CATALOG })])
			),
			http.post('/catalog-connections', ({ response }) => {
				created += 1;
				return response(201).json(
					makeCreatedConnection({
						catalogs: [makeCatalog({ id: CATALOG })],
						engine: makeEngine({ id: ENGINE })
					})
				);
			})
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /^Direct/ }));
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		await screen.findByText('Tested');
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));

		expect((await screen.findAllByText(/Could not check which workspaces/)).length).toBe(2);
		expect(screen.queryByText(/Grant access above/)).toBeNull();

		failing = false;
		const section = screen.getByRole('region', { name: 'What to do next' });
		await fireEvent.click(within(section).getByRole('button', { name: 'Retry' }));
		expect(await screen.findByRole('link', { name: 'Explore data' })).toBeTruthy();
		expect(created).toBe(1);
	});

	it('shows a failed workspace list with a retry instead of asking for an administrator', async () => {
		let failing = true;
		mockApi([testdb]);
		server.use(
			http.get('/workspaces', ({ response }) =>
				failing
					? HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
					: response(200).json([makeWorkspace({ id: WS, allowed_actions: [...full] })])
			),
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
				response(200).json([makeMetadataCatalog({ id: CATALOG })])
			),
			http.post('/catalog-connections', ({ response }) =>
				response(201).json(
					makeCreatedConnection({
						catalogs: [makeCatalog({ id: CATALOG })],
						engine: makeEngine({ id: ENGINE })
					})
				)
			)
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /^Direct/ }));
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		await screen.findByText('Tested');
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));

		const alert = await screen.findByRole('alert');
		expect(alert.textContent).toContain('Could not load your workspaces');
		expect(screen.queryByText(/Ask a workspace administrator/)).toBeNull();

		failing = false;
		await fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }));
		expect(await screen.findByRole('link', { name: 'Explore data' })).toBeTruthy();
		expect(screen.queryByRole('alert')).toBeNull();
	});
});

describe('ConnectionWizard while the connection is being created (#1260)', () => {
	it('does not let the person go back to a completed step', async () => {
		mockApi([testdb]);
		let release = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.post('/catalog-connections', async ({ response }) => {
				await gate;
				return response(201).json(makeCreatedConnection());
			})
		);
		render(ConnectionWizard);
		await fillConfiguration();
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('radio', { name: /^Direct/ }));
		await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		await screen.findByText('Tested');

		const progress = () => screen.getByRole('navigation', { name: 'Connection setup progress' });
		expect(within(progress()).getAllByRole('button')).toHaveLength(3);
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		await waitFor(() => expect(within(progress()).queryAllByRole('button')).toHaveLength(0));
		release();
		expect(await screen.findByText('Created')).toBeTruthy();
	});
});

describe('ConnectionWizard category search (#1260)', () => {
	it('finds a provider by its category when the categories request failed', async () => {
		mockApi([makeProvider({ category: 'catalog_manager' }), other]);
		server.use(
			http.get('/connection-categories', () =>
				HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
			)
		);
		render(ConnectionWizard);
		await screen.findByText('Test Database');
		await fireEvent.input(screen.getByLabelText('Search providers'), {
			target: { value: 'catalog manager' }
		});
		expect(screen.getByText('Test Database')).toBeTruthy();
		expect(screen.queryByText('Other Database')).toBeNull();
	});
});
