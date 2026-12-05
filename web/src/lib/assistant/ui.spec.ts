import { describe, expect, it } from 'vitest';
import { AssistantUi } from './ui.svelte';

describe('AssistantUi', () => {
	it('lists what pages offer once, and forgets a page that left', () => {
		const ui = new AssistantUi();
		const query = { kind: 'query' as const, id: 'q1', label: 'Revenue' };
		const leaveWorkbench = ui.provide('workbench', [query]);
		const leaveModel = ui.provide('model', [
			query,
			{ kind: 'model' as const, id: 'm1', label: 'Orders' }
		]);

		expect(ui.offers.map((o) => o.id)).toEqual(['q1', 'm1']);
		leaveModel();
		expect(ui.offers.map((o) => o.id)).toEqual(['q1']);
		leaveWorkbench();
		expect(ui.offers).toEqual([]);
	});

	it('replaces a source instead of adding to it', () => {
		const ui = new AssistantUi();
		ui.provide('data', [{ kind: 'table', id: 't1', label: 'one' }]);
		const leave = ui.provide('data', [{ kind: 'table', id: 't2', label: 'two' }]);
		expect(ui.offers.map((o) => o.id)).toEqual(['t2']);
		leave();
		expect(ui.offers).toEqual([]);
	});

	it('opens the drawer, or asks the workbench for its tab', () => {
		const ui = new AssistantUi();
		ui.open(false);
		expect(ui.drawerOpen).toBe(true);
		const before = ui.focusRequest;
		ui.open(true);
		expect(ui.focusRequest).toBe(before + 1);
	});
});
