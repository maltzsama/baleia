import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { tick } from 'svelte';
import { beforeEach, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import * as catalogs from '#lib/catalogs/admin.js';
import * as connections from '#lib/connections/api.js';
import { toasts } from '#lib/ui/toasts.svelte.js';
import {
	makeBindingSupport,
	makeCatalog,
	makeCatalogBinding,
	makeEngine,
	makeWorkspace
} from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import { http, server } from '../../../../test/server';
import CatalogDetailPage from './+page.svelte';

const OLD = '00000000-0000-0000-0000-0000000000e2';
const CURRENT = '00000000-0000-0000-0000-0000000000e9';
const WORKSPACE = '00000000-0000-0000-0000-000000000001';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', async () => {
	const { SvelteURL } = await import('svelte/reactivity');
	const url = new SvelteURL('http://localhost/catalogs/');
	return {
		page: {
			url,
			get params() {
				return { catalog_id: url.pathname.split('/')[2] };
			}
		}
	};
});

function summary(
	id: string,
	overrides: Partial<catalogs.CatalogSummary> = {}
): catalogs.CatalogSummary {
	return {
		...makeCatalog({ id, name: id === OLD ? 'old catalog' : 'current catalog' }),
		origin: 'source' as const,
		allowed_actions: ['view', 'grant', 'delete', 'sync_metadata', 'create_binding'],
		provider_kind: 'testdb',
		bindings: [],
		needs_attention: false,
		table_health: false,
		read_only: false,
		...overrides
	};
}

beforeEach(() => {
	(page.url as URL).pathname = `/catalogs/${OLD}`;
	(page.url as URL).search = '';
	server.use(
		http.get('/catalogs/{catalog_id}', ({ params, response }) =>
			response(200).json(summary(params.catalog_id))
		),
		http.get('/engines', ({ response }) => response(200).json([])),
		http.get('/catalogs/{id}/bindings', ({ response }) => response(200).json([])),
		http.get('/catalogs/{catalog_id}/metadata/sync-runs', ({ response }) => response(200).json([])),
		http.get('/catalogs/{catalog_id}/grants', ({ response }) => response(200).json([])),
		http.get('/catalogs/{catalog_id}/impact', ({ response }) =>
			response(200).json({
				bindings: 0,
				grants: 0,
				saved_queries_targeting: 0,
				metrics: 0,
				docs: 0,
				running_executions: 0
			})
		),
		http.get('/catalog-grants', ({ response }) => response(200).json([])),
		http.get('/workspaces', ({ response }) => response(200).json([]))
	);
});

it('keeps the current catalog when an earlier catalog loads last', async () => {
	let release = () => {};
	const oldResponse = new Promise<void>((resolve) => (release = resolve));
	server.use(
		http.get('/catalogs/{catalog_id}', async ({ params, response }) => {
			if (params.catalog_id === OLD) await oldResponse;
			return response(200).json(summary(params.catalog_id));
		})
	);
	const get = vi.spyOn(catalogs, 'getCatalog');
	const listBindings = vi.spyOn(connections, 'listCatalogBindings');
	try {
		renderPage(CatalogDetailPage);
		await waitFor(() => expect(get).toHaveBeenCalledWith(OLD));
		(page.url as URL).pathname = `/catalogs/${CURRENT}`;
		await screen.findByRole('heading', { name: 'current catalog' });
		release();
		await get.mock.results[0].value;
		await tick();
		expect(listBindings.mock.calls).toEqual([[CURRENT]]);
		expect(screen.queryByRole('heading', { name: 'old catalog' })).toBeNull();
		expect(screen.getByRole('heading', { name: 'current catalog' })).toBeTruthy();
	} finally {
		release();
		get.mockRestore();
		listBindings.mockRestore();
	}
});

