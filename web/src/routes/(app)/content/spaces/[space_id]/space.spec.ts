import { HttpResponse } from 'msw';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { goto } from '$app/navigation';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../../../test/server';
import {
	makeFolder,
	makeSemanticMetric,
	makeSavedQuery,
	makeSemanticModel,
	makeSpace,
	makeWorkspace
} from '../../../../../test/factories';

const WS = '00000000-0000-0000-0000-000000000001';
const SPACE = '00000000-0000-0000-0000-000000000006';
const F1 = '00000000-0000-0000-0000-0000000000f1';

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

function useBackend(
	options: {
		metricsFail?: boolean;
		modelsFail?: boolean;
		queries?: boolean;
		queryRows?: ReturnType<typeof makeSavedQuery>[];
		folders?: ReturnType<typeof makeFolder>[];
	} = {}
) {
	let metricsFail = !!options.metricsFail;
	const folders = options.folders ?? [];
	server.use(
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
		http.get('/workspaces/{id}/spaces', ({ response }) =>
			response(200).json([makeSpace({ id: SPACE })])
		),
		http.get('/workspaces/{id}/queries', ({ response }) =>
			response(200).json(
				options.queryRows ??
					(options.queries ? [makeSavedQuery({ name: 'Weekly revenue', space_id: SPACE })] : [])
			)
		),
		http.get('/workspaces/{id}/folders', ({ response }) => response(200).json(folders)),
		http.delete('/workspaces/{id}/folders/{folder_id}', ({ response }) => {
			folders.length = 0;
			return response(204).empty();
		}),
		http.get('/workspaces/{id}/semantic/metrics', ({ response }) =>
			metricsFail ? HttpResponse.error() : response(200).json([])
		),
		http.get('/workspaces/{id}/semantic/models', ({ response }) =>
			options.modelsFail
				? HttpResponse.error()
				: response(200).json([makeSemanticModel({ label: 'Orders model' })])
		)
	);
	return {
		recoverMetrics() {
			metricsFail = false;
		}
	};
}

beforeEach(() => {
	(page.url as URL).pathname = `/content/spaces/${SPACE}`;
	(page.url as URL).search = '';
	workspaceStore.select(makeWorkspace({ id: WS }));
	// The mocked navigation moves the mocked URL, so the view follows it.
	nav.mockReset();
	nav.mockImplementation(async (url) => {
		const next = new URL(String(url), 'http://localhost');
		(page.url as URL).pathname = next.pathname as typeof page.url.pathname;
		(page.url as URL).search = next.search;
	});
});

// #460: a failed metric or model lookup is shown, never read as empty.
describe('space page', () => {
	it('shows a metrics failure, keeps the models and retries', async () => {
		const backend = useBackend({ metricsFail: true });
		render(SpacePage);

		expect(await screen.findByText('Could not load the metrics')).toBeTruthy();
		expect(screen.getByText('Orders model')).toBeTruthy();
		expect(screen.queryByText('Nothing here')).toBeNull();

		backend.recoverMetrics();
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		await waitFor(() => expect(screen.queryByText('Could not load the metrics')).toBeNull());
	});

	it('shows a models failure next to the queries that loaded', async () => {
		useBackend({ modelsFail: true, queries: true });
		render(SpacePage);

		expect(await screen.findByText('Could not load the models')).toBeTruthy();
		expect(screen.getByText('Weekly revenue')).toBeTruthy();
	});

	it('says the space is empty only when everything loaded empty', async () => {
		useBackend({});
		server.use(
			http.get('/workspaces/{id}/semantic/models', ({ response }) => response(200).json([]))
		);
		render(SpacePage);

		expect(await screen.findByText('Nothing here')).toBeTruthy();
	});
});

