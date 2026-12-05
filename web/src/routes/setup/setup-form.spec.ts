import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import { http, server } from '../../test/server';
import { renderPage } from '../../test/render';
import SetupPage from './+page.svelte';

async function fill() {
	await fireEvent.input(screen.getByLabelText('First name'), { target: { value: 'Ada' } });
	await fireEvent.input(screen.getByLabelText('Email'), { target: { value: 'ada@example.com' } });
	await fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'correct-horse' } });
	await fireEvent.input(screen.getByLabelText('Confirm password'), {
		target: { value: 'correct-horse' }
	});
}

// #484: Enter submits the admin step once, and errors are announced
// without losing what was typed.
describe('setup admin step', () => {
	it('submits on Enter once, even while the request is slow', async () => {
		let calls = 0;
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.post('/setup/admin', async ({ response }) => {
				calls++;
				await gate;
				return response(409).json({ code: 'conflict', message: 'already set up' });
			})
		);
		render(SetupPage);
		await fill();

		const email = screen.getByLabelText('Email');
		await fireEvent.submit(email.closest('form')!);
		await fireEvent.submit(email.closest('form')!);
		release();

		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(calls).toBe(1);
		expect((screen.getByLabelText('Email') as HTMLInputElement).value).toBe('ada@example.com');
	});

	it('announces a validation error', async () => {
		render(SetupPage);
		await fireEvent.submit(screen.getByLabelText('Email').closest('form')!);
		await waitFor(() => expect(screen.getByRole('alert')).toBeTruthy());
	});
});

// #1255: the project link names the real repository and opens safely.
describe('setup project link', () => {
	it('points at the repository and opens in a new tab without the opener', () => {
		render(SetupPage);
		const link = screen.getByRole('link', { name: 'github.com/maltzsama/baleia' });
		expect(link.getAttribute('href')).toBe('https://github.com/maltzsama/baleia');
		expect(link.getAttribute('target')).toBe('_blank');
		expect(link.getAttribute('rel')).toBe('noopener noreferrer');
	});
});

// #1317: the wizard uses the Baleia logo and offers the same theme switch as the login page.
describe('setup branding and theme', () => {
	it('shows the logo and a named switch that changes the theme', async () => {
		const { container } = renderPage(SetupPage);
		expect(container.querySelector('img[src$="baleia.svg"]')).toBeTruthy();
		const toggle = screen.getByRole('switch', { name: 'Dark theme' });
		const before = toggle.getAttribute('aria-checked');
		await fireEvent.click(toggle);
		expect(toggle.getAttribute('aria-checked')).not.toBe(before);
		await fireEvent.click(toggle);
		expect(toggle.getAttribute('aria-checked')).toBe(before);
	});

	it('keeps the side panel text off the dark purple at low contrast', () => {
		const { container } = renderPage(SetupPage);
		// slate-600 and slate-700 give 1.9:1 and 1.4:1 on the panel; AA needs 4.5:1.
		const panel = container.querySelector('.bg-brand-dark');
		expect(panel).toBeTruthy();
		expect(panel!.innerHTML).not.toMatch(/text-slate-(600|700)|border-slate-800/);
	});
});
