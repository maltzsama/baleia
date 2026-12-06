// The cluster snapshots as chart series (#1266). Queries, memory and workers
// are drawn as separate charts over one window: each has its own value axis,
// and all of them span the same instants, so a time on one is the same place
// on the others.
import type { ClusterPoint } from './client';
import { memoryUsedPercent } from './health';
import type { TimeSeries } from './series';

/** Every instant a snapshot was captured, for the charts to share. */
export function clusterTimeline(points: ClusterPoint[]): string[] {
	return points.map((point) => point.captured_at);
}

/**
 * Used memory as a percentage of the engine's total. A snapshot that did not
 * report memory has no sample (a gap), never a zero.
 */
export function memorySeries(points: ClusterPoint[], label: string): TimeSeries {
	return {
		key: 'memory',
		label,
		points: points.flatMap((point) => {
			const v = memoryUsedPercent(point);
			return v === null ? [] : [{ t: point.captured_at, v }];
		})
	};
}

/** Active workers per snapshot. */
export function workerSeries(points: ClusterPoint[], label: string): TimeSeries {
	return {
		key: 'workers',
		label,
		points: points.map((point) => ({ t: point.captured_at, v: point.active_workers }))
	};
}

/** Input rows read per second; a sample without a rate is a gap, never a zero. */
export function rowsRateSeries(points: ClusterPoint[], label: string): TimeSeries {
	return rateSeries('rows', label, points, (point) => point.rows_per_second);
}

/** CPU seconds spent per second, which is the number of cores kept busy. */
export function cpuRateSeries(points: ClusterPoint[], label: string): TimeSeries {
	return rateSeries('cpu', label, points, (point) => point.cpu_seconds_per_second);
}

function rateSeries(
	key: string,
	label: string,
	points: ClusterPoint[],
	pick: (point: ClusterPoint) => number | null | undefined
): TimeSeries {
	return {
		key,
		label,
		points: points.flatMap((point) => {
			const v = pick(point);
			return v == null ? [] : [{ t: point.captured_at, v }];
		})
	};
}

/**
 * Whether a series says anything: it has a sample and not all of them are the
 * same. A flat line at zero (an idle cluster) is no chart, so the card shows
 * the figure alone.
 */
export function varies(series: TimeSeries): boolean {
	const values = series.points.map((point) => point.v);
	return values.length > 1 && values.some((v) => v !== values[0]);
}

/** Whether a window did no work: it has rate samples and every one is zero. */
export function idle(...series: TimeSeries[]): boolean {
	const values = series.flatMap((line) => line.points.map((point) => point.v));
	return values.length > 0 && values.every((v) => v === 0);
}
