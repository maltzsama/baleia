import { describe, expect, it } from 'vitest';
import type { ColumnMeta } from '#lib/results/format.js';
import {
	axisFor,
	CHART_ROW_LIMIT,
	MAX_CATEGORIES,
	MAX_MARKS,
	MAX_SERIES,
	niceTicks,
	numeric,
	prepare,
	sampleEvenly,
	suggest,
	normalize,
	typeAvailable,
	validConfig,
	withType,
	type ChartConfig
} from './model';

function col(name: string, kind: ColumnMeta['kind'], scale?: number): ColumnMeta {
	return { name, type: kind, nativeType: '', kind, nested: false, scale };
}

const day = 86_400_000;

function cells(rows: unknown[][]) {
	return (row: number, column: number) => rows[row]?.[column];
}

describe('suggest', () => {
	it('plots a time column as a line', () => {
		const out = suggest([col('day', 'date'), col('n', 'number')], 10);
		expect(out).toEqual({
			config: { type: 'line', x: 0, y: 1, series: -1, aggregate: 'none' }
		});
	});

	it('plots a text column as a summed bar', () => {
		const out = suggest([col('city', 'string'), col('n', 'number')], 10);
		expect(out).toEqual({
			config: { type: 'bar', x: 0, y: 1, series: -1, aggregate: 'sum' }
		});
	});

	it('plots two numbers as a scatter', () => {
		const out = suggest([col('a', 'number'), col('b', 'decimal')], 10);
		expect(out).toMatchObject({ config: { type: 'scatter', x: 0, y: 1 } });
	});

	it('says why a result cannot be charted', () => {
		expect(suggest([col('a', 'string'), col('b', 'string')], 3)).toEqual({
			unsuitable: 'no_numeric'
		});
		expect(suggest([col('a', 'number')], 3)).toEqual({ unsuitable: 'no_axis' });
		expect(suggest([col('a', 'string'), col('b', 'number')], 0)).toEqual({
			unsuitable: 'no_rows'
		});
		expect(suggest([col('a', 'nested'), col('b', 'number')], 3)).toEqual({
			unsuitable: 'no_axis'
		});
	});
});

describe('config validity', () => {
	const columns = [col('city', 'string'), col('n', 'number'), col('day', 'date')];
	const base: ChartConfig = { type: 'bar', x: 0, y: 1, series: -1, aggregate: 'sum' };

	it('accepts the suggestion and rejects columns that do not fit', () => {
		expect(validConfig(base, columns)).toBe(true);
		expect(validConfig({ ...base, y: 0 }, columns)).toBe(false);
		expect(validConfig({ ...base, x: 9 }, columns)).toBe(false);
		expect(validConfig({ ...base, aggregate: 'none' }, columns)).toBe(false);
		expect(validConfig({ ...base, type: 'scatter', x: 0 }, columns)).toBe(false);
		expect(validConfig({ ...base, series: 0 }, columns)).toBe(false);
	});

	it('moves to a fitting X and aggregate when the type changes', () => {
		const line = withType(base, 'line', columns);
		expect(line.aggregate).toBe('none');
		const scatter = withType(
			{ ...base, x: 2, type: 'line', aggregate: 'none' },
			'scatter',
			columns
		);
		expect(scatter.x).toBe(2);
		const back = withType(line, 'bar', columns);
		expect(back.aggregate).toBe('sum');
	});
});

describe('numeric', () => {
	it('reads numbers, bigints and decimals and flags the inexact ones', () => {
		expect(numeric(3, col('n', 'number'))).toEqual({ value: 3, exact: true, scaled: 3n });
		expect(numeric(1.5, col('n', 'number'))).toEqual({ value: 1.5, exact: true, scaled: null });
		expect(numeric(10n, col('n', 'number'))).toEqual({ value: 10, exact: true, scaled: 10n });
		expect(numeric(9007199254740993n, col('n', 'number'))).toMatchObject({ exact: false });
		expect(numeric(12345n, col('d', 'decimal', 2))).toEqual({
			value: 123.45,
			exact: true,
			scaled: 12345n
		});
		expect(numeric(12345678901234567890n, col('d', 'decimal', 2))).toMatchObject({
			exact: false
		});
	});

	it('treats NULL, NaN and infinity as missing', () => {
		expect(numeric(null, col('n', 'number'))).toBeNull();
		expect(numeric(undefined, col('n', 'number'))).toBeNull();
		expect(numeric(NaN, col('n', 'number'))).toBeNull();
		expect(numeric(Infinity, col('n', 'number'))).toBeNull();
	});
});

