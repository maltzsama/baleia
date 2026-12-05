import { describe, expect, it } from 'vitest';
import { isTableTab, resolveTab, TABLE_TABS, tableTabs } from './tabs';

describe('table tabs (#1210)', () => {
	it('lists the sections in order, each with a label', () => {
		expect(tableTabs().map((tab) => tab.id)).toEqual([...TABLE_TABS]);
		expect(tableTabs().map((tab) => tab.label)).toEqual([
			'Overview',
			'Columns',
			'Preview',
			'Queries',
			'Lineage',
			'Snapshots',
			'Health'
		]);
	});

	it('knows its own sections only', () => {
		expect(isTableTab('queries')).toBe(true);
		expect(isTableTab('settings')).toBe(false);
		expect(isTableTab('')).toBe(false);
		expect(isTableTab(null)).toBe(false);
	});

	it('opens the section a link names, else Columns for a column link, else Overview', () => {
		expect(resolveTab('health')).toBe('health');
		expect(resolveTab('health', 'id')).toBe('health');
		expect(resolveTab('', 'id')).toBe('columns');
		expect(resolveTab(null, 'id')).toBe('columns');
		expect(resolveTab('')).toBe('overview');
		expect(resolveTab('nope')).toBe('overview');
		expect(resolveTab('nope', 'id')).toBe('columns');
	});
});
