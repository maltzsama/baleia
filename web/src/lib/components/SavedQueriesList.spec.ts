import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import { authStore } from '#lib/stores/auth.svelte.js';
import { favorites } from '#lib/stores/favorites.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import {
	makeFavorite,
	makeMe,
	makeSavedQuery,
	makeSpace,
	makeWorkspace
} from '../../test/factories';
import SavedQueriesList from './SavedQueriesList.svelte';

function mockContent(
	spaceRole: 'viewer' | 'editor' | 'manager',
	starred: ReturnType<typeof makeFavorite>[] = []
) {
	server.use(
		http.get('/workspaces/{id}/spaces', ({ response }) =>
			response(200).json([
				makeSpace({ id: 's1', name: 'Finance', my_role: spaceRole, is_default: false })
			])
		),
		http.get('/workspaces/{id}/queries', ({ response }) =>
			response(200).json([makeSavedQuery({ space_id: 's1', name: 'Revenue' })])
		),
		http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
		http.get('/workspaces/{id}/favorites', ({ response }) => response(200).json({ data: starred })),
		http.delete('/workspaces/{id}/favorites/{kind}/{resource_id}', ({ response }) =>
			response(204).empty()
		)
	);
}

describe('SavedQueriesList', () => {
	beforeEach(() => {
		favorites.clear();
		workspaceStore.select(makeWorkspace());
	});

	it('groups saved queries by space and shows the manager menu', async () => {
		mockContent('manager');
		render(SavedQueriesList);
		expect(await screen.findByText('Finance')).toBeTruthy();
		expect(await screen.findByText('Revenue')).toBeTruthy();
		expect(screen.getByLabelText('Manage Finance')).toBeTruthy();
	});

	it('hides the actions of a query the caller cannot edit', async () => {
		mockContent('viewer');
		render(SavedQueriesList);
		expect(await screen.findByText('Revenue')).toBeTruthy();
		expect(screen.queryByLabelText('Actions for Revenue')).toBeNull();
		expect(screen.queryByLabelText('Manage Finance')).toBeNull();
	});

	// #1269: who may create retrievers gets that action even where the space is read-only.
	it('offers only Create retriever on a query of a space the caller cannot edit', async () => {
		mockContent('viewer');
		workspaceStore.select(makeWorkspace({ allowed_actions: ['view', 'edit_content'] }));
		authStore.set(makeMe());
		render(SavedQueriesList);
		await fireEvent.click(await screen.findByLabelText('Actions for Revenue'));

		expect(screen.getByRole('button', { name: 'Create retriever' })).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Rename' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Delete' })).toBeNull();
		authStore.set(null);
	});

	// Starred queries are pinned above their spaces, and unstarring returns the
	// query to the space it belongs to.
	it('pins a starred query above its space and returns it when unstarred', async () => {
		mockContent('manager', [makeFavorite()]);
		render(SavedQueriesList);

		const starred = await screen.findByRole('region', { name: 'Starred' });
		expect(within(starred).getByText('Revenue')).toBeTruthy();
		// A pinned query keeps its row actions, so it can still be managed.
		expect(within(starred).getByLabelText('Actions for Revenue')).toBeTruthy();
		// Not repeated under its space: exactly one row in the sidebar.
		expect(screen.getAllByText('Revenue')).toHaveLength(1);

		await fireEvent.click(within(starred).getByRole('button', { name: 'Favorite Revenue' }));

		await waitFor(() => expect(screen.queryByRole('region', { name: 'Starred' })).toBeNull());
		expect(screen.getByText('Revenue')).toBeTruthy();
	});

	// #1084: a failed load is a retryable error state, not a bare red line.
	it('shows a retryable error when the list fails', async () => {
		server.use(
			http.get('/workspaces/{id}/spaces', () =>
				HttpResponse.json(
					{ code: 'service_unavailable', message: 'content store unreachable' },
					{ status: 503 }
				)
			),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
		);
		render(SavedQueriesList);

		expect(await screen.findByText('Could not load saved queries.')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy();
		expect(screen.queryByText(/content store unreachable/)).toBeNull();
	});
});

// #1198: the sidebar search filters saved queries by name and slug.
describe('SavedQueriesList search (#1198)', () => {
	beforeEach(() => {
		favorites.clear();
		workspaceStore.select(makeWorkspace());
		server.use(
			http.get('/workspaces/{id}/spaces', ({ response }) =>
				response(200).json([
					makeSpace({ id: 's1', name: 'Finance', my_role: 'manager', is_default: false }),
					makeSpace({ id: 's2', name: 'Growth', my_role: 'manager', is_default: false })
				])
			),
			http.get('/workspaces/{id}/queries', ({ response }) =>
				response(200).json([
					makeSavedQuery({ id: 'q1', space_id: 's1', name: 'Revenue by month', slug: 'rev-month' }),
					makeSavedQuery({ id: 'q2', space_id: 's1', name: 'Costs', slug: 'costs' }),
					makeSavedQuery({ id: 'q3', space_id: 's2', name: 'Signups', slug: 'signup-funnel' })
				])
			),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
		);
	});

	it('keeps the queries whose name matches and the spaces that hold them', async () => {
		render(SavedQueriesList, { props: { search: 'revenue' } });

		expect(await screen.findByText('Revenue by month')).toBeTruthy();
		expect(screen.queryByText('Costs')).toBeNull();
		expect(screen.queryByText('Signups')).toBeNull();
		expect(screen.queryByText('Growth')).toBeNull();
	});

	it('matches the slug too, ignoring case and surrounding spaces', async () => {
		render(SavedQueriesList, { props: { search: '  FUNNEL ' } });

		expect(await screen.findByText('Signups')).toBeTruthy();
		expect(screen.queryByText('Revenue by month')).toBeNull();
	});

	it('says nothing matches, apart from having no saved queries', async () => {
		render(SavedQueriesList, { props: { search: 'zzz' } });

		expect(await screen.findByText('No saved query matches “zzz”.')).toBeTruthy();
		expect(screen.queryByText('No saved queries.')).toBeNull();
	});

	it('shows the plain empty state when there are no saved queries at all', async () => {
		server.use(http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])));
		render(SavedQueriesList, { props: { search: 'zzz' } });

		expect((await screen.findAllByText('No saved queries.')).length).toBeGreaterThan(0);
		expect(screen.queryByText(/matches/)).toBeNull();
	});

	it('shows matches inside a collapsed space', async () => {
		const view = render(SavedQueriesList, { props: { search: '' } });
		await fireEvent.click((await screen.findByText('Finance')).closest('button') as HTMLElement);
		expect(screen.queryByText('Costs')).toBeNull();

		await view.rerender({ search: 'costs' });
		expect(await screen.findByText('Costs')).toBeTruthy();
	});
});