describe('prepare', () => {
	const columns = [col('day', 'date'), col('n', 'number'), col('who', 'string')];
	const line: ChartConfig = { type: 'line', x: 0, y: 1, series: -1, aggregate: 'none' };

	it('sorts a time series and drops rows with a NULL X or value, counting them', () => {
		const rows = [
			[2 * day, 5, 'a'],
			[0, 1, 'a'],
			[day, null, 'a'],
			[null, 9, 'a'],
			[3 * day, 7, 'a']
		];
		const data = prepare(columns, cells(rows), rows.length, line);
		expect(data.marks.map((mark) => mark.y)).toEqual([1, 5, 7]);
		expect(data.notes.skipped).toBe(2);
		expect(data.notes.partial).toBe(false);
		expect(data.xRole).toBe('time');
		expect(data.xMin).toBe(0);
		expect(data.xMax).toBe(3 * day);
	});

	it('groups a bar by its category and aggregates', () => {
		const cols = [col('city', 'string'), col('n', 'number')];
		const rows = [
			['rio', 2],
			['sp', 5],
			['rio', 3],
			['sp', 1],
			['sp', 6]
		];
		const sum = prepare(cols, cells(rows), rows.length, {
			type: 'bar',
			x: 0,
			y: 1,
			series: -1,
			aggregate: 'sum'
		});
		expect(sum.categories).toEqual(['rio', 'sp']);
		expect(sum.marks.map((mark) => [mark.x, mark.y])).toEqual([
			[0, 5],
			[1, 12]
		]);
		const avg = prepare(cols, cells(rows), rows.length, {
			type: 'bar',
			x: 0,
			y: 1,
			series: -1,
			aggregate: 'avg'
		});
		expect(avg.marks.map((mark) => mark.y)).toEqual([2.5, 4]);
		const count = prepare(cols, cells(rows), rows.length, {
			type: 'bar',
			x: 0,
			y: 1,
			series: -1,
			aggregate: 'count'
		});
		expect(count.marks.map((mark) => mark.y)).toEqual([2, 3]);
		expect(count.notes.aggregated).toBe(true);
	});

	it('splits into series and caps them, saying how many were left out', () => {
		const rows = Array.from({ length: 12 }, (_, i) => [i * day, i, `s${i}`]);
		const data = prepare(columns, cells(rows), rows.length, { ...line, series: 2 });
		expect(data.series).toHaveLength(MAX_SERIES);
		expect(data.notes.seriesCut).toBe(12 - MAX_SERIES);
		expect(data.marks).toHaveLength(MAX_SERIES);
	});

	it("does not count a cut series' rows as skipped", () => {
		const rows = Array.from({ length: 10 }, (_, i) => [i * day, i, `s${i}`]);
		const data = prepare(columns, cells(rows), rows.length, { ...line, series: 2 });
		expect(data.notes.skipped).toBe(0);
	});

	it('says when the chart reads only part of the result', () => {
		const data = prepare(columns, () => 1, CHART_ROW_LIMIT + 10, line);
		expect(data.notes.rowsRead).toBe(CHART_ROW_LIMIT);
		expect(data.notes.rowsTotal).toBe(CHART_ROW_LIMIT + 10);
		expect(data.notes.partial).toBe(true);
		const cut = prepare(columns, () => 1, 5, line, { truncated: true });
		expect(cut.notes.partial).toBe(true);
		expect(cut.notes.rowsRead).toBe(5);
	});

	it('samples a long series and reports it', () => {
		const n = MAX_MARKS * 3;
		const data = prepare(columns, (row, c) => (c === 0 ? row * 1000 : row), n, line);
		expect(data.marks).toHaveLength(MAX_MARKS);
		expect(data.notes.sampledFrom).toBe(n);
		expect(data.marks[0].x).toBe(0);
		expect(data.marks[data.marks.length - 1].x).toBe((n - 1) * 1000);
	});

	it('cuts a long category axis and reports it', () => {
		const cols = [col('k', 'string'), col('n', 'number')];
		const rows = Array.from({ length: MAX_CATEGORIES + 5 }, (_, i) => [`k${i}`, 1]);
		const data = prepare(cols, cells(rows), rows.length, {
			type: 'bar',
			x: 0,
			y: 1,
			series: -1,
			aggregate: 'sum'
		});
		expect(data.categories).toHaveLength(MAX_CATEGORIES);
		expect(data.notes.categoriesCut).toBe(5);
		expect(data.marks).toHaveLength(MAX_CATEGORIES);
	});

	it('flags large integers whose position is approximate and keeps their exact text', () => {
		const cols = [col('id', 'number'), col('n', 'number')];
		const rows = [[1n, 9007199254740993n]];
		const data = prepare(cols, cells(rows), 1, {
			type: 'scatter',
			x: 0,
			y: 1,
			series: -1,
			aggregate: 'none'
		});
		expect(data.notes.inexact).toBe(1);
		expect(data.marks[0].yText).toBe('9007199254740993');
	});

	it('keeps decimals exact in the text', () => {
		const cols = [col('city', 'string'), col('p', 'decimal', 2)];
		const rows = [['a', 12345n]];
		const data = prepare(cols, cells(rows), 1, {
			type: 'scatter',
			x: 0,
			y: 1,
			series: -1,
			aggregate: 'none'
		});
		expect(data.marks[0].y).toBe(123.45);
		expect(data.marks[0].yText).toBe('123.45');
	});
});

