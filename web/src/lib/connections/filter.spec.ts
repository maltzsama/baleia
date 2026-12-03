import { describe, expect, it } from 'vitest';
import { makeConnection } from '../../test/factories';
import { connectionAddress, filterConnections, matchesConnection } from './filter';

const pg = makeConnection({
	id: 'c1',
	name: 'Orders warehouse',
	type: 'postgresql',
	url: '',
	config: { host: 'db.internal.example', port: '5432' }
});
const rest = makeConnection({
	id: 'c2',
	name: 'Lake',
	type: 'iceberg',
	url: 'https://lake.example/catalog',
	config: {}
});
const label = (kind: string) => (kind === 'postgresql' ? 'PostgreSQL' : undefined);

describe('connection search and filter', () => {
	it('reads the address from the host or the url', () => {
		expect(connectionAddress(pg)).toBe('db.internal.example');
		expect(connectionAddress(rest)).toBe('https://lake.example/catalog');
	});

	it.each([
		['name', 'orders', true],
		['type kind', 'postgres', true],
		['provider label', 'postgresql', true],
		['host', 'db.internal', true],
		['all words, in any order', 'internal ORDERS', true],
		['a word that is nowhere', 'orders mysql', false],
		['nothing', '', true]
	])('matches by %s', (_, query, expected) => {
		expect(matchesConnection(pg, query, 'PostgreSQL')).toBe(expected);
	});

	it('finds a connection by the url it was given', () => {
		expect(matchesConnection(rest, 'lake.example', undefined)).toBe(true);
	});

	it('narrows by type before it searches', () => {
		expect(filterConnections([pg, rest], '', 'iceberg', label).map((c) => c.id)).toEqual(['c2']);
		expect(filterConnections([pg, rest], 'lake', 'postgresql', label)).toEqual([]);
		expect(filterConnections([pg, rest], '', '', label).map((c) => c.id)).toEqual(['c1', 'c2']);
	});
});
