import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { goto } from '$app/navigation';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { savedQueries } from '#lib/stores/savedQueries.svelte.js';
import { http, server } from '../../../../../test/server';
import {
	makeFolder,
	makeSavedQuery,
	makeSemanticMetric,
	makeSemanticModel,
	makeSpace,
	makeWorkspace
} from '../../../../../test/factories';

const WS = '00000000-0000-0000-0000-000000000001';
const SPACE = '00000000-0000-0000-0000-000000000006';
const OTHER = '00000000-0000-0000-0000-000000000016';
const F1 = '00000000-0000-0000-0000-0000000000f1';
const OTHER_FOLDER = '00000000-0000-0000-0000-0000000000f2';
const id = (n: number) => `00000000-0000-0000-0000-0000000001${String(n).padStart(2, '0')}`;

vi.mock('$app/state', async () => {
	const { SvelteURL } = await import('svelte/reactivity');
	const url = new SvelteURL(`http://localhost/content/spaces/00000000-0000-0000-0000-000000000006`);
	return {
		page: {
			url,
			get params() {
				return { space_id: url.pathname.split('/')[3] };
			}
		}
	};
});
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

import SpacePage from './+page.svelte';

const nav = vi.mocked(goto);

type Calls = { patched: { id: string; body: Record<string, unknown> }[]; deleted: string[] };

function serve(
	options: {
		role?: 'manager' | 'viewer';
		failOnce?: string[];
		gone?: string[];
		metrics?: boolean;
	} = {}
) {
	const calls: Calls = { patched: [], deleted: [] };
	const failed = new Set<string>();
	const queries = [
		makeSavedQuery({ id: id(1), name: 'Alpha', slug: 'alpha', updated_at: '2026-01-01T00:00:00Z' }),
		makeSavedQuery({ id: id(2), name: 'Beta', slug: 'beta', updated_at: '2026-03-01T00:00:00Z' }),
		makeSavedQuery({
			id: id(3),
			name: 'Gamma',
			slug: 'gamma',
			folder_id: F1,
			updated_at: '2026-02-01T00:00:00Z'
		})
	];
	server.use(
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
		http.get('/workspaces/{id}/spaces', ({ response }) =>
			response(200).json([
				makeSpace({ id: SPACE, my_role: options.role ?? 'manager' }),
				makeSpace({
					id: OTHER,
					name: 'Archive',
					slug: 'archive',
					is_default: false,
					my_role: 'editor'
				})
			])
		),
		http.get('/workspaces/{id}/queries', ({ response }) => response(200).json(queries)),
		http.get('/workspaces/{id}/folders', ({ response }) =>
			response(200).json([
				makeFolder({ id: F1, name: 'Monthly', space_id: SPACE }),
				makeFolder({ id: OTHER_FOLDER, name: 'Old', slug: 'old', space_id: OTHER })
			])
		),
		http.get('/workspaces/{id}/semantic/metrics', ({ response }) =>
			response(200).json(
				options.metrics
					? [makeSemanticMetric({ id: id(50), space_id: SPACE, label: 'Revenue metric' })]
					: []
			)
		),
		http.get('/workspaces/{id}/semantic/models', ({ response }) =>
			response(200).json(
				options.metrics ? [makeSemanticModel({ id: id(60), label: 'Orders model' })] : []
			)
		),
		http.patch('/workspaces/{id}/queries/{query_id}', async ({ params, request, response }) => {
			const body = (await request.json()) as Record<string, unknown>;
			const queryId = String(params.query_id);
			calls.patched.push({ id: queryId, body });
			if (options.failOnce?.includes(queryId) && !failed.has(queryId)) {
				failed.add(queryId);
				return response(409).json({ code: 'conflict', message: 'name taken in the destination' });
			}
			const base = queries.find((q) => q.id === queryId)!;
			return response(200).json({
				...base,
				space_id: String(body.space_id ?? base.space_id),
				folder_id: (body.folder_id as string | undefined) ?? null
			});
		}),
		http.delete('/workspaces/{id}/queries/{query_id}', ({ params, response }) => {
			const queryId = String(params.query_id);
			calls.deleted.push(queryId);
			if (options.gone?.includes(queryId))
				return response(404).json({ code: 'not_found', message: 'gone' });
			return response(204).empty();
		}),
		http.get('/workspaces/{id}/semantic/metrics/{metric_id}/versions', ({ response }) =>
			response(200).json([])
		)
	);
	return calls;
}

