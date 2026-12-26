import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { tick } from 'svelte';
import { page } from '$app/state';
import * as connections from '#lib/connections/api.js';
import { http, server } from '../../../../test/server';
import {
	asViewer,
	makeBindingSupport,
	makeCatalog,
	makeConnection,
	makeEngine,
	makeMe,
	makeProvider,
	makeTestResult
} from '../../../../test/factories';
import { renderPage } from '../../../../test/render';

const CONNECTION = '00000000-0000-0000-0000-0000000000e1';
const ENGINE = '00000000-0000-0000-0000-000000000004';
const OTHER = '00000000-0000-0000-0000-0000000000e9';
vi.mock('$app/state', async () => {
	const { SvelteURL } = await import('svelte/reactivity');
	const url = new SvelteURL('http://localhost/connections/');
	return {
		page: {
			url,
			get params() {
				return { connection_id: url.pathname.split('/')[2] };
			}
		}
	};
});

import ConnectionDetailPage from './+page.svelte';

const topicsProvider = makeProvider({
	catalog_schema: [{ key: 'topics', label: 'Topics', type: 'text', required: true, secret: false }]
});

function mockApi() {
	server.use(
		http.get('/catalog-connections/{id}', ({ response }) =>
			response(200).json(makeConnection({ id: CONNECTION, name: 'stream' }))
		),
		http.get('/connections/{connection_id}/catalogs', ({ response }) => response(200).json([])),
		http.get('/engines', ({ response }) =>
			response(200).json([makeEngine({ id: ENGINE, class: 'federated', name: 'trino' })])
		),
		http.get('/catalog-connections/{id}/impact', ({ response }) =>
			response(200).json({ catalogs: 0, bindings: 0, running_executions: 0 })
		),
		http.get('/engines/{id}/binding-support', ({ response }) =>
			response(200).json({ testdb: makeBindingSupport() })
		),
		http.get('/audit/events', ({ response }) => response(200).json({ items: [] }))
	);
}