describe('exact values', () => {
	const bar = (aggregate: ChartConfig['aggregate']): ChartConfig => ({
		type: 'bar',
		x: 0,
		y: 1,
		series: -1,
		aggregate
	});

	it('keeps two large X values apart even though they draw at the same position', () => {
		const cols = [col('id', 'number'), col('n', 'number')];
		const rows = [
			[9007199254740992n, 1],
			[9007199254740993n, 2]
		];
		const data = prepare(cols, cells(rows), 2, bar('sum'));
		expect(data.categories).toEqual(['9007199254740992', '9007199254740993']);
		expect(data.marks.map((mark) => mark.y)).toEqual([1, 2]);
		expect(data.notes.inexact).toBe(2);
	});

	it('sums integers exactly and says when the sum cannot be placed exactly', () => {
		const cols = [col('k', 'string'), col('n', 'number')];
		const rows = [
			['a', 9007199254740991n],
			['a', 2n]
		];
		const data = prepare(cols, cells(rows), 2, bar('sum'));
		expect(data.marks[0].yText).toBe('9007199254740993');
		expect(data.notes.inexact).toBe(1);
	});

	it('sums decimals exactly', () => {
		const cols = [col('k', 'string'), col('p', 'decimal', 1)];
		const rows = [
			['a', 1n],
			['a', 2n]
		];
		const data = prepare(cols, cells(rows), 2, bar('sum'));
		expect(data.marks[0].yText).toBe('0.3');
		expect(data.marks[0].y).toBe(0.3);
		expect(data.notes.inexact).toBe(0);
	});

	it('takes the exact minimum and maximum', () => {
		const cols = [col('k', 'string'), col('n', 'number')];
		const rows = [
			['a', 9007199254740993n],
			['a', 5n]
		];
		expect(prepare(cols, cells(rows), 2, bar('max')).marks[0].yText).toBe('9007199254740993');
		expect(prepare(cols, cells(rows), 2, bar('min')).marks[0].yText).toBe('5');
	});

	it('counts every approximate axis of a row', () => {
		const cols = [col('id', 'number'), col('n', 'number')];
		const rows = [[9007199254740993n, 9007199254740993n]];
		const data = prepare(cols, cells(rows), 1, {
			type: 'scatter',
			x: 0,
			y: 1,
			series: -1,
			aggregate: 'none'
		});
		expect(data.notes.inexact).toBe(2);
	});

	it('samples a long line over a text axis too', () => {
		const cols = [col('k', 'string'), col('n', 'number')];
		const rows = Array.from({ length: MAX_MARKS + 500 }, (_, i) => ['same', i]);
		const data = prepare(cols, cells(rows), rows.length, {
			type: 'line',
			x: 0,
			y: 1,
			series: -1,
			aggregate: 'none'
		});
		expect(data.marks).toHaveLength(MAX_MARKS);
		expect(data.notes.sampledFrom).toBe(MAX_MARKS + 500);
	});

	it('does not count unloaded cells as empty ones', async () => {
		const { UNLOADED } = await import('#lib/results/format.js');
		const cols = [col('k', 'string'), col('n', 'number')];
		const data = prepare(cols, () => UNLOADED, 3, bar('sum'));
		expect(data.notes.skipped).toBe(0);
		expect(data.marks).toHaveLength(0);
	});
});