it.each([true, false])('ignores late catalog dependencies (success: %s)', async (success) => {
	(page.url as URL).search = '?tab=bindings';
	let release = () => {};
	const oldResponse = new Promise<void>((resolve) => (release = resolve));
	server.use(
		http.get('/catalogs/{id}/bindings', async ({ params, response }) => {
			if (params.id === OLD) {
				await oldResponse;
				if (!success) {
					return HttpResponse.json(
						{ code: 'service_unavailable', message: 'unavailable' },
						{ status: 503 }
					);
				}
			}
			return response(200).json([
				makeCatalogBinding({
					engine_catalog_name: params.id === OLD ? 'old binding' : 'current binding'
				})
			]);
		})
	);
	const listBindings = vi.spyOn(connections, 'listCatalogBindings');
	try {
		renderPage(CatalogDetailPage);
		await waitFor(() => expect(listBindings).toHaveBeenCalledWith(OLD));
		(page.url as URL).pathname = `/catalogs/${CURRENT}`;
		await screen.findByText('current binding');
		release();
		const oldLoad = listBindings.mock.results[0].value;
		if (success) await oldLoad;
		else await expect(oldLoad).rejects.toBeDefined();
		await tick();
		expect(screen.getByText('current binding')).toBeTruthy();
		expect(screen.queryByText('old binding')).toBeNull();
		expect(screen.queryByRole('alert')).toBeNull();
	} finally {
		release();
		listBindings.mockRestore();
	}
});

it('drops the previous bindings and confirmation when the next catalog fails to load its bindings', async () => {
	(page.url as URL).search = '?tab=bindings';
	let release = () => {};
	const currentBindings = new Promise<void>((resolve) => (release = resolve));
	server.use(
		http.get('/catalogs/{id}/bindings', async ({ params, response }) => {
			if (params.id === OLD) {
				return response(200).json([
					makeCatalogBinding({ engine_catalog_name: 'old binding', mode: 'adopted' })
				]);
			}
			await currentBindings;
			return HttpResponse.json(
				{ code: 'service_unavailable', message: 'unavailable' },
				{ status: 503 }
			);
		})
	);
	try {
		renderPage(CatalogDetailPage);
		await screen.findByText('old binding');
		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		await screen.findByRole('dialog', { name: 'Delete catalog' });
		(page.url as URL).pathname = `/catalogs/${CURRENT}`;
		await tick();
		expect(screen.queryByRole('dialog', { name: 'Delete catalog' })).toBeNull();
		expect(screen.queryByText('old binding')).toBeNull();
		release();
		await screen.findByText('Could not load the catalog');
		expect(screen.queryByText('old binding')).toBeNull();
		expect(screen.queryByRole('button', { name: 'Add binding' })).toBeNull();
	} finally {
		release();
	}
});

it.each([
	{ actions: ['view', 'update'] as const, edit: true, remove: false },
	{ actions: ['view', 'delete'] as const, edit: false, remove: true }
])('gates catalog actions independently ($actions)', async ({ actions, edit, remove }) => {
	server.use(
		http.get('/catalogs/{catalog_id}', ({ response }) =>
			response(200).json(summary(OLD, { allowed_actions: [...actions] }))
		)
	);
	renderPage(CatalogDetailPage);
	await screen.findByRole('heading', { name: 'old catalog' });
	expect(!!screen.queryByRole('button', { name: 'Edit' })).toBe(edit);
	expect(!!screen.queryByRole('button', { name: 'Delete' })).toBe(remove);
});

it.each([true, false])(
	'validates the Maintenance deep link (available: %s)',
	async (table_health) => {
		(page.url as URL).search = '?tab=maintenance';
		server.use(
			http.get('/catalogs/{catalog_id}', ({ response }) =>
				response(200).json(summary(OLD, { table_health }))
			),
			http.get('/catalogs/{catalog_id}/maintenance-plan', ({ response }) => response(200).json([]))
		);
		renderPage(CatalogDetailPage);
		const expected = table_health ? 'Maintenance' : 'Overview';
		expect(await screen.findByRole('tab', { name: expected, selected: true })).toBeTruthy();
		if (!table_health) expect(screen.queryByRole('tab', { name: 'Maintenance' })).toBeNull();
	}
);