const bar = () => within(screen.getByRole('region', { name: 'Actions for the selected queries' }));

const names = () =>
	screen
		.getAllByRole('row')
		.slice(1)
		.map((row) =>
			within(row)
				.queryByRole('button', { name: /^(Alpha|Beta|Gamma)$/ })
				?.textContent?.trim()
		)
		.filter(Boolean);

async function show() {
	render(SpacePage);
	await screen.findByText('Alpha');
	return screen.findByRole('table');
}

// The page keeps reading its lists: it must not outlive the test that mounted it.
afterEach(cleanup);

beforeEach(async () => {
	// The store outlives a test: start from nothing, as a first visit does.
	await savedQueries.reload('');
	(page.url as URL).pathname = `/content/spaces/${SPACE}`;
	(page.url as URL).search = '';
	workspaceStore.select(makeWorkspace({ id: WS }));
	nav.mockReset();
	nav.mockImplementation(async (url) => {
		const next = new URL(String(url), 'http://localhost');
		(page.url as URL).pathname = next.pathname as typeof page.url.pathname;
		(page.url as URL).search = next.search;
	});
});

// #1268: find, order and organize a space's content.
describe('space list: search, scope and sort', () => {
	it('searches the shown content by name or slug and keeps it in the URL', async () => {
		serve();
		await show();
		await fireEvent.input(screen.getByLabelText('Search this space'), { target: { value: 'bet' } });
		expect(names()).toEqual(['Beta']);
		await waitFor(() => expect(page.url.search).toContain('q=bet'));
		await fireEvent.input(screen.getByLabelText('Search this space'), { target: { value: 'zzz' } });
		expect(await screen.findByText('Nothing matches "zzz"')).toBeTruthy();
		expect(screen.getByText(/Only this folder was searched/)).toBeTruthy();
	});

	it('shows the open folder by default and the whole space on request, naming the folder', async () => {
		serve();
		await show();
		expect(names()).toEqual(['Alpha', 'Beta']);
		await fireEvent.change(screen.getByLabelText('Show'), { target: { value: 'space' } });
		expect(names()).toEqual(['Alpha', 'Beta', 'Gamma']);
		expect(screen.getByText('in Monthly')).toBeTruthy();
		await waitFor(() => expect(page.url.search).toContain('scope=space'));
	});

	it('orders by name or by last update, newest first', async () => {
		serve();
		await show();
		await fireEvent.change(screen.getByLabelText('Show'), { target: { value: 'space' } });
		await fireEvent.change(screen.getByLabelText('Sort by'), { target: { value: 'updated' } });
		expect(names()).toEqual(['Beta', 'Gamma', 'Alpha']);
		await fireEvent.change(screen.getByLabelText('Sort by'), { target: { value: 'name' } });
		expect(names()).toEqual(['Alpha', 'Beta', 'Gamma']);
	});

	it('offers history for metrics and models, not only for queries', async () => {
		serve({ metrics: true });
		await show();
		const metric = (await screen.findByText('Revenue metric')).closest('tr')!;
		const model = (await screen.findByText('Orders model')).closest('tr')!;
		expect(within(model).getByRole('button', { name: 'History' })).toBeTruthy();
		let asked = false;
		server.use(
			http.get('/workspaces/{id}/semantic/metrics/{metric_id}/versions', ({ response }) => {
				asked = true;
				return response(200).json([]);
			})
		);
		await fireEvent.click(within(metric).getByRole('button', { name: 'History' }));
		await waitFor(() => expect(asked).toBe(true));
		// Neither can be moved or deleted from here, and the page says so.
		expect(within(metric).queryByRole('button', { name: 'Delete' })).toBeNull();
		expect(screen.getByText(/Only queries can be moved or deleted here/)).toBeTruthy();
	});
});

