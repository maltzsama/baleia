import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../test/server';
import Panel from './Panel.svelte';
import { assistantStore } from './store.svelte';

const CONVERSATION = {
	id: '00000000-0000-0000-0000-0000000000f1',
	workspace_id: '00000000-0000-0000-0000-000000000001',
	title: 'Revenue by region',
	state: 'idle' as const,
	last_seq: 0,
	created_at: '2026-01-01T00:00:00Z',
	updated_at: '2026-01-01T00:00:00Z'
};

describe('assistant panel', () => {
	beforeEach(() => {
		vi.spyOn(assistantStore, 'loadStatus').mockResolvedValue();
		vi.spyOn(assistantStore, 'load').mockResolvedValue();
		assistantStore.enabled = true;
		assistantStore.conversations = [CONVERSATION];
		assistantStore.active = CONVERSATION;
		assistantStore.messages = [];
		assistantStore.error = '';
	});

	afterEach(() => {
		vi.restoreAllMocks();
		assistantStore.conversations = [];
		assistantStore.active = null;
	});

	// #1221: deleting a conversation cannot be undone, so it asks first.
	it('asks before deleting a conversation and sends nothing until confirmed', async () => {
		const deleted: string[] = [];
		server.use(
			http.delete('/assistant/conversations/{id}', ({ params, response }) => {
				deleted.push(String(params.id));
				return response(204).empty();
			})
		);
		render(Panel);

		await fireEvent.click(screen.getByRole('button', { name: 'Delete conversation' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Delete conversation' }));
		expect(dialog.getByText('Revenue by region')).toBeTruthy();
		expect(dialog.getByText(/deleted permanently/)).toBeTruthy();
		expect(deleted).toEqual([]);

		await fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }));
		expect(deleted).toEqual([]);

		await fireEvent.click(screen.getByRole('button', { name: 'Delete conversation' }));
		await fireEvent.click(
			within(await screen.findByRole('dialog', { name: 'Delete conversation' })).getByRole(
				'button',
				{ name: 'Delete' }
			)
		);
		await waitFor(() => expect(deleted).toEqual([CONVERSATION.id]));
		await waitFor(() => expect(assistantStore.conversations).toEqual([]));
	});

	it('keeps the dialog open with the error when the delete fails', async () => {
		server.use(
			http.delete('/assistant/conversations/{id}', () =>
				HttpResponse.json({ code: 'service_unavailable', message: 'down' }, { status: 503 })
			)
		);
		render(Panel);

		await fireEvent.click(screen.getByRole('button', { name: 'Delete conversation' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Delete conversation' }));
		await fireEvent.click(dialog.getByRole('button', { name: 'Delete' }));

		expect(await dialog.findByText('The service is unavailable.')).toBeTruthy();
		expect(assistantStore.conversations).toEqual([CONVERSATION]);
	});
});