it('shows a retryable metadata sync error on Overview', async () => {
	server.use(
		http.post('/catalogs/{catalog_id}/metadata/sync', () =>
			HttpResponse.json({ code: 'service_unavailable', message: 'unavailable' }, { status: 503 })
		)
	);
	renderPage(CatalogDetailPage);
	const sync = await screen.findByRole<HTMLButtonElement>('button', { name: 'Sync now' });
	await fireEvent.click(sync);
	expect((await screen.findByRole('alert')).textContent).toContain('The service is unavailable.');
	expect(sync.disabled).toBe(false);
});

it('keeps unrelated pending requests after a failed refresh and retries without approving again', async () => {
	(page.url as URL).search = '?tab=access';
	const first = {
		catalog_id: OLD,
		workspace_id: OLD,
		workspace_name: 'First workspace',
		state: 'pending' as const
	};
	const second = { ...first, workspace_id: CURRENT, workspace_name: 'Second workspace' };
	let refreshes = 0;
	let approvals = 0;
	let release = () => {};
	const retryResponse = new Promise<void>((resolve) => (release = resolve));
	server.use(
		http.get('/catalog-grants', async ({ response }) => {
			refreshes += 1;
			if (refreshes === 1) return response(200).json([first, second]);
			if (refreshes === 2)
				return HttpResponse.json(
					{ code: 'service_unavailable', message: 'unavailable' },
					{ status: 503 }
				);
			await retryResponse;
			return response(200).json([]);
		}),
		http.post('/catalog-grants/{workspace_id}/{catalog_id}/approve', ({ response }) => {
			approvals += 1;
			return response(200).json({ ...first, state: 'active' });
		})
	);
	renderPage(CatalogDetailPage);
	const row = await screen.findByRole('row', { name: /First workspace/ });
	await fireEvent.click(within(row).getByRole('button', { name: 'Approve' }));
	const retry = await screen.findByRole('button', { name: 'Try again' });
	expect(screen.queryByText('First workspace')).toBeNull();
	expect(screen.getByText('Second workspace')).toBeTruthy();
	const grant = screen.getByRole<HTMLButtonElement>('button', { name: 'Grant access' });
	try {
		await fireEvent.click(retry);
		expect(grant.disabled).toBe(true);
	} finally {
		release();
	}
	await waitFor(() => expect(screen.queryByText('Second workspace')).toBeNull());
	expect(grant.disabled).toBe(false);
	expect(approvals).toBe(1);
	expect(refreshes).toBe(3);
});

it('keeps the catalog available while pending access fails and retries in Access', async () => {
	let attempts = 0;
	server.use(
		http.get('/catalog-grants', ({ response }) => {
			if (++attempts === 1) return HttpResponse.error();
			return response(200).json([]);
		})
	);
	renderPage(CatalogDetailPage);
	await screen.findByRole('heading', { name: 'old catalog' });
	expect(screen.getByRole('tab', { name: 'Overview', selected: true })).toBeTruthy();
	await fireEvent.click(screen.getByRole('tab', { name: 'Access' }));
	await fireEvent.click(await screen.findByRole('button', { name: 'Try again' }));
	expect(await screen.findByText('No grants')).toBeTruthy();
	expect(attempts).toBe(2);
});

it('shows existing grants without a Revoke action when the catalog permits viewing only', async () => {
	(page.url as URL).search = '?tab=access';
	server.use(
		http.get('/catalogs/{catalog_id}', ({ response }) =>
			response(200).json(summary(OLD, { allowed_actions: ['view'] }))
		),
		http.get('/catalogs/{catalog_id}/grants', ({ response }) =>
			response(200).json([
				{ workspace: { id: CURRENT, name: 'Shared workspace' }, granted_at: '2026-01-01T00:00:00Z' }
			])
		)
	);
	renderPage(CatalogDetailPage);
	expect(await screen.findByText('Shared workspace')).toBeTruthy();
	expect(screen.queryByRole('button', { name: 'Revoke' })).toBeNull();
});

