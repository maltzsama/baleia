import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../test/server';
import { makeMe, makeSpace, makeWorkspace } from '../../../test/factories';
import { renderPage } from '../../../test/render';
import MetricsPage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

const WS = '00000000-0000-0000-0000-000000000001';

// #1245: Enter applies the search like the Apply button.
describe('metrics search', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
	});

	it('searches on Enter', async () => {
		const asked: (string | null)[] = [];
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/spaces', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/semantic/metrics', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams.get('q'));
				return response(200).json([]);
			})
		);
		render(MetricsPage);
		await waitFor(() => expect(asked).toEqual([null]));

		const field = screen.getByLabelText('Search');
		await fireEvent.input(field, { target: { value: 'revenue' } });
		await fireEvent.keyDown(field, { key: 'Enter' });

		await waitFor(() => expect(asked).toEqual([null, 'revenue']));
	});
});

// #1230: a new metric needs a space the user can edit.
describe('metrics page actions', () => {
	function serve(actions: string[]) {
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/spaces', ({ response }) =>
				response(200).json([makeSpace({ allowed_actions: actions as never })])
			),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/semantic/metrics', ({ response }) => response(200).json([]))
		);
	}

	it('hides New metric when no space can be edited', async () => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		serve(['view']);
		renderPage(MetricsPage, { me: makeMe(), url: '/metrics' });
		await screen.findByText('No metrics');

		expect(screen.queryByRole('button', { name: 'New metric' })).toBeNull();
	});

	it('shows New metric when a space can be edited', async () => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		serve(['view', 'edit_content']);
		renderPage(MetricsPage, { me: makeMe(), url: '/metrics' });

		expect(await screen.findByRole('button', { name: 'New metric' })).toBeTruthy();
	});
});

// #1239: a list with no match for its filters is not an empty workspace.
describe('metrics empty states', () => {
	beforeEach(() => workspaceStore.select(makeWorkspace({ id: WS })));

	function serve(asked: (string | null)[]) {
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/spaces', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/semantic/metrics', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams.get('q'));
				return response(200).json([]);
			})
		);
	}

	it('says there are no metrics when nothing is filtered', async () => {
		serve([]);
		renderPage(MetricsPage, { me: makeMe(), url: '/metrics' });

		expect(await screen.findByText('No metrics')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Clear filters' })).toBeNull();
	});

	it('says nothing matches a search, and clears it', async () => {
		const asked: (string | null)[] = [];
		serve(asked);
		renderPage(MetricsPage, { me: makeMe(), url: '/metrics' });
		await screen.findByText('No metrics');

		await fireEvent.input(screen.getByLabelText('Search'), { target: { value: 'revenue' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Apply' }));

		expect(await screen.findByText('No metrics match these filters')).toBeTruthy();
		expect(screen.queryByText('No metrics')).toBeNull();

		await fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
		expect(await screen.findByText('No metrics')).toBeTruthy();
		expect(asked.at(-1)).toBeNull();
		expect((screen.getByLabelText('Search') as HTMLInputElement).value).toBe('');
	});
	// The filters a request used and what its answer means are read together, so
	// typing while a load waits cannot turn "no metrics" into a filtered answer.
	it('classifies a load by the filters it was sent with', async () => {
		let release!: () => void;
		const gate = new Promise<void>((resolve) => (release = resolve));
		const asked: (string | null)[] = [];
		serve(asked);
		server.use(
			http.get('/workspaces/{id}/queries', async ({ response }) => {
				await gate;
				return response(200).json([]);
			})
		);
		renderPage(MetricsPage, { me: makeMe(), url: '/metrics' });

		await fireEvent.input(await screen.findByLabelText('Search'), { target: { value: 'revenue' } });
		release();

		expect(await screen.findByText('No metrics')).toBeTruthy();
		expect(asked).toEqual([null]);
	});
});