describe('connection detail', () => {
	beforeEach(() => {
		(page.url as URL).pathname = `/connections/${CONNECTION}`;
		localStorage.clear();
		mockApi();
	});

	it('asks for the catalog configuration the type declares when adding a catalog', async () => {
		const bodies: Record<string, unknown>[] = [];
		server.use(
			http.get('/connection-providers', ({ response }) => response(200).json([topicsProvider])),
			http.post('/connections/{connection_id}/catalogs', async ({ request, response }) => {
				bodies.push((await request.json()) as Record<string, unknown>);
				return response(201).json([]);
			})
		);
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });

		await fireEvent.click(await screen.findByRole('button', { name: 'Add catalog' }));
		const add = (await screen.findByRole('button', { name: 'Add' })) as HTMLButtonElement;
		expect(add.disabled).toBe(true);
		await fireEvent.input(screen.getByLabelText('Topics *'), { target: { value: 'orders' } });
		expect(add.disabled).toBe(false);
		await fireEvent.click(add);

		await waitFor(() => expect(bodies).toHaveLength(1));
		expect(bodies[0]).toMatchObject({ config: { topics: 'orders' } });
	});

	it('shows the Trino name only of a catalog that has one', async () => {
		server.use(
			http.get('/connections/{connection_id}/catalogs', ({ response }) =>
				response(200).json([
					makeCatalog({ name: 'sales', trino_catalog_name: undefined }),
					makeCatalog({
						id: '00000000-0000-0000-0000-0000000000f2',
						name: 'orders',
						trino_catalog_name: 'orders_sql'
					})
				])
			),
			http.get('/connection-providers', ({ response }) => response(200).json([makeProvider()]))
		);
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });

		const orders = await screen.findByRole('button', { name: 'orders' });
		expect(orders.closest('li')?.textContent).toContain('orders_sql');
		const sales = screen.getByRole('button', { name: 'sales' });
		expect(sales.closest('li')?.children).toHaveLength(1);
	});

	// #1259: the details page edits too, and tests the edit before it is saved.
	it('edits the connection from its details page and tests the changes first', async () => {
		let sent: unknown;
		server.use(
			http.get('/connection-providers', ({ response }) => response(200).json([makeProvider()])),
			http.post('/catalog-connections/{id}/test-changes', async ({ request, response }) => {
				sent = await request.json();
				return response(200).json(makeTestResult());
			}),
			http.patch('/catalog-connections/{id}', async ({ request, response }) => {
				const body = (await request.json()) as { name: string };
				return response(200).json(makeConnection({ id: CONNECTION, name: body.name }));
			})
		);
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });

		await fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
		await fireEvent.input(await screen.findByLabelText('Connection name'), {
			target: { value: 'renamed' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Test changes' }));
		expect(await screen.findByText('All checks passed')).toBeTruthy();
		expect(sent).toMatchObject({ name: 'renamed' });

		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(await screen.findByRole('heading', { name: 'renamed' })).toBeTruthy();
	});

	it('drops a stored test that answers after the connection was saved', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/connection-providers', ({ response }) => response(200).json([makeProvider()])),
			http.post('/catalog-connections/{id}/test', async ({ response }) => {
				await gate;
				return response(200).json(makeTestResult());
			}),
			http.patch('/catalog-connections/{id}', async ({ response }) =>
				response(200).json(makeConnection({ id: CONNECTION, name: 'stream' }))
			)
		);
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });

		await fireEvent.click(await screen.findByRole('button', { name: 'Test' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
		await fireEvent.click(await screen.findByRole('button', { name: 'Save' }));
		await waitFor(() => expect(screen.queryByRole('button', { name: 'Save' })).toBeNull());
		release();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(screen.queryByText('All checks passed')).toBeNull();
	});

	it('hides Edit from someone who may not update the connection', async () => {
		server.use(
			http.get('/catalog-connections/{id}', ({ response }) =>
				response(200).json(asViewer(makeConnection({ id: CONNECTION, name: 'stream' })))
			)
		);
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });
		await screen.findByRole('heading', { name: 'stream' });
		expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull();
	});

	it('keeps the page and shows the error when the providers cannot be loaded', async () => {
		server.use(http.get('/connection-providers', () => HttpResponse.error()));
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });

		await fireEvent.click(await screen.findByRole('button', { name: 'Add catalog' }));
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.getByText('stream')).toBeTruthy();
	});

	it('keeps the current connection when an earlier connection loads last', async () => {
		let release = () => {};
		const oldResponse = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/catalog-connections/{id}', async ({ params, response }) => {
				if (params.id === CONNECTION) await oldResponse;
				return response(200).json(
					makeConnection({ id: params.id, name: params.id === OTHER ? 'current' : 'old' })
				);
			})
		);
		const get = vi.spyOn(connections, 'getConnection');
		try {
			renderPage(ConnectionDetailPage, { me: makeMe() });
			await waitFor(() => expect(get).toHaveBeenCalledWith(CONNECTION));
			(page.url as URL).pathname = `/connections/${OTHER}`;
			await screen.findByRole('heading', { name: 'current' });
			release();
			await get.mock.results[0].value;
			await tick();
			expect(screen.queryByRole('heading', { name: 'old' })).toBeNull();
			expect(screen.getByRole('heading', { name: 'current' })).toBeTruthy();
		} finally {
			release();
			get.mockRestore();
		}
	});

	// #1164: the impact comes from the endpoint when the dialog opens, not from
	// the page load.
	it('loads the impact when the delete dialog opens', async () => {
		let impactCalls = 0;
		server.use(
			http.get('/catalog-connections/{id}/impact', ({ response }) => {
				impactCalls++;
				return response(200).json({ catalogs: 2, bindings: 1, running_executions: 0 });
			})
		);
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });
		expect(await screen.findByText('stream')).toBeTruthy();
		expect(impactCalls).toBe(0);

		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Delete connection' }));
		const confirm = dialog.getByRole<HTMLButtonElement>('button', { name: 'Delete connection' });
		expect(await dialog.findByText('2 catalog(s) and 1 binding(s) depend on it.')).toBeTruthy();
		expect(impactCalls).toBe(1);

		await fireEvent.input(dialog.getByLabelText('Type "stream" to confirm'), {
			target: { value: 'stream' }
		});
		expect(confirm.disabled).toBe(false);
	});

	// #1231: the API refuses to delete a connection that backs an engine (409), so
	// the page says the engine goes first, links to it and blocks confirmation, as
	// the connections list does.
	it('says the engine must be deleted first, links to it and blocks confirmation (#1231)', async () => {
		server.use(
			http.get('/catalog-connections/{id}/impact', ({ response }) =>
				response(200).json({
					engine: { id: ENGINE, name: 'warehouse' },
					catalogs: 2,
					bindings: 1,
					running_executions: 0
				})
			)
		);
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });
		expect(await screen.findByText('stream')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Delete connection' }));
		expect(await dialog.findByText('Its engine warehouse must be deleted first.')).toBeTruthy();
		expect(dialog.queryByText(/Deletes the engine/)).toBeNull();
		const link = dialog.getByRole('link', { name: 'Go to engine warehouse' });
		expect(link.getAttribute('href')).toContain(`/engines/${ENGINE}`);

		await fireEvent.input(dialog.getByLabelText('Type "stream" to confirm'), {
			target: { value: 'stream' }
		});
		expect(
			dialog.getByRole<HTMLButtonElement>('button', { name: 'Delete connection' }).disabled
		).toBe(true);
	});

	it('shows no engine warning for a connection that backs none (#1231)', async () => {
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });
		expect(await screen.findByText('stream')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Delete connection' }));
		await dialog.findByText(/depend on it/);
		expect(dialog.queryByText(/must be deleted first/)).toBeNull();
		expect(dialog.queryByRole('link')).toBeNull();
	});
});