it('retries a failed Add binding lookup and uses the selected engine rules', async () => {
	(page.url as URL).search = '?tab=bindings';
	const first = makeEngine({ id: OLD, name: 'First engine' });
	const second = makeEngine({ id: CURRENT, name: 'Second engine' });
	let failed = false;
	let successfulLookups = 0;
	server.use(
		http.get('/engines', ({ response }) => response(200).json([first, second])),
		http.get('/engines/{id}/binding-support', ({ params, response }) => {
			if (params.id === OLD && !failed) {
				failed = true;
				return HttpResponse.json(
					{ code: 'service_unavailable', message: 'unavailable' },
					{ status: 503 }
				);
			}
			if (params.id === CURRENT) successfulLookups += 1;
			return response(200).json({
				testdb: makeBindingSupport({
					protected_key_patterns: params.id === CURRENT ? ['*password*'] : []
				})
			});
		})
	);
	renderPage(CatalogDetailPage);
	await fireEvent.click(await screen.findByRole('button', { name: 'Add binding' }));
	const dialog = within(await screen.findByRole('dialog', { name: 'Add binding' }));
	const retry = await dialog.findByRole('button', { name: 'Try again' });
	const engine = await dialog.findByRole('combobox', { name: 'Engine' });
	expect((engine as HTMLSelectElement).value).toBe(CURRENT);
	expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Bind' }).disabled).toBe(false);
	await fireEvent.click(retry);
	await dialog.findByRole('option', { name: 'First engine' });
	expect((engine as HTMLSelectElement).value).toBe(CURRENT);
	expect(successfulLookups).toBe(1);
	await fireEvent.click(dialog.getByRole('button', { name: 'Add row' }));
	const key = dialog.getByPlaceholderText('key');
	await fireEvent.input(key, { target: { value: 'connection-password' } });
	await fireEvent.blur(key);
	expect(dialog.getByText('Set by Baleia; cannot be overridden')).toBeTruthy();
});

it('loads the edited binding engine rules when Edit opens first', async () => {
	(page.url as URL).search = '?tab=bindings';
	let release = () => {};
	const support = new Promise<void>((resolve) => (release = resolve));
	server.use(
		http.get('/catalogs/{id}/bindings', ({ response }) =>
			response(200).json([makeCatalogBinding()])
		),
		http.get('/engines/{id}/binding-support', async ({ response }) => {
			await support;
			return response(200).json({
				testdb: makeBindingSupport({ protected_key_patterns: ['connection-url'] })
			});
		})
	);
	try {
		renderPage(CatalogDetailPage);
		await fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Edit binding' }));
		expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Save' }).disabled).toBe(true);
		expect(dialog.queryByRole('button', { name: 'Add row' })).toBeNull();
		release();
		await fireEvent.click(await dialog.findByRole('button', { name: 'Add row' }));
		const key = dialog.getByPlaceholderText('key');
		await fireEvent.input(key, { target: { value: 'connection-url' } });
		await fireEvent.blur(key);
		expect(dialog.getByText('Set by Baleia; cannot be overridden')).toBeTruthy();
	} finally {
		release();
	}
});

it('ignores an older poll after a newer binding update', async () => {
	(page.url as URL).search = '?tab=bindings';
	let release = () => {};
	const oldPoll = new Promise<void>((resolve) => (release = resolve));
	let polls = 0;
	server.use(
		http.get('/catalogs/{id}/bindings', ({ response }) =>
			response(200).json([makeCatalogBinding()])
		),
		http.patch('/bindings/{id}', async ({ request, response }) =>
			response(200).json(makeCatalogBinding({ enabled: (await request.json()).enabled }))
		),
		http.get('/bindings/{id}', async ({ response }) => {
			const first = ++polls === 1;
			if (first) await oldPoll;
			return response(200).json(makeCatalogBinding({ enabled: !first }));
		})
	);
	const get = vi.spyOn(catalogs, 'getBinding');
	try {
		renderPage(CatalogDetailPage);
		await fireEvent.click(await screen.findByRole('button', { name: 'Disable' }));
		await fireEvent.click(
			within(await screen.findByRole('dialog', { name: 'Disable binding' })).getByRole('button', {
				name: 'Disable'
			})
		);
		await fireEvent.click(await screen.findByRole('button', { name: 'Enable' }));
		await screen.findByRole('button', { name: 'Disable' });
		await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
		await get.mock.results[1].value;
		release();
		await get.mock.results[0].value;
		await tick();
		expect(screen.queryByRole('button', { name: 'Enable' })).toBeNull();
		expect(screen.getByRole('button', { name: 'Disable' })).toBeTruthy();
	} finally {
		release();
		get.mockRestore();
	}
});

