import { describe, expect, it, vi } from 'vitest';
import { tableMenuItems, writeRefusal, type TableMenuInput } from './tableMenu';

function input(overrides: Partial<TableMenuInput> = {}): TableMenuInput {
	return {
		kind: 'table',
		qualifiedName: 'lake.sales.orders',
		tableName: 'orders',
		catalogReadOnly: false,
		tableHealth: true,
		favorite: 'off',
		editor: true,
		on: {
			selectRows: vi.fn(),
			generate: vi.fn(),
			openTab: vi.fn(),
			copy: vi.fn(),
			toggleFavorite: vi.fn(),
			reloadFavorites: vi.fn()
		},
		...overrides
	};
}

const ids = (items: { id: string }[]) => items.map((item) => item.id);

describe('tableMenuItems (#1331)', () => {
	it('puts reading rows first and keeps the menu to six entries', () => {
		const items = tableMenuItems(input());
		expect(ids(items)).toEqual(['select_rows', 'generate', 'details', 'go_to', 'copy', 'favorite']);
	});

	it('leaves out the SQL templates when there is no editor', () => {
		expect(ids(tableMenuItems(input({ editor: false })))).not.toContain('generate');
	});

	it('leaves out the favorite entry when there is no workspace', () => {
		expect(ids(tableMenuItems(input({ favorite: null })))).not.toContain('favorite');
	});

	it('labels the favorite entry by its state', () => {
		const label = (favorite: 'on' | 'off') =>
			tableMenuItems(input({ favorite })).find((item) => item.id === 'favorite')?.label;
		expect(label('off')).toBe('Add to favorites');
		expect(label('on')).toBe('Remove from favorites');
	});

	it('does not guess the favorite state while the list loads, and retries after a failure', () => {
		const entry = (favorite: 'loading' | 'error') =>
			tableMenuItems(input({ favorite })).find((item) => item.id === 'favorite');
		expect(entry('loading')?.disabled).toBe(true);
		expect(entry('loading')?.reason).toBe('Loading your favorites');
		const failed = entry('error');
		expect(failed?.disabled).toBeUndefined();
		failed?.onselect?.();
	});

	it('hides snapshots and health on a view of an Iceberg-family catalog', () => {
		const goTo = tableMenuItems(input({ kind: 'view', tableHealth: true })).find(
			(item) => item.id === 'go_to'
		);
		expect(ids(goTo?.submenu ?? [])).toEqual(['tab_queries', 'tab_lineage']);
	});

	it('keeps SELECT and disables the writes of a view, with the reason', () => {
		const generate = tableMenuItems(input({ kind: 'view' })).find((item) => item.id === 'generate');
		const byId = Object.fromEntries((generate?.submenu ?? []).map((item) => [item.id, item]));
		expect(byId.select.disabled).toBe(false);
		for (const kind of ['insert', 'update', 'delete']) {
			expect(byId[kind].disabled).toBe(true);
			expect(byId[kind].reason).toBe('A view cannot be written to');
		}
	});

	it('does not offer snapshots or health for a non-Iceberg catalog', () => {
		const goTo = tableMenuItems(input({ tableHealth: false })).find((item) => item.id === 'go_to');
		expect(ids(goTo?.submenu ?? [])).toEqual(['tab_queries', 'tab_lineage']);
	});
});

describe('writeRefusal', () => {
	it('names the catalog before the kind, and is null for a writable table', () => {
		expect(writeRefusal({ kind: 'view', catalogReadOnly: true })).toBe('This catalog is read-only');
		expect(writeRefusal({ kind: 'table', catalogReadOnly: false })).toBeNull();
	});
});
