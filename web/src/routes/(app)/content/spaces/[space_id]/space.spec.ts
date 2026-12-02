import { HttpResponse } from 'msw';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { goto } from '$app/navigation';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import { http, server } from '../../../../../test/server';
import {
	makeFolder,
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
	page.url.pathname = `/content/spaces/${SPACE}`;
	page.url.search = '';
	workspaceStore.select(makeWorkspace({ id: WS }));
	// The mocked navigation moves the mocked URL, so the view follows it.
	nav.mockReset();
	nav.mockImplementation(async (url) => {
		const next = new URL(String(url), 'http://localhost');
		page.url.pathname = next.pathname as typeof page.url.pathname;
		page.url.search = next.search;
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

// #1243: a space that does not exist, or that the caller cannot see, says so.
describe('space not found', () => {
	it('says so, with a way back, when the space is not in the list', async () => {
		useBackend({});
		page.url.pathname = '/content/spaces/00000000-0000-0000-0000-0000000000ff';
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
		page.url.search = '?tab=queries';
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
		page.url.search = '?tab=queries';
		expect(await screen.findByText('Root query')).toBeTruthy();
		expect(screen.queryByText('Report query')).toBeNull();
	});

	it('returns to the space root when the active folder is deleted', async () => {
		useBackend({
			folders: [makeFolder({ id: F1, name: 'Reports', space_id: SPACE })],
			queryRows: folderQueries
		});
		page.url.search = `?folder=${F1}`;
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
		page.url.search = '?tab=queries';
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
