import { describe, expect, it } from 'vitest';
import type { ColumnMeta } from './format';
import {
	cycleSort,
	emptyView,
	isSortable,
	isViewActive,
	needsValue,
	opsFor,
	serializeView,
	shownColumns,
	type ResultView
} from './view';

const column = (name: string, kind: ColumnMeta['kind'] = 'string'): ColumnMeta => ({
	name,
	type: kind,
	nativeType: '',
	kind,
	nested: kind === 'nested'
});
const columns = [column('id', 'number'), column('name'), column('tags', 'nested')];
const view = (patch: Partial<ResultView>): ResultView => ({ ...emptyView(), ...patch });

describe('serializeView', () => {
	it('is empty when nothing changes the rows, whatever the layout', () => {
		expect(serializeView(emptyView(), columns)).toBe('');
		expect(serializeView(view({ hidden: ['name'], pinned: ['id'] }), columns)).toBe('');
		expect(serializeView(view({ search: '   ' }), columns)).toBe('');
		expect(isViewActive(view({ hidden: ['name'] }))).toBe(false);
	});

	it('writes the sort, filters and search the API takes', () => {
		const text = serializeView(
			view({
				sort: [
					{ column: 'id', desc: true },
					{ column: 'name', desc: false }
				],
				filters: [
					{ id: 1, column: 'id', op: 'gte', value: '10' },
					{ id: 2, column: 'name', op: 'is_null', value: 'ignored' }
				],
				search: ' ada '
			}),
			columns
		);
		expect(JSON.parse(text)).toEqual({
			sort: [{ column: 'id', desc: true }, { column: 'name' }],
			filters: [
				{ column: 'id', op: 'gte', value: '10' },
				{ column: 'name', op: 'is_null' }
			],
			search: { query: 'ada' }
		});
	});

	it('limits the search to the columns shown', () => {
		const text = serializeView(view({ search: 'x', hidden: ['name'], pinned: ['tags'] }), columns);
		expect(JSON.parse(text)).toEqual({ search: { query: 'x', columns: ['tags', 'id'] } });
	});
});

describe('shownColumns', () => {
	it('puts pinned columns first, in the order they were pinned, and drops hidden ones', () => {
		const shown = shownColumns(columns, view({ pinned: ['tags', 'name'], hidden: ['id'] }));
		expect(shown.map((c) => c.name)).toEqual(['tags', 'name']);
		expect(shownColumns(columns, view({ pinned: ['name'] })).map((c) => c.name)).toEqual([
			'name',
			'id',
			'tags'
		]);
	});
});

describe('cycleSort', () => {
	it('goes ascending, descending, then off', () => {
		let current = emptyView();
		current = { ...current, sort: cycleSort(current, 'id', false) };
		expect(current.sort).toEqual([{ column: 'id', desc: false }]);
		current = { ...current, sort: cycleSort(current, 'id', false) };
		expect(current.sort).toEqual([{ column: 'id', desc: true }]);
		current = { ...current, sort: cycleSort(current, 'id', false) };
		expect(current.sort).toEqual([]);
	});

	it('replaces the sort on a plain click and adds a key on a shift-click', () => {
		const sorted = view({ sort: [{ column: 'id', desc: false }] });
		expect(cycleSort(sorted, 'name', false)).toEqual([{ column: 'name', desc: false }]);
		expect(cycleSort(sorted, 'name', true)).toEqual([
			{ column: 'id', desc: false },
			{ column: 'name', desc: false }
		]);
		const both = view({
			sort: [
				{ column: 'id', desc: false },
				{ column: 'name', desc: false }
			]
		});
		expect(cycleSort(both, 'id', true)).toEqual([
			{ column: 'id', desc: true },
			{ column: 'name', desc: false }
		]);
		expect(
			cycleSort(
				view({
					sort: [
						{ column: 'id', desc: true },
						{ column: 'name', desc: false }
					]
				}),
				'id',
				true
			)
		).toEqual([{ column: 'name', desc: false }]);
	});
});

describe('operators', () => {
	it('offers only what fits the column', () => {
		expect(opsFor('boolean')).toEqual(['eq', 'ne', 'is_null', 'not_null']);
		expect(opsFor('number')).toContain('gte');
		expect(opsFor('number')).not.toContain('contains');
		expect(opsFor('string')[0]).toBe('contains');
		expect(opsFor('nested')).not.toContain('gt');
		expect(needsValue('is_null')).toBe(false);
		expect(needsValue('eq')).toBe(true);
		expect(isSortable(column('tags', 'nested'))).toBe(false);
		expect(isSortable(column('id', 'number'))).toBe(true);
	});
});