// #1164: the page no longer shows counts it fetched on load; the dialog asks
// for the impact of the catalog as it is when it opens.
it('loads the impact when the delete dialog opens, not with the page', async () => {
	let impactCalls = 0;
	server.use(
		http.get('/catalogs/{catalog_id}/impact', ({ response }) => {
			impactCalls++;
			return response(200).json({
				bindings: 2,
				grants: 1,
				saved_queries_targeting: 3,
				metrics: 0,
				docs: 0,
				running_executions: 0
			});
		})
	);
	renderPage(CatalogDetailPage);
	await screen.findByRole('heading', { name: 'old catalog' });
	expect(impactCalls).toBe(0);

	await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
	const dialog = within(await screen.findByRole('dialog', { name: 'Delete catalog' }));
	const confirm = dialog.getByRole<HTMLButtonElement>('button', { name: 'Delete catalog' });
	expect(confirm.disabled).toBe(true);
	expect(await dialog.findByText('2 binding(s) will be deprovisioned.')).toBeTruthy();
	expect(dialog.getByText('1 workspace grant(s) and 3 saved quer(ies) target it.')).toBeTruthy();
	expect(impactCalls).toBe(1);

	await fireEvent.input(dialog.getByLabelText('Type "old catalog" to confirm'), {
		target: { value: 'old catalog' }
	});
	expect(confirm.disabled).toBe(false);
});

// #1164: an unavailable impact keeps the button locked and offers a retry.
it('blocks confirmation and offers a retry when the impact fails', async () => {
	let fail = true;
	server.use(
		http.get('/catalogs/{catalog_id}/impact', () =>
			fail
				? HttpResponse.json(
						{ code: 'service_unavailable', message: 'unavailable' },
						{ status: 503 }
					)
				: HttpResponse.json({
						bindings: 4,
						grants: 0,
						saved_queries_targeting: 0,
						metrics: 0,
						docs: 0,
						running_executions: 1
					})
		)
	);
	renderPage(CatalogDetailPage);
	await screen.findByRole('heading', { name: 'old catalog' });

	await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
	const dialog = within(await screen.findByRole('dialog', { name: 'Delete catalog' }));
	const confirm = dialog.getByRole<HTMLButtonElement>('button', { name: 'Delete catalog' });
	expect(await dialog.findByText('The service is unavailable.')).toBeTruthy();
	await fireEvent.input(dialog.getByLabelText('Type "old catalog" to confirm'), {
		target: { value: 'old catalog' }
	});
	expect(confirm.disabled).toBe(true);

	fail = false;
	await fireEvent.click(dialog.getByRole('button', { name: 'Try again' }));
	expect(await dialog.findByText('4 binding(s) will be deprovisioned.')).toBeTruthy();
	expect(confirm.disabled).toBe(false);
});

