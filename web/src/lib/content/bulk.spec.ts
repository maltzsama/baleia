import { describe, expect, it } from 'vitest';
import { folderOptions, mergeResults, runBulk } from './bulk';

const folder = (id: string, name: string, parent: string | null) =>
	({ id, name, parent_id: parent }) as Parameters<typeof folderOptions>[0][number];

describe('folderOptions', () => {
	it('lists folders in tree order, indented by depth', () => {
		const options = folderOptions([
			folder('c', 'Child', 'a'),
			folder('b', 'Beta', null),
			folder('a', 'Alpha', null)
		]);
		expect(options.map((o) => o.label)).toEqual(['Beta', 'Alpha', '— Child']);
		expect(options.map((o) => o.value)).toEqual(['b', 'a', 'c']);
	});

	it('does not loop on a cycle', () => {
		const options = folderOptions([folder('a', 'A', 'b'), folder('b', 'B', 'a')]);
		expect(options).toEqual([]);
	});
});

describe('runBulk', () => {
	const items = [
		{ id: '1', name: 'one' },
		{ id: '2', name: 'two' },
		{ id: '3', name: 'three' }
	];

	it('records each item and goes on after a failure', async () => {
		const seen: string[] = [];
		const progress: number[] = [];
		const results = await runBulk(
			items,
			async (item) => {
				seen.push(item.id);
				if (item.id === '2') return 'denied';
				if (item.id === '3') throw new Error('network');
				return null;
			},
			{ progress: (n) => progress.push(n) }
		);
		expect(seen).toEqual(['1', '2', '3']);
		expect(results.map((r) => r.error)).toEqual([null, 'denied', 'network']);
		expect(progress).toEqual([1, 2, 3]);
	});

	it('stops between items once the caller is gone', async () => {
		let alive = true;
		const results = await runBulk(
			items,
			async () => {
				alive = false;
				return null;
			},
			{ current: () => alive }
		);
		expect(results).toHaveLength(1);
	});
});

describe('mergeResults', () => {
	it('lets a retry replace the failure of the same item', () => {
		const merged = mergeResults(
			[
				{ id: '1', name: 'one', error: null },
				{ id: '2', name: 'two', error: 'denied' }
			],
			[{ id: '2', name: 'two', error: null }]
		);
		expect(merged).toEqual([
			{ id: '1', name: 'one', error: null },
			{ id: '2', name: 'two', error: null }
		]);
	});
});
