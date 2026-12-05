import { fireEvent, render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import OneTimeSecret from './OneTimeSecret.svelte';

// #1241: the secret cannot be closed before it was copied, and every way of
// closing clears it from the parent.
describe('OneTimeSecret', () => {
	function open() {
		const onacknowledge = vi.fn();
		render(OneTimeSecret, { props: { open: true, secret: 'bal_secret_123', onacknowledge } });
		return { onacknowledge, dialog: screen.getByRole('dialog') };
	}

	const asked = () => screen.queryByRole('alertdialog', { name: 'Close without copying?' });

	it('asks on Escape and keeps the secret until the user confirms', async () => {
		const { onacknowledge, dialog } = open();

		const escape = new Event('cancel', { cancelable: true });
		dialog.dispatchEvent(escape);
		expect(escape.defaultPrevented).toBe(true);
		expect(await screen.findByRole('alertdialog', { name: 'Close without copying?' })).toBeTruthy();
		expect(screen.getByText('bal_secret_123')).toBeTruthy();
		expect(onacknowledge).not.toHaveBeenCalled();

		await fireEvent.click(screen.getByRole('button', { name: 'Back to the value' }));
		expect(asked()).toBeNull();
		expect(screen.getByText('bal_secret_123')).toBeTruthy();
		expect(onacknowledge).not.toHaveBeenCalled();
	});

	it('asks on the close button, then clears the secret when closed anyway', async () => {
		const { onacknowledge } = open();

		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));
		expect(asked()).toBeTruthy();
		expect(onacknowledge).not.toHaveBeenCalled();

		await fireEvent.click(screen.getByRole('button', { name: 'Close anyway' }));
		expect(onacknowledge).toHaveBeenCalledOnce();
	});

	it('closes with Done only after the copy is acknowledged, and clears the secret', async () => {
		const { onacknowledge } = open();
		const done = screen.getByRole('button', { name: 'Done' }) as HTMLButtonElement;
		expect(done.disabled).toBe(true);

		await fireEvent.click(screen.getByRole('checkbox', { name: 'I have copied this value' }));
		expect(done.disabled).toBe(false);
		await fireEvent.click(done);
		expect(onacknowledge).toHaveBeenCalledOnce();
		expect(asked()).toBeNull();
	});

	it('closes without asking once acknowledged, by Escape or the close button', async () => {
		const { onacknowledge, dialog } = open();
		await fireEvent.click(screen.getByRole('checkbox', { name: 'I have copied this value' }));

		const escape = new Event('cancel', { cancelable: true });
		dialog.dispatchEvent(escape);
		expect(escape.defaultPrevented).toBe(false);
		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));
		expect(asked()).toBeNull();
		expect(onacknowledge).toHaveBeenCalledOnce();
	});
});