// #1166: the checkbox follows the saved value, not the click. A failed save
// puts it back and says why; a later click saves.
it('restores the discoverable checkbox when the save fails and accepts a retry', async () => {
	(page.url as URL).search = '?tab=access';
	let fail = true;
	const bodies: boolean[] = [];
	server.use(
		http.patch('/catalogs/{catalog_id}/discoverable', async ({ request, response }) => {
			bodies.push(((await request.json()) as { discoverable: boolean }).discoverable);
			if (fail) {
				return HttpResponse.json(
					{ code: 'service_unavailable', message: 'unavailable' },
					{ status: 503 }
				);
			}
			return response(200).json(summary(OLD, { discoverable: true }));
		})
	);
	renderPage(CatalogDetailPage);
	const box = (await screen.findByLabelText(/Discoverable/)) as HTMLInputElement;
	expect(box.checked).toBe(false);

	await fireEvent.click(box);
	await waitFor(() => expect(box.checked).toBe(false));
	expect(
		toasts.items.some(
			(item) => item.tone === 'error' && item.message === 'The service is unavailable.'
		)
	).toBe(true);

	fail = false;
	await fireEvent.click(box);
	await waitFor(() => expect(bodies).toEqual([true, true]));
	await waitFor(() => expect(box.checked).toBe(true));
});

// #1166: a second click while the first save is in flight changes nothing.
it('sends no second discoverable update while one is saving', async () => {
	(page.url as URL).search = '?tab=access';
	let release = () => {};
	const gate = new Promise<void>((resolve) => (release = resolve));
	let calls = 0;
	server.use(
		http.patch('/catalogs/{catalog_id}/discoverable', async ({ response }) => {
			calls++;
			await gate;
			return response(200).json(summary(OLD, { discoverable: true }));
		})
	);
	renderPage(CatalogDetailPage);
	const box = (await screen.findByLabelText(/Discoverable/)) as HTMLInputElement;

	await fireEvent.click(box);
	expect(box.disabled).toBe(true);
	await fireEvent.click(box);
	release();
	await waitFor(() => expect(box.disabled).toBe(false));
	expect(calls).toBe(1);
});

// #1168: a binding action failure belongs to its row and goes away on retry.
// Enabling is the action with no confirmation, so its failure shows on the row.
it('shows a binding action error on its row and clears it on the next attempt', async () => {
	(page.url as URL).search = '?tab=bindings';
	let fail = true;
	server.use(
		http.get('/catalogs/{id}/bindings', ({ response }) =>
			response(200).json([makeCatalogBinding({ id: CURRENT, enabled: false })])
		),
		http.patch('/bindings/{id}', ({ response }) =>
			fail
				? HttpResponse.json(
						{ code: 'service_unavailable', message: 'unavailable' },
						{ status: 503 }
					)
				: response(200).json(makeCatalogBinding({ id: CURRENT, enabled: true }))
		),
		http.get('/bindings/{id}', ({ response }) =>
			response(200).json(makeCatalogBinding({ id: CURRENT, enabled: true }))
		)
	);
	renderPage(CatalogDetailPage);

	await fireEvent.click(await screen.findByRole('button', { name: 'Enable' }));
	expect(await screen.findByRole('alert')).toBeTruthy();

	fail = false;
	await fireEvent.click(screen.getByRole('button', { name: 'Enable' }));
	await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
	expect(await screen.findByRole('button', { name: 'Disable' })).toBeTruthy();
});

// #1219: Disable and Delete take the catalog off its engine, so neither sends a
// request before the dialog is confirmed; Enable needs no question.
// The binding's own buttons: the page header has a Delete of its own.
async function rowButton(name: string) {
	const row = (await screen.findByText('analytics')).closest('.rounded-lg') as HTMLElement;
	return within(row).getByRole('button', { name });
}

function mockBinding(enabled = true) {
	const calls = { patch: 0, delete: 0 };
	server.use(
		http.get('/engines', ({ response }) => response(200).json([makeEngine({ name: 'warehouse' })])),
		http.get('/catalogs/{id}/bindings', ({ response }) =>
			response(200).json([makeCatalogBinding({ id: CURRENT, enabled })])
		),
		http.patch('/bindings/{id}', ({ response }) => {
			calls.patch += 1;
			return response(200).json(makeCatalogBinding({ id: CURRENT, enabled: !enabled }));
		}),
		http.get('/bindings/{id}', ({ response }) =>
			response(200).json(makeCatalogBinding({ id: CURRENT, enabled: !enabled }))
		),
		http.delete('/bindings/{id}', () => {
			calls.delete += 1;
			return new HttpResponse(null, { status: 204 });
		})
	);
	return calls;
}

