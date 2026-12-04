import { describe, expect, it } from 'vitest';
import { symbolAt, unquoteIdentifier } from './sqlContext';

// `|` marks the cursor.
async function at(text: string, name: string | null = 'trino') {
	const pos = text.indexOf('|');
	return symbolAt(name, text.slice(0, pos) + text.slice(pos + 1), pos);
}

describe('unquoteIdentifier', () => {
	it.each([
		['"a""b"', 'a"b'],
		['`x`', 'x'],
		['[y]', 'y'],
		['plain', 'plain']
	])('%s', (input, out) => expect(unquoteIdentifier(input)).toBe(out));
});

describe('symbolAt (#1217)', () => {
	it('finds a table where it is written, quoted or not', async () => {
		expect(await at('SELECT * FROM sales.ord|ers')).toMatchObject({
			kind: 'table',
			table: { path: ['sales', 'orders'] }
		});
		expect(await at('SELECT * FROM "sales"."Ord|ers"')).toMatchObject({
			kind: 'table',
			table: { path: ['sales', 'Orders'] }
		});
	});

	it('says nothing of a schema part, a keyword, a string or a comment', async () => {
		expect(await at('SELECT * FROM sal|es.orders')).toBeNull();
		expect(await at('SEL|ECT 1 FROM t')).toBeNull();
		expect(await at("SELECT 'or|ders' FROM t")).toBeNull();
		expect(await at('SELECT 1 -- or|ders\nFROM t')).toBeNull();
	});

	it('resolves an alias to its table and a qualified column to that table', async () => {
		expect(await at('SELECT |o.id FROM sales.orders o')).toMatchObject({
			kind: 'table',
			table: { path: ['sales', 'orders'], alias: 'o' }
		});
		expect(await at('SELECT o.i|d FROM sales.orders o')).toMatchObject({
			kind: 'column',
			name: 'id',
			qualified: true,
			tables: [{ path: ['sales', 'orders'] }]
		});
		expect(await at('SELECT * FROM sales.orders o WHERE o.i|d = 1')).toMatchObject({
			kind: 'column',
			name: 'id'
		});
	});

	it('does not guess when an alias is repeated', async () => {
		expect(await at('SELECT a.i|d FROM t1 a JOIN t2 a ON 1=1')).toBeNull();
	});

	it('resolves an unqualified column only in a plain single-select statement', async () => {
		expect(await at('SELECT am|ount FROM sales.orders')).toMatchObject({
			kind: 'column',
			name: 'amount',
			qualified: false,
			tables: [{ path: ['sales', 'orders'] }]
		});
		expect(await at('SELECT am|ount FROM (SELECT amount FROM t) x')).toBeNull();
		expect(await at('SELECT * FROM t WHERE x IN (SELECT am|ount FROM u)')).toBeNull();
	});

	it('leaves CTEs, derived tables and select aliases alone', async () => {
		expect(await at('WITH o AS (SELECT 1 id) SELECT * FROM o|')).toBeNull();
		expect(await at('WITH orders AS (SELECT 1 id) SELECT * FROM ord|ers')).toBeNull();
		expect(await at('WITH o AS (SELECT 1 id) SELECT o.i|d FROM o')).toBeNull();
		expect(await at('SELECT d|.id FROM (SELECT 1 id) d')).toBeNull();
		expect(await at('SELECT sum(x) AS to|tal FROM t')).toBeNull();
		expect(await at('SELECT cou|nt(*) FROM t')).toBeNull();
	});

	it('leaves a CTE with a column list and a select-list alias alone', async () => {
		expect(await at('WITH nation(id) AS (SELECT 1) SELECT * FROM na|tion')).toBeNull();
		expect(await at('SELECT price AS amount FROM orders ORDER BY am|ount')).toBeNull();
		expect(await at('SELECT pr|ice AS amount FROM orders ORDER BY amount')).toMatchObject({
			kind: 'column',
			name: 'price'
		});
	});

	it('names the catalog-qualified column', async () => {
		expect(await at('SELECT lake.sales.orders.i|d FROM lake.sales.orders')).toMatchObject({
			kind: 'column',
			name: 'id',
			tables: [{ path: ['lake', 'sales', 'orders'] }]
		});
	});
});
