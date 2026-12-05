import { describe, expect, it } from 'vitest';
import type { Favorite } from '#lib/stores/favorites.svelte.js';
import { favoritePath } from './links';

const base = { name: 'orders', created_at: '2026-01-01T00:00:00Z' };

describe('favoritePath', () => {
	it('opens a saved query by its id', () => {
		const item = { ...base, kind: 'saved_query', resource_id: 'q1' } as Favorite;
		expect(favoritePath('w1', item)).toBe('/sql/q/q1');
	});

	it('opens a table the way the data explorer addresses it, one ns per level', () => {
		const item = {
			...base,
			kind: 'table',
			resource_id: 't1',
			catalog_id: 'c1',
			namespace: ['sales', 'eu west']
		} as Favorite;
		const url = new URL(favoritePath('w1', item), 'http://x');
		expect(url.pathname).toBe('/data');
		expect(url.searchParams.get('ws')).toBe('w1');
		expect(url.searchParams.get('catalog')).toBe('c1');
		expect(url.searchParams.getAll('ns')).toEqual(['sales', 'eu west']);
		expect(url.searchParams.get('table')).toBe('orders');
	});
});