describe('config helpers', () => {
	const columns = [col('a', 'number'), col('b', 'number'), col('c', 'number')];

	it('clears a series that an axis takes', () => {
		const config: ChartConfig = { type: 'scatter', x: 0, y: 1, series: 2, aggregate: 'none' };
		expect(normalize(config)).toBe(config);
		expect(normalize({ ...config, x: 2 }).series).toBe(-1);
		expect(normalize({ ...config, y: 2 }).series).toBe(-1);
		expect(validConfig({ ...config, y: 2 }, columns)).toBe(false);
		expect(withType({ ...config, type: 'line' }, 'scatter', columns).series).toBe(2);
	});

	it('knows which types the columns can make', () => {
		const text = [col('k', 'string'), col('n', 'number')];
		expect(typeAvailable('bar', text)).toBe(true);
		expect(typeAvailable('line', text)).toBe(true);
		expect(typeAvailable('scatter', text)).toBe(false);
		expect(typeAvailable('bar', [col('k', 'string'), col('j', 'string')])).toBe(false);
	});
});

describe('axes', () => {
	it('terminates on a range too narrow for its magnitude', () => {
		const ticks = niceTicks(1700000000000, 1700000000001);
		expect(ticks.length).toBeGreaterThan(0);
		expect(ticks.length).toBeLessThan(120);
		const axis = axisFor(1700000000000, 1700000000001);
		expect(axis.domain[0]).toBeLessThanOrEqual(1700000000000);
		expect(axis.domain[1]).toBeGreaterThanOrEqual(1700000000001);
		const big = axisFor(1e17, 1e17 + 4);
		expect(big.ticks.length).toBeLessThan(120);
	});

	it('picks round ticks that cover the data', () => {
		expect(niceTicks(0, 100, 5)).toEqual([0, 20, 40, 60, 80, 100]);
		const axis = axisFor(3, 97);
		expect(axis.domain[0]).toBeLessThanOrEqual(3);
		expect(axis.domain[1]).toBeGreaterThanOrEqual(97);
	});

	it('keeps zero on bars and handles a flat series', () => {
		const axis = axisFor(5, 9, { includeZero: true });
		expect(axis.domain[0]).toBe(0);
		const flat = axisFor(4, 4);
		expect(flat.domain[1]).toBeGreaterThan(flat.domain[0]);
	});
});

describe('sampleEvenly', () => {
	it('keeps the first and last items', () => {
		const out = sampleEvenly(
			Array.from({ length: 100 }, (_, i) => i),
			10
		);
		expect(out).toHaveLength(10);
		expect(out[0]).toBe(0);
		expect(out[9]).toBe(99);
	});
});
