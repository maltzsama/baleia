import { fireEvent, render, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

type Leave = (navigation: {
	cancel: () => void;
	to: { url: URL } | null;
	willUnload: boolean;
}) => void;

const nav = vi.hoisted(() => ({ guards: [] as Leave[], goto: vi.fn() }));
vi.mock('$app/navigation', () => ({
	goto: nav.goto,
	beforeNavigate: (callback: Leave) => nav.guards.push(callback)
}));

import UnsavedChanges from './UnsavedChanges.svelte';

function navigate(path = '/models') {
	const cancel = vi.fn();
	nav.guards.at(-1)?.({
		cancel,
		to: { url: new URL(path, window.location.origin) },
		willUnload: false
	});
	return cancel;
}

// #1236: leaving a form with changes asks first; a form with none does not.
describe('UnsavedChanges', () => {
	beforeEach(() => {
		nav.guards.length = 0;
		nav.goto.mockReset();
	});

	it('asks before an in-app navigation and lets the user keep editing', async () => {
		render(UnsavedChanges, { props: { dirty: true } });

		const cancel = navigate();
		expect(cancel).toHaveBeenCalledOnce();
		expect(await screen.findByRole('dialog', { name: 'Discard unsaved changes?' })).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Keep editing' }));
		expect(nav.goto).not.toHaveBeenCalled();
	});

	it('goes where the user was headed once the changes are discarded', async () => {
		render(UnsavedChanges, { props: { dirty: true } });

		navigate('/models?tab=x');
		await fireEvent.click(await screen.findByRole('button', { name: 'Discard changes' }));

		expect(nav.goto).toHaveBeenCalledWith('/models?tab=x');
	});

	it('does not ask when nothing changed', () => {
		render(UnsavedChanges, { props: { dirty: false } });

		expect(navigate()).not.toHaveBeenCalled();
		expect(screen.queryByRole('dialog')).toBeNull();
	});

	it('follows the dirty flag, so a saved form leaves without a second question', async () => {
		const view = render(UnsavedChanges, { props: { dirty: true } });
		await view.rerender({ dirty: false });

		expect(navigate()).not.toHaveBeenCalled();
	});

	it('leaves the browser to prompt on reload or closing the tab only when dirty', async () => {
		const view = render(UnsavedChanges, { props: { dirty: true } });

		const dirtyEvent = new Event('beforeunload', { cancelable: true });
		window.dispatchEvent(dirtyEvent);
		expect(dirtyEvent.defaultPrevented).toBe(true);

		await view.rerender({ dirty: false });
		const cleanEvent = new Event('beforeunload', { cancelable: true });
		window.dispatchEvent(cleanEvent);
		expect(cleanEvent.defaultPrevented).toBe(false);
	});
});