// #1252: an import refreshes every content type, and says so when it cannot.
describe('space import', () => {
	const METRIC = makeSemanticMetric({
		id: '00000000-0000-0000-0000-0000000000a1',
		space_id: SPACE,
		slug: 'imported-metric',
		label: 'Imported metric'
	});

	function serveImport(options: { failRefresh?: () => boolean; network?: boolean } = {}) {
		let imported = false;
		const bundle = { format: 'baleia.bundle', format_version: 1, items: [] };
		useBackend({ queryRows: [] });
		server.use(
			http.get('/workspaces/{id}/queries', ({ response }) =>
				options.failRefresh?.() && imported
					? options.network
						? (HttpResponse.error() as never)
						: (HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never)
					: response(200).json(
							imported ? [makeSavedQuery({ name: 'Imported query', space_id: SPACE })] : []
						)
			),
			http.get('/workspaces/{id}/semantic/metrics', ({ response }) =>
				response(200).json(imported ? [METRIC] : [])
			),
			http.get('/workspaces/{id}/semantic/models', ({ response }) =>
				response(200).json(imported ? [makeSemanticModel({ label: 'Imported model' })] : [])
			),
			http.post('/workspaces/{id}/spaces/{space_id}/import', ({ request, response }) => {
				const apply = new URL(request.url).searchParams.get('mode') === 'apply';
				if (apply) imported = true;
				return response(200).json({
					mode: apply ? 'apply' : 'dry_run',
					ok: true,
					items: [
						{ kind: 'query', slug: 'q', action: 'CREATE' },
						{ kind: 'metric', slug: 'imported-metric', action: 'CREATE' },
						{ kind: 'model', slug: 'm', action: 'CREATE' }
					]
				});
			})
		);
		return bundle;
	}

	async function importBundle(bundle: unknown) {
		render(SpacePage);
		await fireEvent.click(await screen.findByRole('button', { name: /^Import/ }));
		const file = new File([JSON.stringify(bundle)], 'bundle.json', { type: 'application/json' });
		const input = document.querySelector('input[type="file"]') as HTMLInputElement;
		await fireEvent.change(input, { target: { files: [file] } });
		const apply = await screen.findByRole<HTMLButtonElement>('button', { name: 'Apply' });
		await waitFor(() => expect(apply.disabled).toBe(false));
		await fireEvent.click(apply);
	}

	// #1246: the report counts and names its actions in the user's language.
	it('counts each action of the report with its translated name', async () => {
		const bundle = serveImport();
		server.use(
			http.post('/workspaces/{id}/spaces/{space_id}/import', ({ response }) =>
				response(200).json({
					mode: 'dry_run',
					ok: true,
					items: [
						{ kind: 'query', slug: 'q', action: 'CREATE' },
						{ kind: 'metric', slug: 'a', action: 'NO_CHANGES' },
						{ kind: 'model', slug: 'b', action: 'NO_CHANGES' }
					]
				})
			)
		);
		render(SpacePage);
		await fireEvent.click(await screen.findByRole('button', { name: /^Import/ }));
		const file = new File([JSON.stringify(bundle)], 'bundle.json', { type: 'application/json' });
		await fireEvent.change(document.querySelector('input[type="file"]') as HTMLInputElement, {
			target: { files: [file] }
		});

		expect(await screen.findByText(/^2\s+No changes$/)).toBeTruthy();
		expect(screen.getByText(/^1\s+Created$/)).toBeTruthy();
		expect(screen.queryByText(/NO_CHANGES|CREATE/)).toBeNull();
	});

	it('shows the imported query, metric and model without a reload', async () => {
		await importBundle(serveImport());

		expect(await screen.findByText('Imported query')).toBeTruthy();
		expect(await screen.findByText('Imported metric')).toBeTruthy();
		expect(await screen.findByText('Imported model')).toBeTruthy();
	});

	it('says the import succeeded when the refresh fails, and retries it', async () => {
		let failing = true;
		await importBundle(serveImport({ failRefresh: () => failing }));

		expect(
			await screen.findByText(/import succeeded, but the space could not be refreshed/i)
		).toBeTruthy();

		failing = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(await screen.findByText('Imported query')).toBeTruthy();
		expect(screen.queryByText(/could not be refreshed/i)).toBeNull();
	});

	it('says so too when the refresh is rejected by the network', async () => {
		await importBundle(serveImport({ failRefresh: () => true, network: true }));

		expect(
			await screen.findByText(/import succeeded, but the space could not be refreshed/i)
		).toBeTruthy();
	});

	it('keeps the report open with its errors when the import fails', async () => {
		useBackend({});
		server.use(
			http.post('/workspaces/{id}/spaces/{space_id}/import', ({ request, response }) =>
				response(200).json({
					mode: new URL(request.url).searchParams.get('mode') === 'apply' ? 'apply' : 'dry_run',
					ok: false,
					items: [{ kind: 'query', slug: 'q', action: 'ERROR', message: 'bad query' }]
				})
			)
		);
		render(SpacePage);
		await fireEvent.click(await screen.findByRole('button', { name: /^Import/ }));
		const file = new File(
			[JSON.stringify({ format: 'baleia.bundle', format_version: 1 })],
			'b.json'
		);
		await fireEvent.change(document.querySelector('input[type="file"]') as HTMLInputElement, {
			target: { files: [file] }
		});

		expect(await screen.findByText('bad query')).toBeTruthy();
		expect((screen.getByRole('button', { name: 'Apply' }) as HTMLButtonElement).disabled).toBe(
			true
		);
	});
});

