import { fireEvent, render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import Tabs from './Tabs.svelte';

const tabs = [
	{ id: 'a', label: 'Alpha' },
	{ id: 'b', label: 'Beta' }
];

describe('Tabs', () => {
	it('prefixes ids, names the list and points the open tab at its panel only when asked (#1210)', () => {
		render(Tabs, {
			props: { tabs, active: 'a', idPrefix: 'x-', label: 'Sections', controls: true }
		});
		expect(screen.getByRole('tablist', { name: 'Sections' })).toBeTruthy();
		const alpha = screen.getByRole('tab', { name: 'Alpha' });
		expect(alpha.id).toBe('x-tab-a');
		expect(alpha.getAttribute('aria-controls')).toBe('x-panel-a');
		// A closed tab has no panel to point at.
		expect(screen.getByRole('tab', { name: 'Beta' }).hasAttribute('aria-controls')).toBe(false);
	});

	it('does not reference a panel the caller never renders', () => {
		render(Tabs, { props: { tabs, active: 'a' } });
		for (const tab of screen.getAllByRole('tab')) {
			expect(tab.hasAttribute('aria-controls')).toBe(false);
		}
	});

	it('reports the chosen tab', async () => {
		const onchange = vi.fn();
		render(Tabs, { props: { tabs, active: 'a', onchange } });
		await fireEvent.click(screen.getByRole('tab', { name: 'Beta' }));
		expect(onchange).toHaveBeenCalledWith('b');
	});
});
