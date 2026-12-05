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