describe('space list: selection', () => {
	it('selects only what is shown and says what it leaves out', async () => {
		serve();
		await show();
		expect(screen.getByText(/other queries in this space/)).toBeTruthy();
		await fireEvent.click(screen.getByRole('checkbox', { name: 'Select all 2 queries shown' }));
		expect(screen.getByRole('status', { name: '' }).textContent).toContain('2 queries selected');
		expect(
			(screen.getByRole('checkbox', { name: 'Select Alpha' }) as HTMLInputElement).checked
		).toBe(true);
		// Gamma, in another folder, is not part of it.
		await fireEvent.change(screen.getByLabelText('Show'), { target: { value: 'space' } });
		expect(screen.queryByText('2 queries selected')).toBeNull();
	});

	it('starts empty again when the search, the scope or the folder changes', async () => {
		serve();
		await show();
		await fireEvent.click(screen.getByRole('checkbox', { name: 'Select Alpha' }));
		expect(screen.getByText('1 query selected')).toBeTruthy();
		await fireEvent.input(screen.getByLabelText('Search this space'), { target: { value: 'a' } });
		expect(screen.queryByText('1 query selected')).toBeNull();
		await fireEvent.input(screen.getByLabelText('Search this space'), { target: { value: '' } });
		await fireEvent.click(screen.getByRole('checkbox', { name: 'Select Beta' }));
		(page.url as URL).search = `?folder=${F1}`;
		await waitFor(() => expect(screen.queryByText('1 query selected')).toBeNull());
	});

	it('has no selection for someone who cannot edit the space', async () => {
		serve({ role: 'viewer' });
		await show();
		expect(screen.queryByRole('checkbox', { name: /^Select/ })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Move' })).toBeNull();
	});
});

describe('space list: bulk actions', () => {
	async function selectTwo() {
		await show();
		await fireEvent.click(screen.getByRole('checkbox', { name: 'Select all 2 queries shown' }));
	}

	it('moves the selected queries to a folder of another space and shows each result', async () => {
		const calls = serve();
		await selectTwo();
		await fireEvent.click(
			within(screen.getByRole('region', { name: 'Actions for the selected queries' })).getByRole(
				'button',
				{ name: 'Move' }
			)
		);
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByText(/Move 2 queries to General/)).toBeTruthy();
		await fireEvent.change(within(dialog).getByLabelText('Destination space'), {
			target: { value: OTHER }
		});
		await fireEvent.change(within(dialog).getByLabelText('Destination folder'), {
			target: { value: OTHER_FOLDER }
		});
		expect(within(dialog).getByText(/Move 2 queries to Archive › Old/)).toBeTruthy();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Move' }));

		expect(await within(dialog).findByText('2 queries done.')).toBeTruthy();
		expect(calls.patched.map((c) => c.body)).toEqual([
			{ space_id: OTHER, folder_id: OTHER_FOLDER },
			{ space_id: OTHER, folder_id: OTHER_FOLDER }
		]);
		expect(within(dialog).getAllByText('Done')).toHaveLength(2);
		await fireEvent.click(within(dialog).getAllByRole('button', { name: 'Close' }).at(-1)!);
		// What moved left this list and the selection with it.
		await waitFor(() => expect(screen.queryByText('2 queries selected')).toBeNull());
		expect(await screen.findByText('Nothing here')).toBeTruthy();
	});

	it('goes on after a failure, names it, and retries only what failed', async () => {
		const calls = serve({ failOnce: [id(2)] });
		await selectTwo();
		await fireEvent.click(bar().getByRole('button', { name: 'Move' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.change(within(dialog).getByLabelText('Destination space'), {
			target: { value: OTHER }
		});
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Move' }));

		expect(await within(dialog).findByText('1 of 2 done, 1 failed.')).toBeTruthy();
		// Which one failed, and that the other did not.
		expect(within(dialog).getAllByText('Done')).toHaveLength(1);
		expect(within(dialog).getAllByText('Failed')).toHaveLength(1);
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Retry 1 failed' }));
		expect(await within(dialog).findByText('2 queries done.')).toBeTruthy();
		// The one that worked was not touched again.
		expect(calls.patched.map((c) => c.id)).toEqual([id(1), id(2), id(2)]);
	});

	it('deletes the selection after saying what it affects, and counts a query already gone as done', async () => {
		const calls = serve({ gone: [id(1)] });
		await selectTwo();
		await fireEvent.click(bar().getByRole('button', { name: 'Delete' }));
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByText('Delete 2 queries.')).toBeTruthy();
		expect(within(dialog).getByText(/restored from Trash/)).toBeTruthy();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));

		expect(await within(dialog).findByText('2 queries done.')).toBeTruthy();
		expect(calls.deleted).toEqual([id(1), id(2)]);
	});

	it('moves one query from its row, to a folder', async () => {
		const calls = serve();
		await show();
		const row = screen.getByRole('button', { name: 'Alpha' }).closest('tr')!;
		await fireEvent.click(within(row).getByRole('button', { name: 'Move' }));
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByText(/Move 1 query to General/)).toBeTruthy();
		await fireEvent.change(within(dialog).getByLabelText('Destination folder'), {
			target: { value: F1 }
		});
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Move' }));
		expect(await within(dialog).findByText('1 query done.')).toBeTruthy();
		expect(calls.patched[0].body).toEqual({ space_id: SPACE, folder_id: F1 });
	});
});

