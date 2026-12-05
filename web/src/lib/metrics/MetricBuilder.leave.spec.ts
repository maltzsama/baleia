import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import { makeSpace, makeWorkspace } from '../../test/factories';

type Leave = (navigation: {
	cancel: () => void;
	to: { url: URL } | null;
	willUnload: boolean;
}) => void;

const nav = vi.hoisted(() => ({ guards: [] as Leave[] }));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: (callback: Leave) => nav.guards.push(callback)
}));

import MetricBuilder from './MetricBuilder.svelte';

const WS = '00000000-0000-0000-0000-000000000001';

function leave() {
	const cancel = vi.fn();
	nav.guards.at(-1)?.({
		cancel,
		to: { url: new URL('/metrics', window.location.origin) },
		willUnload: false
	});
	return cancel;
}

// #1236: leaving /metrics/new with a half-filled form asks first.
describe('MetricBuilder leaving', () => {
	beforeEach(() => {
		nav.guards.length = 0;
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/spaces', ({ response }) =>
				response(200).json([makeSpace({ allowed_actions: ['view', 'edit_content'] })])
			),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
		);
	});

	it('does not ask when nothing was typed', async () => {
		render(MetricBuilder, {});
		await screen.findByLabelText('Space');
		await waitFor(() =>
			expect((screen.getByLabelText('Space') as HTMLSelectElement).value).not.toBe('')
		);

		expect(leave()).not.toHaveBeenCalled();
		expect(screen.queryByRole('dialog', { name: 'Discard unsaved changes?' })).toBeNull();
	});

	it('asks once something was typed, and stops asking when it is typed back out', async () => {
		render(MetricBuilder, {});
		const label = (await screen.findByLabelText('Label')) as HTMLInputElement;
		await waitFor(() =>
			expect((screen.getByLabelText('Space') as HTMLSelectElement).value).not.toBe('')
		);

		await fireEvent.input(label, { target: { value: 'Revenue' } });
		expect(leave()).toHaveBeenCalledOnce();
		expect(await screen.findByRole('dialog', { name: 'Discard unsaved changes?' })).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Keep editing' }));

		await fireEvent.input(label, { target: { value: '' } });
		expect(leave()).not.toHaveBeenCalled();
	});
});