it('asks before disabling a binding and names it, its engine and the consequences (#1219)', async () => {
	(page.url as URL).search = '?tab=bindings';
	const calls = mockBinding();
	renderPage(CatalogDetailPage);

	await fireEvent.click(await screen.findByRole('button', { name: 'Disable' }));
	const dialog = within(await screen.findByRole('dialog', { name: 'Disable binding' }));
	expect(dialog.getByText('analytics on warehouse')).toBeTruthy();
	expect(dialog.getByText(/warehouse stops serving the catalog as analytics/)).toBeTruthy();
	expect(calls.patch).toBe(0);

	await fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }));
	expect(calls.patch).toBe(0);

	await fireEvent.click(screen.getByRole('button', { name: 'Disable' }));
	await fireEvent.click(
		within(await screen.findByRole('dialog', { name: 'Disable binding' })).getByRole('button', {
			name: 'Disable'
		})
	);
	await waitFor(() => expect(calls.patch).toBe(1));
	expect(await screen.findByRole('button', { name: 'Enable' })).toBeTruthy();
});

it('asks before deleting a binding and sends nothing until confirmed (#1219)', async () => {
	(page.url as URL).search = '?tab=bindings';
	const calls = mockBinding();
	renderPage(CatalogDetailPage);

	await fireEvent.click(await rowButton('Delete'));
	const dialog = within(await screen.findByRole('dialog', { name: 'Delete binding' }));
	expect(dialog.getByText('analytics on warehouse')).toBeTruthy();
	expect(dialog.getByText(/cannot be restored/)).toBeTruthy();
	expect(calls.delete).toBe(0);

	await fireEvent.click(dialog.getByRole('button', { name: 'Delete' }));
	await waitFor(() => expect(calls.delete).toBe(1));
	await waitFor(() => expect(screen.queryByRole('button', { name: 'Disable' })).toBeNull());
});

it('keeps the dialog open with the error when the binding action fails (#1219)', async () => {
	(page.url as URL).search = '?tab=bindings';
	const calls = mockBinding();
	server.use(
		http.delete('/bindings/{id}', () => {
			calls.delete += 1;
			return HttpResponse.json(
				{ code: 'service_unavailable', message: 'unavailable' },
				{ status: 503 }
			);
		})
	);
	renderPage(CatalogDetailPage);

	await fireEvent.click(await rowButton('Delete'));
	const dialog = within(await screen.findByRole('dialog', { name: 'Delete binding' }));
	await fireEvent.click(dialog.getByRole('button', { name: 'Delete' }));

	await waitFor(() => expect(calls.delete).toBe(1));
	expect(await screen.findByRole('dialog', { name: 'Delete binding' })).toBeTruthy();
	expect(await dialog.findByText('The service is unavailable.')).toBeTruthy();
});

it('enables a binding without asking (#1219)', async () => {
	(page.url as URL).search = '?tab=bindings';
	const calls = mockBinding(false);
	renderPage(CatalogDetailPage);

	await fireEvent.click(await screen.findByRole('button', { name: 'Enable' }));
	await waitFor(() => expect(calls.patch).toBe(1));
	expect(screen.queryByRole('dialog')).toBeNull();
});

// #1168: a pending access action that rejects before answering still reports
// and frees the buttons.
it('reports a rejected pending access action and re-enables it', async () => {
	(page.url as URL).search = '?tab=access';
	const item = {
		catalog_id: OLD,
		workspace_id: OLD,
		workspace_name: 'First workspace',
		state: 'pending' as const
	};
	server.use(
		http.get('/catalog-grants', ({ response }) => response(200).json([item])),
		http.post('/catalog-grants/{workspace_id}/{catalog_id}/approve', () => HttpResponse.error())
	);
	const errorsBefore = toasts.items.filter((item) => item.tone === 'error').length;
	renderPage(CatalogDetailPage);
	const row = await screen.findByRole('row', { name: /First workspace/ });
	const approve = within(row).getByRole<HTMLButtonElement>('button', { name: 'Approve' });

	await fireEvent.click(approve);
	await waitFor(() =>
		expect(toasts.items.filter((item) => item.tone === 'error').length).toBe(errorsBefore + 1)
	);
	expect(screen.getByText('First workspace')).toBeTruthy();
	expect(approve.disabled).toBe(false);
});