// A lost answer must not turn a retry into an error.
describe('network failure of one item', () => {
	it('is shown as failed and does not stop the rest', async () => {
		serve();
		server.use(
			http.patch('/workspaces/{id}/queries/{query_id}', ({ params, response }) =>
				params.query_id === id(1)
					? (HttpResponse.error() as never)
					: response(200).json(makeSavedQuery({ id: String(params.query_id), space_id: OTHER }))
			)
		);
		await show();
		await fireEvent.click(screen.getByRole('checkbox', { name: 'Select all 2 queries shown' }));
		await fireEvent.click(bar().getByRole('button', { name: 'Move' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.change(within(dialog).getByLabelText('Destination space'), {
			target: { value: OTHER }
		});
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Move' }));
		expect(await within(dialog).findByText('1 of 2 done, 1 failed.')).toBeTruthy();
	});
});

// CodeRabbit on #1324: what was picked does not come back with an earlier view.
describe('selection across views', () => {
	it('is not restored when the search is cleared', async () => {
		serve();
		await show();
		await fireEvent.click(screen.getByRole('checkbox', { name: 'Select Alpha' }));
		await fireEvent.input(screen.getByLabelText('Search this space'), { target: { value: 'bet' } });
		await fireEvent.input(screen.getByLabelText('Search this space'), { target: { value: '' } });
		expect(screen.queryByText('1 query selected')).toBeNull();
		expect(
			(screen.getByRole('checkbox', { name: 'Select Alpha' }) as HTMLInputElement).checked
		).toBe(false);
	});

	it('keeps the controls in a folder with nothing in it, and says one query in the singular', async () => {
		serve();
		(page.url as URL).search = `?folder=${OTHER_FOLDER}`;
		await show().catch(() => undefined);
		await fireEvent.change(await screen.findByLabelText('Show'), { target: { value: 'space' } });
		expect(await screen.findByText('Alpha')).toBeTruthy();
		await fireEvent.input(screen.getByLabelText('Search this space'), { target: { value: 'bet' } });
		expect(screen.getByText(/Select all picks only the 1 query shown/)).toBeTruthy();
	});
});
