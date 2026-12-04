import { describe, expect, it } from 'vitest';
import {
	cpuFraction,
	highlightsByStage,
	highlightsOf,
	layout,
	moveTo,
	stageNumber,
	type PlanStage
} from './plan';

function stage(
	id: string,
	extra: Partial<PlanStage> = {},
	measured: PlanStage['measured'] = {}
): PlanStage {
	return {
		id,
		state: 'FINISHED',
		tasks: 1,
		operators: [],
		operators_truncated: false,
		parent_id: null,
		...extra,
		measured
	};
}

describe('stageNumber', () => {
	it('is the number after the last dot', () => {
		expect(stageNumber('20261204_101_00001_abcde.3')).toBe('3');
		expect(stageNumber('7')).toBe('7');
	});
});

describe('highlightsOf', () => {
	it('calls out the stage that used most of the CPU, with the numbers behind it', () => {
		const stages = [
			stage('q.0', {}, { cpu_ms: 500 }),
			stage('q.1', { parent_id: 'q.0' }, { cpu_ms: 9000 }),
			stage('q.2', { parent_id: 'q.0' }, { cpu_ms: 1000 })
		];
		const [h] = highlightsOf(stages);
		expect(h).toMatchObject({ kind: 'expensive', stage: 'q.1', cpuMs: 9000, totalCpuMs: 10500 });
		expect(highlightsOf(stages)).toHaveLength(1);
	});

	it('does not call a stage expensive against a total that is missing the stages cut', () => {
		const stages = [
			stage('q.0', {}, { cpu_ms: 500 }),
			stage('q.1', { parent_id: 'q.0' }, { cpu_ms: 9000 }),
			stage('q.2', { parent_id: 'q.0', tasks: 4 }, { cpu_ms: 9000, task_cpu_ms_max: 7000 })
		];
		expect(highlightsOf(stages).map((h) => h.kind)).toContain('expensive');
		// What depends on one stage alone still shows.
		expect(highlightsOf(stages, true).map((h) => h.kind)).toEqual(['skew']);
	});

	it('does not call a stage expensive against a total with a stage the engine did not report', () => {
		const stages = [
			stage('q.0', {}, { cpu_ms: 1500 }),
			stage('q.1', { parent_id: 'q.0' }, { cpu_ms: null })
		];
		expect(highlightsOf(stages)).toEqual([]);
	});

	it('does not call a short or lone stage expensive', () => {
		expect(highlightsOf([stage('q.0', {}, { cpu_ms: 50_000 })])).toEqual([]);
		expect(
			highlightsOf([
				stage('q.0', {}, { cpu_ms: 90 }),
				stage('q.1', { parent_id: 'q.0' }, { cpu_ms: 10 })
			])
		).toEqual([]);
	});

	it('finds skew from the busiest task against the average one', () => {
		const skewed = stage(
			'q.1',
			{ tasks: 4 },
			{ cpu_ms: 9000, task_cpu_ms_min: 500, task_cpu_ms_max: 7000 }
		);
		const [h] = highlightsOf([skewed]);
		expect(h).toMatchObject({ kind: 'skew', stage: 'q.1', maxMs: 7000, averageMs: 2250, tasks: 4 });
		const even = stage(
			'q.2',
			{ tasks: 3 },
			{ cpu_ms: 9000, task_cpu_ms_min: 2800, task_cpu_ms_max: 3200 }
		);
		expect(highlightsOf([even])).toEqual([]);
		const single = stage('q.3', { tasks: 1 }, { cpu_ms: 9000, task_cpu_ms_max: 9000 });
		expect(highlightsOf([single])).toEqual([]);
	});

	it('finds spill, with the peak memory next to it', () => {
		const [h] = highlightsOf([stage('q.1', {}, { spilled_bytes: 2048, peak_memory_bytes: 4096 })]);
		expect(h).toEqual({ kind: 'spill', stage: 'q.1', spilledBytes: 2048, peakMemoryBytes: 4096 });
	});

	it('does not flag what the engine did not report', () => {
		expect(
			highlightsOf([
				stage('q.0', { tasks: 4 }, {}),
				stage('q.1', { parent_id: 'q.0' }, { spilled_bytes: null })
			])
		).toEqual([]);
		expect(highlightsOf([stage('q.0', {}, { spilled_bytes: 0 })])).toEqual([]);
	});

	it('groups the kinds by stage', () => {
		const map = highlightsByStage([
			{ kind: 'skew', stage: 'a', maxMs: 1, averageMs: 1, ratio: 3, tasks: 2 },
			{ kind: 'spill', stage: 'a', spilledBytes: 1, peakMemoryBytes: null }
		]);
		expect(map.get('a')).toEqual(['skew', 'spill']);
	});
});

describe('layout and keyboard order', () => {
	const stages = [
		stage('q.0'),
		stage('q.1', { parent_id: 'q.0' }),
		stage('q.3', { parent_id: 'q.1' }),
		stage('q.2', { parent_id: 'q.0' })
	];
	const placed = layout(stages);

	it('gives the output stage depth 0 and each feeder one more', () => {
		expect(placed.map((p) => p.depth)).toEqual([0, 1, 2, 1]);
		expect(placed.map((p) => p.row)).toEqual([0, 1, 2, 3]);
	});

	it('moves with the arrow keys, Home and End, and stays where there is nowhere to go', () => {
		expect(moveTo(placed, 0, 'ArrowDown')).toBe(1);
		expect(moveTo(placed, 3, 'ArrowDown')).toBe(3);
		expect(moveTo(placed, 0, 'ArrowUp')).toBe(0);
		expect(moveTo(placed, 2, 'ArrowLeft')).toBe(1);
		expect(moveTo(placed, 0, 'ArrowLeft')).toBe(0);
		expect(moveTo(placed, 0, 'ArrowRight')).toBe(1);
		expect(moveTo(placed, 2, 'ArrowRight')).toBe(2);
		expect(moveTo(placed, 1, 'End')).toBe(3);
		expect(moveTo(placed, 3, 'Home')).toBe(0);
		expect(moveTo(placed, 1, 'x')).toBe(1);
	});
});

describe('cpuFraction', () => {
	it('is the share of the heaviest stage, and 0 when unknown', () => {
		const stages = [
			stage('a', {}, { cpu_ms: 100 }),
			stage('b', {}, { cpu_ms: 400 }),
			stage('c', {}, {})
		];
		expect(cpuFraction(stages[0], stages)).toBe(0.25);
		expect(cpuFraction(stages[1], stages)).toBe(1);
		expect(cpuFraction(stages[2], stages)).toBe(0);
	});
});
