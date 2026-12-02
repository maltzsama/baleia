import { createRawSnippet } from 'svelte';
import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';

import Modal from './Modal.svelte';

const body = createRawSnippet(() => ({ render: () => '<p>Dialog body</p>' }));

describe('Modal', () => {
	it('opens as a modal dialog and closes with the header button', async () => {
		const onclose = vi.fn();
		render(Modal, {
			props: { open: true, title: 'Confirm', onclose, children: body }
		});

		const dialog = screen.getByRole('dialog');
		expect(dialog).toBeTruthy();
		expect(dialog.getAttribute('open')).not.toBeNull();
		expect(screen.getByText('Dialog body')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));
		expect(onclose).toHaveBeenCalledOnce();
	});
});

// #1236: a dialog with changes asks before Esc or the close button close it.
describe('Modal with unsaved changes', () => {
	function openDirty(dirty: boolean) {
		const onclose = vi.fn();
		render(Modal, { props: { open: true, title: 'Edit', dirty, onclose, children: body } });
		return { onclose, dialog: screen.getByRole('dialog') };
	}

	function pressEscape(dialog: HTMLElement) {
		const event = new Event('cancel', { cancelable: true });
		dialog.dispatchEvent(event);
		return event;
	}

	it('asks on Escape instead of closing, and keeps editing', async () => {
		const { onclose, dialog } = openDirty(true);

		expect(pressEscape(dialog).defaultPrevented).toBe(true);
		expect(
			await screen.findByRole('alertdialog', { name: 'Discard unsaved changes?' })
		).toBeTruthy();
		expect(onclose).not.toHaveBeenCalled();

		await fireEvent.click(screen.getByRole('button', { name: 'Keep editing' }));
		expect(screen.queryByRole('alertdialog')).toBeNull();
		expect(screen.getByText('Dialog body')).toBeTruthy();
		expect(onclose).not.toHaveBeenCalled();
	});

	it('asks on the close button and closes once discarded', async () => {
		const { onclose } = openDirty(true);

		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));
		expect(onclose).not.toHaveBeenCalled();
		await fireEvent.click(screen.getByRole('button', { name: 'Discard changes' }));
		expect(onclose).toHaveBeenCalledOnce();
	});

	it('moves focus to the safe answer and lets Escape on the question go back', async () => {
		const { dialog } = openDirty(true);
		pressEscape(dialog);
		const keep = await screen.findByRole('button', { name: 'Keep editing' });
		expect(document.activeElement).toBe(keep);

		pressEscape(dialog);
		await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull());
	});

	it('does not ask when nothing changed', async () => {
		const { onclose, dialog } = openDirty(false);

		expect(pressEscape(dialog).defaultPrevented).toBe(false);
		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));
		expect(screen.queryByRole('alertdialog')).toBeNull();
		expect(onclose).toHaveBeenCalledOnce();
	});
});
