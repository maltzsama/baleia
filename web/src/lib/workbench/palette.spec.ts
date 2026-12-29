import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { registerProvider, resetProviders } from '#lib/palette/registry.js';
import { toasts } from '#lib/ui/toasts.svelte.js';
import CommandPalette from './CommandPalette.svelte';

describe('command palette', () => {
	beforeEach(() => {
		resetProviders();
	});

	it('searches the registered providers and runs the selected item on Enter', async () => {
		const run = vi.fn();
		registerProvider({
			id: 'test',
			label: 'Test',
			search: (query) =>
				[{ id: 'alpha', label: 'Alpha', group: 'Test', run }].filter((item) =>
					item.label.toLowerCase().includes(query.toLowerCase())
				)
		});

		render(CommandPalette, { props: { open: true } });

		expect(await screen.findByText('Alpha')).toBeTruthy();
		await fireEvent.keyDown(screen.getByRole('combobox', { name: 'Command palette' }), {
			key: 'Enter'
		});
		await waitFor(() => expect(run).toHaveBeenCalledOnce());
	});

	it('quick open only queries the saved-query provider', async () => {
		const queries = vi.fn(() => [
			{ id: 'q', label: 'Revenue', group: 'Saved queries', run: vi.fn() }
		]);
		const tables = vi.fn(() => [{ id: 't', label: 'Orders', group: 'Tables', run: vi.fn() }]);
		registerProvider({ id: 'queries', label: 'Saved queries', quick: true, search: queries });
		registerProvider({ id: 'tables', label: 'Tables', search: tables });

		render(CommandPalette, { props: { open: true, mode: 'quick' } });

		expect(await screen.findByText('Revenue')).toBeTruthy();
		expect(screen.queryByText('Orders')).toBeNull();
		expect(tables).not.toHaveBeenCalled();
	});
	it('leaves quick-open-only providers out of the command palette (#943)', async () => {
		const queries = vi.fn(() => [
			{ id: 'q', label: 'Revenue', group: 'Saved queries', run: vi.fn() }
		]);
		const search = vi.fn(() => [{ id: 's', label: 'Orders', group: 'Table', run: vi.fn() }]);
		registerProvider({ id: 'queries', label: 'Saved queries', quickOnly: true, search: queries });
		registerProvider({ id: 'search', label: 'Results', search });

		render(CommandPalette, { props: { open: true } });

		expect(await screen.findByText('Orders')).toBeTruthy();
		expect(screen.queryByText('Revenue')).toBeNull();
		expect(queries).not.toHaveBeenCalled();
	});
	// #472: the input is a combobox that names the option Enter will run.
	it('announces the active option and runs that one on Enter', async () => {
		const alpha = vi.fn();
		const beta = vi.fn();
		registerProvider({
			id: 'test',
			label: 'Test',
			search: () => [
				{ id: 'alpha', label: 'Alpha', group: 'Test', run: alpha },
				{ id: 'beta', label: 'Beta', group: 'Test', run: beta }
			]
		});
		render(CommandPalette, { props: { open: true } });
		await screen.findByText('Beta');
		const input = screen.getByRole('combobox', { name: 'Command palette' });
		const list = screen.getByRole('listbox');
		expect(input.getAttribute('aria-controls')).toBe(list.id);
		expect(input.getAttribute('aria-expanded')).toBe('true');

		const activeText = () =>
			document.getElementById(input.getAttribute('aria-activedescendant')!)?.textContent;
		expect(activeText()).toContain('Alpha');
		await fireEvent.keyDown(input, { key: 'ArrowDown' });
		expect(activeText()).toContain('Beta');
		await fireEvent.keyDown(input, { key: 'Enter' });
		await waitFor(() => expect(beta).toHaveBeenCalledOnce());
		expect(alpha).not.toHaveBeenCalled();
	});
	// #1183: the results are debounced, so Enter must not run the previous query's item.
	it('does not run a stale item while the new query is still debounced (#1183)', async () => {
		const run = vi.fn();
		registerProvider({
			id: 'test',
			label: 'Test',
			search: (query) => [
				{ id: `alpha-${query}`, label: query ? `Alpha ${query}` : 'Alpha', group: 'Test', run }
			]
		});
		render(CommandPalette, { props: { open: true } });
		expect(await screen.findByText('Alpha')).toBeTruthy();

		const input = screen.getByRole('combobox', { name: 'Command palette' });
		await fireEvent.input(input, { target: { value: 'beta' } });
		await fireEvent.keyDown(input, { key: 'Enter' });
		expect(run).not.toHaveBeenCalled();

		expect(await screen.findByText('Alpha beta')).toBeTruthy();
		await fireEvent.keyDown(input, { key: 'Enter' });
		await waitFor(() => expect(run).toHaveBeenCalledOnce());
	});
	it('asks a quick-only provider in quick mode (#1183)', async () => {
		const search = vi.fn(() => [
			{ id: 'q', label: 'Revenue', group: 'Saved queries', run: vi.fn() }
		]);
		registerProvider({ id: 'queries', label: 'Saved queries', quickOnly: true, search });

		render(CommandPalette, { props: { open: true, mode: 'quick' } });

		expect(await screen.findByText('Revenue')).toBeTruthy();
		expect(search).toHaveBeenCalled();
	});
	it('does not surface a rejecting provider as an unhandled rejection (#1183)', async () => {
		const run = vi.fn(() => Promise.reject(new Error('provider failed')));
		registerProvider({
			id: 'broken',
			label: 'Broken',
			search: () => [{ id: 'broken', label: 'Broken item', group: 'Test', run }]
		});
		render(CommandPalette, { props: { open: true } });
		expect(await screen.findByText('Broken item')).toBeTruthy();

		await fireEvent.keyDown(screen.getByRole('combobox', { name: 'Command palette' }), {
			key: 'Enter'
		});
		await waitFor(() => expect(run).toHaveBeenCalledOnce());
		expect(toasts.items.some((toast) => toast.tone === 'error')).toBe(true);
	});
});
