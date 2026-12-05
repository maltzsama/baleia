import { fireEvent, render, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import { makeSavedQuery, makeSpace, makeWorkspace } from '../../test/factories';
import LeftSidebar from './LeftSidebar.svelte';

// #1198: one search box per tab, each with its own placeholder, label and text.
describe('LeftSidebar search', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace());
		server.use(
			http.get('/workspaces/{id}/spaces', ({ response }) =>
				response(200).json([makeSpace({ id: 's1', name: 'Finance', my_role: 'manager' })])
			),
			http.get('/workspaces/{id}/queries', ({ response }) =>
				response(200).json([
					makeSavedQuery({ id: 'q1', space_id: 's1', name: 'Revenue', slug: 'revenue' }),
					makeSavedQuery({ id: 'q2', space_id: 's1', name: 'Costs', slug: 'costs' })
				])
			),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/targets', ({ response }) => response(200).json([]))
		);
	});

	it('filters saved queries from the Queries tab and labels the box for it', async () => {
		render(LeftSidebar, { props: { activeTab: 'queries' } });
		const box = (await screen.findByLabelText('Search saved queries')) as HTMLInputElement;
		expect(box.placeholder).toBe('Search saved queries...');
		expect(await screen.findByText('Costs')).toBeTruthy();

		await fireEvent.input(box, { target: { value: 'rev' } });

		expect(screen.getByText('Revenue')).toBeTruthy();
		expect(screen.queryByText('Costs')).toBeNull();
	});

	it('gives each tab its own search box and text', async () => {
		render(LeftSidebar, { props: { activeTab: 'queries' } });
		await fireEvent.input(await screen.findByLabelText('Search saved queries'), {
			target: { value: 'rev' }
		});

		await fireEvent.click(screen.getByRole('tab', { name: 'Datasources' }));
		const tables = (await screen.findByLabelText('Search tables and columns')) as HTMLInputElement;
		expect(tables.value).toBe('');
		expect(screen.queryByLabelText('Search saved queries')).toBeNull();

		await fireEvent.click(screen.getByRole('tab', { name: 'Queries' }));
		expect(((await screen.findByLabelText('Search saved queries')) as HTMLInputElement).value).toBe(
			'rev'
		);
	});
});
