import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('$app/state', async () => ({ page: (await import('../../../test/nav.svelte')).testPage }));
// The mocked navigation moves the mocked URL, as the router moves the real one.
vi.mock('$app/navigation', async () => {
	const { setTestUrl } = await import('../../../test/nav.svelte');
	return {
		goto: vi.fn(async (target: string | URL) => {
			const next = new URL(String(target), 'http://localhost');
			setTestUrl(`${next.pathname}${next.search}`);
		})
	};
});

import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../test/server';
import { makeMe, makeSpace, makeWorkspace } from '../../../test/factories';
import { renderPage } from '../../../test/render';
import ContentPage from './+page.svelte';

const WS = '00000000-0000-0000-0000-000000000001';

// #476: the content search says when it is too short and when nothing
// matched, apart from the spaces below it.
describe('content search states', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/spaces', ({ response }) =>
				response(200).json([makeSpace({ name: 'General' })])
			),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/content/search', ({ response }) => response(200).json([]))
		);
	});

	async function searchFor(text: string) {
		render(ContentPage);
		await screen.findByText('General');
		await fireEvent.input(screen.getByLabelText('Search content'), { target: { value: text } });
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));
	}

	it('explains the minimum length', async () => {
		await searchFor('a');
		expect(await screen.findByText('Type at least two characters to search.')).toBeTruthy();
	});

	it('says nothing matched and clears the search', async () => {
		await searchFor('nothing');
		expect(await screen.findByText('No content matches “nothing”.')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Clear search' }));
		expect(screen.queryByText('No content matches “nothing”.')).toBeNull();
		expect((screen.getByLabelText('Search content') as HTMLInputElement).value).toBe('');
	});
});

// #1245: Enter submits the search like its button.
describe('content search by keyboard', () => {
	it('searches on Enter', async () => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		const asked: (string | null)[] = [];
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/spaces', ({ response }) =>
				response(200).json([makeSpace({ name: 'General' })])
			),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/content/search', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams.get('q'));
				return response(200).json([]);
			})
		);
		render(ContentPage);
		await screen.findByText('General');
		const field = screen.getByLabelText('Search content');
		await fireEvent.input(field, { target: { value: 'revenue' } });
		await fireEvent.keyDown(field, { key: 'Enter' });

		await waitFor(() => expect(asked).toEqual(['revenue']));
	});
});

// #1230: creating a space needs the workspace's create_space action.
describe('content page actions', () => {
	function serve(actions: string[]) {
		const ws = makeWorkspace({ id: WS, allowed_actions: actions as never });
		workspaceStore.select(ws);
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([ws])),
			http.get('/workspaces/{id}/spaces', ({ response }) =>
				response(200).json([makeSpace({ name: 'General' })])
			),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
		);
	}

	it('hides New space without create_space', async () => {
		serve(['view']);
		renderPage(ContentPage, { me: makeMe(), url: '/content' });
		await screen.findByText('General');

		expect(screen.queryByRole('button', { name: 'New space' })).toBeNull();
	});

	it('shows New space with create_space', async () => {
		serve(['view', 'create_space']);
		renderPage(ContentPage, { me: makeMe(), url: '/content' });
		await screen.findByText('General');

		expect(screen.getByRole('button', { name: 'New space' })).toBeTruthy();
	});
});
