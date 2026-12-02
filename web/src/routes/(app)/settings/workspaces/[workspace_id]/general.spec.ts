import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../../test/server';
import { makeMe, makeWorkspace } from '../../../../../test/factories';
import { renderPage } from '../../../../../test/render';
import WorkspacePage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL('http://localhost/settings/workspaces/00000000-0000-0000-0000-000000000001'),
		params: { workspace_id: '00000000-0000-0000-0000-000000000001' }
	}
}));

const WS = '00000000-0000-0000-0000-000000000001';
const url = `/settings/workspaces/${WS}`;

// #1247: clearing the description is sent, not left out of the request.
describe('workspace general settings', () => {
	let stored: string | null;
	let patches: Record<string, unknown>[];

	beforeEach(() => {
		localStorage.clear();
		stored = 'Finance reporting';
		patches = [];
		const workspace = () =>
			makeWorkspace({
				id: WS,
				name: 'Analytics',
				description: stored,
				allowed_actions: ['view', 'update']
			});
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([workspace()])),
			http.get('/workspaces/{id}', ({ response }) => response(200).json(workspace())),
			http.get('/workspaces/{id}/targets', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/catalog-access', ({ response }) => response(200).json([])),
			http.get('/catalog-grants', ({ response }) => response(200).json([])),
			http.patch('/workspaces/{id}', async ({ request, response }) => {
				const body = (await request.json()) as Record<string, unknown>;
				patches.push(body);
				// The API keeps an omitted description and clears an empty one.
				if (typeof body.description === 'string') stored = body.description;
				return response(200).json(workspace());
			})
		);
	});

	it('sends an empty description when it is cleared, and shows it empty after a reload', async () => {
		renderPage(WorkspacePage, { me: makeMe(), url });
		const field = (await screen.findByLabelText('Description')) as HTMLInputElement;
		expect(field.value).toBe('Finance reporting');

		await fireEvent.input(field, { target: { value: '' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(patches).toHaveLength(1));
		expect(patches[0]).toEqual({ name: 'Analytics', description: '' });
		await waitFor(() =>
			expect((screen.getByLabelText('Description') as HTMLInputElement).value).toBe('')
		);
		expect(stored).toBe('');
	});

	it('sends a changed description as typed', async () => {
		renderPage(WorkspacePage, { me: makeMe(), url });
		const field = (await screen.findByLabelText('Description')) as HTMLInputElement;
		await fireEvent.input(field, { target: { value: '  Ops  ' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(patches).toHaveLength(1));
		expect(patches[0]).toEqual({ name: 'Analytics', description: 'Ops' });
	});

	it('keeps what was typed while the save is pending', async () => {
		let release = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.patch('/workspaces/{id}', async ({ request, response }) => {
				const body = (await request.json()) as { name: string; description: string };
				await gate;
				stored = body.description;
				return response(200).json(
					makeWorkspace({
						id: WS,
						name: body.name,
						description: body.description,
						allowed_actions: ['view', 'update']
					})
				);
			})
		);
		renderPage(WorkspacePage, { me: makeMe(), url });
		const field = (await screen.findByLabelText('Description')) as HTMLInputElement;
		await fireEvent.input(field, { target: { value: 'Ops' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await fireEvent.input(field, { target: { value: 'Finance' } });

		release();
		await waitFor(() => expect(stored).toBe('Ops'));
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(field.value).toBe('Finance');
	});
});
