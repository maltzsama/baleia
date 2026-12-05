// Shared shape and alignment for the Monitoring time-series chart (#820).
// Each series carries its own timestamps; the chart draws them on one axis,
// so the points are aligned to a single sorted timeline and downsampled to a
// bounded number of samples.

export type TimeSeriesPoint = { t: string; v: number };

export type TimeSeries = {
	key: string;
	label: string;
	points: TimeSeriesPoint[];
	color?: string;
};

/** The most points a chart draws per series; downsampling keeps the DOM small. */
export const MAX_CHART_POINTS = 200;

/**
 * The sorted union of every series' timestamps (and the `extra` instants),
 * evenly downsampled to MAX_CHART_POINTS while keeping the first and the last
 * sample. With `extra` instants the cap is soft: the edges of every gap stay.
 */
export function seriesTimeline(series: TimeSeries[], extra: string[] = []): number[] {
	const times = [
		...new Set([
			...series.flatMap((line) =>
				line.points.map((point) => Date.parse(point.t)).filter(Number.isFinite)
			),
			// Instants the chart spans although this series has no sample there, so
			// charts of one window share a time axis and a missing sample is a gap.
			...extra.map((t) => Date.parse(t)).filter(Number.isFinite)
		])
	].sort((a, b) => a - b);
	if (times.length <= MAX_CHART_POINTS) return times;
	const step = (times.length - 1) / (MAX_CHART_POINTS - 1);
	const keep = new Set(Array.from({ length: MAX_CHART_POINTS }, (_, i) => Math.round(i * step)));
	if (extra.length > 0) {
		// A series that lacks some of the shared instants must keep both sides of
		// every gap: dropping an instant without a sample would join the samples
		// around it, and dropping a lone sample would hide it.
		const has = series.map((line) => new Set(line.points.map((point) => Date.parse(point.t))));
		times.forEach((time, i) => {
			for (const present of has) {
				const here = present.has(time);
				const before = i > 0 ? present.has(times[i - 1]) : here;
				const after = i < times.length - 1 ? present.has(times[i + 1]) : here;
				if (here !== before || here !== after) keep.add(i);
			}
		});
	}
	return [...keep].sort((a, b) => a - b).map((i) => times[i]);
}

/** Each series' value at each timestamp; null where the series has no sample. */
export function alignSeries(series: TimeSeries[], times: number[]): (number | null)[][] {
	return series.map((line) => {
		const byTime = new Map(line.points.map((point) => [Date.parse(point.t), point.v] as const));
		return times.map((time) => byTime.get(time) ?? null);
	});
}