// #1243: a space that does not exist, or that the caller cannot see, says so.
describe('space not found', () => {
	it('says so, with a way back, when the space is not in the list', async () => {
		useBackend({});
		(page.url as URL).pathname = '/content/spaces/00000000-0000-0000-0000-0000000000ff';
		render(SpacePage);

		expect(await screen.findByText('Space not found')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Back to Content' }));
		expect(nav).toHaveBeenCalledWith('/content');
	});

	it('does not say so while the spaces are loading', async () => {
		useBackend({});
		render(SpacePage);

		expect(screen.queryByText('Space not found')).toBeNull();
		expect(await screen.findByRole('heading', { level: 1 })).toBeTruthy();
		// Everything the page reads has answered before the test ends.
		expect(await screen.findByText('Orders model')).toBeTruthy();
		expect(screen.queryByText('Space not found')).toBeNull();
	});
});

// #1169: the folder is the URL's, and the URL keeps the other parameters.
describe('space folder navigation', () => {
	const folderQueries = [
		makeSavedQuery({ id: 'q-root', name: 'Root query', space_id: SPACE, folder_id: null }),
		makeSavedQuery({ id: 'q-f1', name: 'Report query', space_id: SPACE, folder_id: F1 })
	];

	it('follows the folder in the URL and keeps the other parameters', async () => {
		useBackend({
			folders: [makeFolder({ id: F1, name: 'Reports', space_id: SPACE })],
			queryRows: folderQueries
		});
		(page.url as URL).search = '?tab=queries';
		render(SpacePage);

		expect(await screen.findByText('Root query')).toBeTruthy();
		expect(screen.queryByText('Report query')).toBeNull();

		await fireEvent.click(screen.getByRole('button', { name: 'Reports' }));
		const target = String(nav.mock.calls.at(-1)?.[0]);
		expect(target).toContain(`/content/spaces/${SPACE}`);
		expect(target).toContain('tab=queries');
		expect(target).toContain(`folder=${F1}`);
		expect(page.url.search).toBe(`?tab=queries&folder=${F1}`);
		expect(await screen.findByText('Report query')).toBeTruthy();

		// A same-route navigation (back, or a pasted link) changes the view.
		(page.url as URL).search = '?tab=queries';
		expect(await screen.findByText('Root query')).toBeTruthy();
		expect(screen.queryByText('Report query')).toBeNull();
	});

	it('returns to the space root when the active folder is deleted', async () => {
		useBackend({
			folders: [makeFolder({ id: F1, name: 'Reports', space_id: SPACE })],
			queryRows: folderQueries
		});
		(page.url as URL).search = `?folder=${F1}`;
		render(SpacePage);
		expect(await screen.findByText('Report query')).toBeTruthy();

		await fireEvent.click(screen.getByTitle('Delete folder'));
		const dialog = within(await screen.findByRole('dialog', { name: 'Delete folder' }));
		await fireEvent.click(dialog.getByRole('button', { name: 'Delete' }));

		expect(await screen.findByText('Root query')).toBeTruthy();
		await waitFor(() => expect(page.url.search).toBe(''));
	});

	it('says there is nowhere to move a folder and blocks the move', async () => {
		useBackend({ folders: [makeFolder({ id: F1, name: 'Reports', space_id: SPACE })] });
		render(SpacePage);
		await screen.findByText('Reports');

		await fireEvent.click(screen.getByTitle('Move folder'));
		const dialog = within(await screen.findByRole('dialog', { name: 'Move folder' }));
		expect(
			dialog.getByText('No other space you can edit is available as a destination.')
		).toBeTruthy();
		const move = dialog.getByRole('button', { name: 'Move' }) as HTMLButtonElement;
		expect(move.disabled).toBe(true);
	});
});

// #1227: Rename opens its dialog with the current name and saves the new one.
describe('rename a query on a space page', () => {
	const QUERY = '00000000-0000-0000-0000-0000000000a1';

	beforeEach(() => {
		(page.url as URL).search = '?tab=queries';
	});

	it('opens with the current name and saves the new one', async () => {
		useBackend({
			queryRows: [makeSavedQuery({ id: QUERY, name: 'Weekly revenue', space_id: SPACE })]
		});
		let body: unknown = null;
		server.use(
			http.patch('/workspaces/{id}/queries/{query_id}', async ({ request, response }) => {
				body = await request.json();
				return response(200).json(
					makeSavedQuery({ id: QUERY, name: 'Monthly revenue', space_id: SPACE })
				);
			})
		);
		render(SpacePage);

		await fireEvent.click(await screen.findByRole('button', { name: 'Rename' }));
		const dialog = await screen.findByRole('dialog', { name: 'Rename query' });
		const input = within(dialog).getByLabelText('Name') as HTMLInputElement;
		expect(input.value).toBe('Weekly revenue');

		await fireEvent.input(input, { target: { value: 'Monthly revenue' } });
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(body).toEqual({ name: 'Monthly revenue' }));
		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Rename query' })).toBeNull());
	});

	it('does not show an error from an earlier action when it opens', async () => {
		useBackend({
			queryRows: [makeSavedQuery({ id: QUERY, name: 'Weekly revenue', space_id: SPACE })]
		});
		server.use(
			http.patch('/workspaces/{id}/queries/{query_id}', ({ response }) =>
				response(409).json({ code: 'conflict', message: 'taken' } as never)
			)
		);
		render(SpacePage);

		await fireEvent.click(await screen.findByRole('button', { name: 'Rename' }));
		let dialog = await screen.findByRole('dialog', { name: 'Rename query' });
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));
		await within(dialog).findByRole('alert');

		await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Rename query' })).toBeNull());
		await fireEvent.click(screen.getByRole('button', { name: 'Rename' }));
		dialog = await screen.findByRole('dialog', { name: 'Rename query' });
		expect(within(dialog).queryByRole('alert')).toBeNull();
	});
});
