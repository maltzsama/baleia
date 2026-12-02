import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import { http, server } from '../../../test/server';
import { makeWorkspace } from '../../../test/factories';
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
