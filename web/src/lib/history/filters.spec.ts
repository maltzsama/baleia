import { describe, expect, it } from 'vitest';
import {
	activeFilterKeys,
	EMPTY_HISTORY_FILTERS,
	historyQuery,
	parseHistoryFilters,
	withoutAnyFilter,
	withoutFilters,
	type HistoryFilters
} from './filters';

const filters = (over: Partial<HistoryFilters> = {}): HistoryFilters => ({
	...EMPTY_HISTORY_FILTERS,
	...over
});

describe('history filters', () => {
	it('parses the filters from the URL', () => {
		const url = new URL(
			'http://localhost/history?status=failed&class=heavy&q=orders&from=2026-10-01T10%3A00&to=2026-10-02T10%3A00&user=me&engine=e1&catalog=c1&range=custom'
		);
		expect(parseHistoryFilters(url)).toEqual({
			status: 'failed',
			queueClass: 'heavy',
			q: 'orders',
			from: '2026-10-01T10:00',
			to: '2026-10-02T10:00',
			user: 'me',
			engine: 'e1',
			catalog: 'c1',
			range: 'custom'
		});
	});

	it('defaults every filter to empty', () => {
		expect(parseHistoryFilters(new URL('http://localhost/history'))).toEqual(EMPTY_HISTORY_FILTERS);
	});

	it('treats a time preset this build does not know as no preset', () => {
		expect(parseHistoryFilters(new URL('http://localhost/history?range=30d')).range).toBe('');
	});

	it('builds the API query from the filters and cursor', () => {
		const query = historyQuery(
			filters({
				status: 'failed',
				queueClass: 'heavy',
				q: 'orders',
				from: '2026-10-01T10:00',
				user: 'me',
				engine: 'e1',
				catalog: 'c1'
			}),
			'cursor-1'
		);
		expect(query.status).toBe('failed');
		expect(query.class).toBe('heavy');
		expect(query.q).toBe('orders');
		expect(query.user_id).toBe('me');
		expect(query.engine_id).toBe('e1');
		expect(query.catalog_id).toBe('c1');
		expect(query.from).toBe(new Date('2026-10-01T10:00').toISOString());
		expect(query.to).toBeUndefined();
		expect(query.cursor).toBe('cursor-1');
		expect(query.limit).toBe(50);
	});

	it('omits empty filters', () => {
		expect(historyQuery(EMPTY_HISTORY_FILTERS)).toEqual({ limit: 50 });
	});

	it.each([
		['1h', 60 * 60 * 1000],
		['24h', 24 * 60 * 60 * 1000],
		['7d', 7 * 24 * 60 * 60 * 1000]
	] as const)('turns the %s preset into a start relative to now', (range, ms) => {
		const now = new Date('2026-10-10T12:00:00Z');
		const query = historyQuery(filters({ range }), undefined, 50, now);
		expect(query.from).toBe(new Date(now.getTime() - ms).toISOString());
		expect(query.to).toBeUndefined();
	});

	it('lets a preset win over leftover custom bounds', () => {
		const now = new Date('2026-10-10T12:00:00Z');
		const query = historyQuery(
			filters({ range: '1h', from: '2026-01-01T00:00', to: '2026-01-02T00:00' }),
			undefined,
			50,
			now
		);
		expect(query.from).toBe('2026-10-10T11:00:00.000Z');
		expect(query.to).toBeUndefined();
	});

	it.each([
		'2026-02-30T10:00',
		'2026-04-31T10:00',
		'2026-10-01T25:00',
		'2026-13-01T10:00',
		'garbage'
	])('ignores %s as a bound, and does not list it as a filter', (value) => {
		const set = filters({ range: 'custom', from: value, to: value });
		const query = historyQuery(set);
		expect(query.from).toBeUndefined();
		expect(query.to).toBeUndefined();
		expect(activeFilterKeys(set)).toEqual([]);
	});

	it('accepts real dates, a leap day and seconds included', () => {
		expect(historyQuery(filters({ from: '2028-02-29T10:00' })).from).toBe(
			new Date(2028, 1, 29, 10, 0).toISOString()
		);
		expect(historyQuery(filters({ from: '2026-10-01T10:00:30' })).from).toBe(
			new Date(2026, 9, 1, 10, 0, 30).toISOString()
		);
		expect(activeFilterKeys(filters({ range: 'custom', from: '2028-02-29T10:00' }))).toEqual([
			'from'
		]);
	});

	it('keeps the custom bounds for the custom range', () => {
		const query = historyQuery(
			filters({ range: 'custom', from: '2026-10-01T10:00', to: '2026-10-02T10:00' })
		);
		expect(query.from).toBe(new Date('2026-10-01T10:00').toISOString());
		expect(query.to).toBe(new Date('2026-10-02T10:00').toISOString());
	});
});

describe('active history filters', () => {
	it('lists only what is set, in the order the bar shows it', () => {
		expect(activeFilterKeys(EMPTY_HISTORY_FILTERS)).toEqual([]);
		expect(
			activeFilterKeys(
				filters({
					q: 'x',
					catalog: 'c',
					engine: 'e',
					user: 'me',
					queueClass: 'heavy',
					status: 'failed'
				})
			)
		).toEqual(['status', 'queueClass', 'user', 'engine', 'catalog', 'q']);
	});

	it('counts a preset once and custom bounds one by one', () => {
		expect(activeFilterKeys(filters({ range: '24h', from: '2026-01-01T00:00' }))).toEqual([
			'range'
		]);
		expect(
			activeFilterKeys(
				filters({ range: 'custom', from: '2026-01-01T00:00', to: '2026-01-02T00:00' })
			)
		).toEqual(['from', 'to']);
		expect(activeFilterKeys(filters({ range: 'custom' }))).toEqual([]);
	});

	it('removes filters from the URL and leaves the rest alone', () => {
		const url = new URL(
			'http://localhost/history?ws=w1&execution=x1&status=failed&engine=e1&range=custom&from=2026-01-01T00%3A00&q=a'
		);
		expect(withoutFilters(url, ['status', 'range']).search).toBe(
			'?ws=w1&execution=x1&engine=e1&q=a'
		);
		const all = withoutAnyFilter(url);
		expect(all.search).toBe('?ws=w1&execution=x1');
	});
});