// #1229: Grant says what is missing instead of doing nothing.
it('asks for a workspace when Grant is pressed without one, then grants the chosen one', async () => {
	(page.url as URL).search = '?tab=access';
	const granted: unknown[] = [];
	server.use(
		http.get('/workspaces', ({ response }) =>
			response(200).json([makeWorkspace({ id: WORKSPACE, name: 'Analytics' })])
		),
		http.post('/workspaces/{id}/catalog-access', async ({ request, response }) => {
			granted.push(await request.json());
			return response(201).json({} as never);
		})
	);
	renderPage(CatalogDetailPage);
	// The pending-access refresh disables Grant while it runs.
	const open = await screen.findByRole<HTMLButtonElement>('button', { name: 'Grant access' });
	await waitFor(() => expect(open.disabled).toBe(false));
	await fireEvent.click(open);
	const dialog = await screen.findByRole('dialog');
	const select = within(dialog).getByLabelText('Workspace') as HTMLSelectElement;
	expect(within(dialog).getByRole('option', { name: 'Choose a workspace' })).toBeTruthy();

	const grant = within(dialog).getByRole<HTMLButtonElement>('button', { name: 'Grant' });
	await waitFor(() => expect(grant.disabled).toBe(false));
	await fireEvent.click(grant);
	expect((await within(dialog).findByRole('alert')).textContent).toBe('Choose an option.');
	expect(select.getAttribute('aria-invalid')).toBe('true');
	await waitFor(() => expect(document.activeElement).toBe(select));
	expect(granted).toHaveLength(0);

	await fireEvent.change(select, { target: { value: WORKSPACE } });
	expect(within(dialog).queryByRole('alert')).toBeNull();
	await fireEvent.click(grant);
	await waitFor(() => expect(granted).toEqual([{ catalog_id: OLD }]));
});

// #1230: binding and sync actions follow the actions of the catalog and of each binding.
it('hides Sync now, Add binding and the binding actions from a view-only user', async () => {
	(page.url as URL).search = '?tab=bindings';
	server.use(
		http.get('/catalogs/{catalog_id}', ({ response }) =>
			response(200).json(summary(OLD, { allowed_actions: ['view'] }))
		),
		http.get('/catalogs/{id}/bindings', ({ response }) =>
			response(200).json([
				makeCatalogBinding({ id: 'b1', catalog_id: OLD, allowed_actions: ['view'] })
			])
		)
	);
	renderPage(CatalogDetailPage);
	await screen.findByRole('heading', { name: 'old catalog' });
	await screen.findByRole('tab', { name: 'Bindings', selected: true });

	for (const name of ['Add binding', 'Re-apply', 'Edit', 'Disable', 'Delete', 'Sync now']) {
		expect(screen.queryByRole('button', { name })).toBeNull();
	}
});

it('offers Add binding and the binding actions to a user who has them', async () => {
	(page.url as URL).search = '?tab=bindings';
	server.use(
		http.get('/catalogs/{catalog_id}', ({ response }) => response(200).json(summary(OLD))),
		http.get('/catalogs/{id}/bindings', ({ response }) =>
			response(200).json([makeCatalogBinding({ id: 'b1', catalog_id: OLD })])
		)
	);
	renderPage(CatalogDetailPage);

	expect(await screen.findByRole('button', { name: 'Add binding' })).toBeTruthy();
	expect(await screen.findByRole('button', { name: 'Re-apply' })).toBeTruthy();
});
