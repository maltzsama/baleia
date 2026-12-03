import { describe, expect, it } from 'vitest';
import { clusterTimeline, memorySeries, workerSeries } from './clusterSeries';
import type { ClusterPoint } from './client';

function point(minute: number, overrides: Partial<ClusterPoint> = {}): ClusterPoint {
	return {
		captured_at: `2026-10-28T12:0${minute}:00Z`,
		active_workers: 3,
		running_queries: 0,
		queued_queries: 0,
		blocked_queries: 0,
		total_memory_bytes: 100,
		free_memory_bytes: 40,
		...overrides
	};
}

describe('cluster series', () => {
	it('computes used memory as the share of the total that is not free', () => {
		const series = memorySeries([point(0), point(1, { free_memory_bytes: 0 })], 'Memory');
		expect(series.points.map((p) => p.v)).toEqual([60, 100]);
	});

	it('leaves a gap where memory was not reported, never a zero', () => {
		const series = memorySeries(
			[
				point(0),
				point(1, { total_memory_bytes: null, free_memory_bytes: null }),
				point(2, { free_memory_bytes: undefined }),
				point(3, { total_memory_bytes: 0 })
			],
			'Memory'
		);
		expect(series.points).toEqual([{ t: '2026-10-28T12:00:00Z', v: 60 }]);
	});

	it('keeps every snapshot instant for the shared time axis', () => {
		const points = [point(0), point(1, { total_memory_bytes: null }), point(2)];
		expect(clusterTimeline(points)).toHaveLength(3);
		expect(workerSeries(points, 'Workers').points.map((p) => p.v)).toEqual([3, 3, 3]);
	});

	it('is empty without snapshots', () => {
		expect(memorySeries([], 'Memory').points).toEqual([]);
		expect(clusterTimeline([])).toEqual([]);
	});
});