// #1170: the connection detail creates every output with distinct names.
describe('connection detail multi-output catalogs', () => {
	it('sends a distinct catalog per connector for a long name', async () => {
		(page.url as URL).pathname = `/connections/${CONNECTION}`;
		localStorage.clear();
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
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });

		await fireEvent.click(await screen.findByRole('button', { name: 'Add catalog' }));
		await screen.findByRole('button', { name: 'Add' });
		await fireEvent.input(screen.getByLabelText('Name'), { target: { value: 'a'.repeat(62) } });
		await fireEvent.click(await screen.findByRole('button', { name: 'Add' }));

		await waitFor(() => expect(bodies).toHaveLength(1));
		const sent = (bodies[0].catalogs as { trino_catalog_name: string }[]).map(
			(item) => item.trino_catalog_name
		);
		expect(sent).toHaveLength(2);
		expect(new Set(sent).size).toBe(2);
		for (const name of sent) expect(name).toMatch(/^[a-z][a-z0-9_]{0,61}$/);
	});
});

// #1230: the connection page offers what the connection's allowed_actions list.
describe('connection detail actions', () => {
	beforeEach(() => {
		(page.url as URL).pathname = `/connections/${CONNECTION}`;
		localStorage.clear();
		mockApi();
	});

	it('hides Test, Delete and Add catalog from a view-only user', async () => {
		server.use(
			http.get('/catalog-connections/{id}', ({ response }) =>
				response(200).json(asViewer(makeConnection({ id: CONNECTION, name: 'stream' })))
			)
		);
		renderPage(ConnectionDetailPage, { me: makeMe(), url: `/connections/${CONNECTION}` });
		await screen.findByText('stream');

		for (const name of ['Test', 'Delete', 'Add catalog']) {
			expect(screen.queryByRole('button', { name })).toBeNull();
		}
	});
});
