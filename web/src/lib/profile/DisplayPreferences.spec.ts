import { fireEvent, render, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { preferences } from '#lib/stores/preferences.svelte.js';
import DisplayPreferences from './DisplayPreferences.svelte';

describe('DisplayPreferences (#1274)', () => {
	beforeEach(() => {
		localStorage.clear();
		vi.stubGlobal(
			'matchMedia',
			vi.fn(() => ({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
		);
		preferences.load();
	});
	afterEach(() => {
		vi.unstubAllGlobals();
		preferences.reset();
	});

	const field = (name: string) => screen.getByLabelText(name) as HTMLSelectElement;

	it('starts on System with the default editor and nothing to reset', () => {
		render(DisplayPreferences);
		expect(field('Color theme').value).toBe('system');
		expect(field('Editor font size').value).toBe('13');
		expect(field('Tab size').value).toBe('2');
		expect((screen.getByLabelText(/Wrap long lines/) as HTMLInputElement).checked).toBe(false);
		expect(
			(screen.getByRole('button', { name: 'Reset to defaults' }) as HTMLButtonElement).disabled
		).toBe(true);
	});

	it('applies each choice at once and keeps it', async () => {
		render(DisplayPreferences);
		await fireEvent.change(field('Color theme'), { target: { value: 'dark' } });
		await fireEvent.change(field('Editor font size'), { target: { value: '16' } });
		await fireEvent.change(field('Tab size'), { target: { value: '4' } });
		await fireEvent.click(screen.getByLabelText(/Wrap long lines/));

		expect(preferences.dark).toBe(true);
		expect(preferences.fontSize).toBe(16);
		expect(preferences.tabSize).toBe(4);
		expect(preferences.wrap).toBe(true);
		expect(localStorage.getItem('theme')).toBe('dark');
	});

	it('agrees with the header and login switch, which change the same choice', async () => {
		render(DisplayPreferences);
		preferences.toggleDark();
		await Promise.resolve();
		expect(field('Color theme').value).toBe('dark');
	});

	it('resets everything to the defaults', async () => {
		preferences.setTheme('dark');
		preferences.setFontSize(20);
		render(DisplayPreferences);

		await fireEvent.click(screen.getByRole('button', { name: 'Reset to defaults' }));

		expect(field('Color theme').value).toBe('system');
		expect(field('Editor font size').value).toBe('13');
		expect(localStorage.getItem('theme')).toBeNull();
	});

	// #1213: where `/` opens is chosen here, for this browser.
	it('chooses the start page', async () => {
		render(DisplayPreferences);
		expect(field('Start page').value).toBe('sql');
		await fireEvent.change(field('Start page'), { target: { value: 'home' } });
		expect(preferences.landing).toBe('home');
		expect(localStorage.getItem('baleia.landing')).toBe('home');
	});
});
