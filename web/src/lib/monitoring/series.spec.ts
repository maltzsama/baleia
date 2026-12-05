import { describe, expect, it } from 'vitest';
import { MAX_CHART_POINTS, alignSeries, seriesTimeline, type TimeSeries } from './series';

const base = Date.parse('2026-10-28T12:00:00Z');

function points(values: number[], step = 60_000) {
	return values.map((v, i) => ({ t: new Date(base + i * step).toISOString(), v }));
}

describe('seriesTimeline', () => {
	it('merges the timestamps of every series, sorted', () => {
		const series: TimeSeries[] = [
			{ key: 'a', label: 'A', points: points([1, 2], 120_000) },
			{
				key: 'b',
				label: 'B',
				points: [{ t: new Date(base + 60_000).toISOString(), v: 9 }]
			}
		];
		expect(seriesTimeline(series)).toEqual([base, base + 60_000, base + 120_000]);
	});

	it('downsamples a long window to the cap, keeping the first and last sample', () => {
		const long = points(Array.from({ length: 500 }, (_, i) => i));
		const times = seriesTimeline([{ key: 'a', label: 'A', points: long }]);
		const first = long[0]!;
		const last = long[long.length - 1]!;
		expect(times).toHaveLength(MAX_CHART_POINTS);
		expect(times[0]).toBe(Date.parse(first.t));
		expect(times.at(-1)).toBe(Date.parse(last.t));
	});
});

describe('seriesTimeline with shared instants', () => {
	const all = points(Array.from({ length: 300 }, (_, i) => i));

	it('keeps both sides of a gap and a lone sample when the window is downsampled', () => {
		// Samples at 10 and 12 only: instant 11 has none and must stay between them.
		const sparse = [all[10]!, all[12]!];
		const times = seriesTimeline(
			[{ key: 'm', label: 'M', points: sparse }],
			all.map((point) => point.t)
		);
		const at = (index: number) => Date.parse(all[index]!.t);
		for (const index of [9, 10, 11, 12, 13]) expect(times).toContain(at(index));
		expect(times).toContain(at(0));
		expect(times).toContain(at(299));
		expect(times.length).toBeLessThan(300);
	});

	it('keeps a series whose only sample would fall between the evenly spaced ones', () => {
		const times = seriesTimeline(
			[{ key: 'm', label: 'M', points: [all[151]!] }],
			all.map((point) => point.t)
		);
		expect(times).toContain(Date.parse(all[151]!.t));
		const [values] = alignSeries([{ key: 'm', label: 'M', points: [all[151]!] }], times);
		expect(values!.filter((v) => v !== null)).toHaveLength(1);
	});
});

describe('alignSeries', () => {
	it('lines a series up with the timeline and leaves gaps as null', () => {
		const times = [base, base + 60_000, base + 120_000];
		const values = alignSeries(
			[
				{
					key: 'a',
					label: 'A',
					points: [
						{ t: new Date(base).toISOString(), v: 3 },
						{ t: new Date(base + 120_000).toISOString(), v: 7 }
					]
				}
			],
			times
		);
		expect(values).toEqual([[3, null, 7]]);
	});
});
