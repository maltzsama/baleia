import { render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../test/server';
import { makeMe } from '../../../../test/factories';
import { setTestUrl } from '../../../../test/nav.svelte';
import { authStore } from '#lib/stores/auth.svelte.js';
const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({ goto: nav.goto }));
vi.mock('$app/state', async () => ({
	page: (await import('../../../../test/nav.svelte')).testPage
}));

import AuditPage from './+page.svelte';

function handlers() {
	server.use(
		http.get('/audit/actions', ({ response }) => response(200).json([])),
		http.get('/audit/events', ({ response }) =>
			response(200).json({ items: [], next_cursor: null })
		)
	);
}

describe('settings audit scoping', () => {
	beforeEach(() => {
		localStorage.clear();
		setTestUrl('/settings/audit');
	});

	it('hides the all-events controls from a member', async () => {
		handlers();
		authStore.set(makeMe({ role: 'member', global_actions: [] }));
		render(AuditPage);

		await waitFor(() =>
			expect(screen.getByText(/Your events and the events of workspaces you own/)).toBeTruthy()
		);
		expect(screen.queryByRole('button', { name: 'Export CSV' })).toBeNull();
		expect(screen.queryByRole('combobox', { name: 'Actor' })).toBeNull();
	});

	it('shows the all-events controls to an admin', async () => {
		handlers();
		authStore.set(makeMe());
		render(AuditPage);

		await waitFor(() =>
			expect(screen.getByText(/Every security and data operation on this instance/)).toBeTruthy()
		);
		expect(screen.getByRole('button', { name: 'Export CSV' })).toBeTruthy();
		expect(screen.getByRole('combobox', { name: 'Actor' })).toBeTruthy();
	});
});
