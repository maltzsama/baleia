import { describe, expect, it } from 'vitest';
import { nextSort, sortFromParams, sortRows } from './sort';

type Row = { id: number; name?: string | null; size?: number };

describe('sortRows', () => {
	const rows: Row[] = [
		{ id: 1, name: 'item 10', size: 3 },
		{ id: 2, name: 'Item 2', size: 1 },
		{ id: 3, name: null, size: 2 },
		{ id: 4, name: 'alpha', size: 2 }
	];
	const ids = (list: Row[]) => list.map((row) => row.id);

	it('reads numbers in text as numbers and ignores case', () => {
		expect(ids(sortRows(rows, { key: 'name', direction: 'asc' }))).toEqual([4, 2, 1, 3]);
	});

	it('puts a missing value last in either direction', () => {
		expect(ids(sortRows(rows, { key: 'name', direction: 'desc' }))).toEqual([1, 2, 4, 3]);
	});

	it('keeps equal values in the order they came in', () => {
		expect(ids(sortRows(rows, { key: 'size', direction: 'asc' }))).toEqual([2, 3, 4, 1]);
		expect(ids(sortRows(rows, { key: 'size', direction: 'desc' }))).toEqual([1, 3, 4, 2]);
	});

	it('compares what the caller reads, and leaves the input alone', () => {
		const copy = [...rows];
		const sorted = sortRows(rows, { key: 'x', direction: 'asc' }, (row) => -row.id);
		expect(ids(sorted)).toEqual([4, 3, 2, 1]);
		expect(rows).toEqual(copy);
	});

	it('returns the rows as they are without a sort', () => {
		expect(ids(sortRows(rows, undefined))).toEqual([1, 2, 3, 4]);
	});
});

describe('nextSort', () => {
	it('starts ascending and flips on the same column', () => {
		expect(nextSort(undefined, 'name')).toEqual({ key: 'name', direction: 'asc' });
		expect(nextSort({ key: 'name', direction: 'asc' }, 'name')).toEqual({
			key: 'name',
			direction: 'desc'
		});
		expect(nextSort({ key: 'name', direction: 'desc' }, 'name')).toEqual({
			key: 'name',
			direction: 'asc'
		});
		expect(nextSort({ key: 'name', direction: 'desc' }, 'size')).toEqual({
			key: 'size',
			direction: 'asc'
		});
	});
});

describe('sortFromParams', () => {
	it('accepts only a column the page offers', () => {
		expect(sortFromParams('name', 'desc', ['name'])).toEqual({ key: 'name', direction: 'desc' });
		expect(sortFromParams('name', 'sideways', ['name'])).toEqual({
			key: 'name',
			direction: 'asc'
		});
		expect(sortFromParams('secret', 'asc', ['name'])).toBeUndefined();
	});
});
