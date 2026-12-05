import { beforeEach, describe, expect, it, vi } from 'vitest';

const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({ goto: nav.goto, beforeNavigate: vi.fn() }));

import { editor } from '#lib/stores/editor.svelte.js';
import { clearTarget, looksLikeSql, openInWorkbench, type SqlTarget } from './openSql';

const target = (binding: string): SqlTarget => ({
	binding_id: binding,
	catalog_id: 'c',
	catalog_name: 'Lake',
	engine_id: 'e',
	engine_name: 'trino',
	engine_kind: 'trino',
	engine_catalog_name: 'lake',
	mode: 'managed',
	is_default: false
});

describe('clearTarget', () => {
	it('uses the workspace default when it is a target', () => {
		expect(clearTarget([target('a'), target('b')], 'b')?.binding_id).toBe('b');
	});

	it('uses the only target', () => {
		expect(clearTarget([target('a')], null)?.binding_id).toBe('a');
	});

	it('leaves the choice to the person with several targets and no default', () => {
		expect(clearTarget([target('a'), target('b')], null)).toBeNull();
		expect(clearTarget([target('a'), target('b')], 'gone')).toBeNull();
		expect(clearTarget([], null)).toBeNull();
	});
});

describe('looksLikeSql', () => {
	it('knows SQL by its label or, without one, by how it starts', () => {
		expect(looksLikeSql('sql', 'anything')).toBe(true);
		expect(looksLikeSql('SQL', 'x')).toBe(true);
		expect(looksLikeSql('', '  WITH t AS (select 1) select * from t')).toBe(true);
		expect(looksLikeSql(undefined, 'select 1')).toBe(true);
		expect(looksLikeSql('json', 'select 1')).toBe(false);
		expect(looksLikeSql('', 'hello world')).toBe(false);
	});
});

// #1271: it opens a new tab and never touches the ones already open.
describe('openInWorkbench', () => {
	beforeEach(() => {
		editor.resetTabs();
		nav.goto.mockReset();
	});

	it('adds a tab with the SQL and target, keeps the others, and shows the workbench', () => {
		editor.activeTab.sql = 'SELECT 1 -- work in progress';
		const before = editor.tabs.length;

		openInWorkbench('SELECT 2', 'Assistant', target('b1'), 'sales');

		expect(editor.tabs).toHaveLength(before + 1);
		expect(editor.tabs[0].sql).toBe('SELECT 1 -- work in progress');
		const tab = editor.activeTab;
		expect(tab).toMatchObject({
			name: 'Assistant',
			sql: 'SELECT 2',
			bindingId: 'b1',
			schema: 'sales'
		});
		expect(nav.goto).toHaveBeenCalledWith('/sql');
	});

	it('opens without a target when there is none', () => {
		openInWorkbench('SELECT 2', 'Assistant', null, '');
		expect(editor.activeTab.bindingId).toBe('');
	});
});
