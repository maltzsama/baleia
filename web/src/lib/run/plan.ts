// What a statement's stages show (#1212): the tree's layout, the keyboard order
// and the highlights with the measurements behind them. Everything here reads
// measured values only; the API never mixes estimates in (`basis: measured`).
import type { components } from '#lib/api/schema.js';

export type StatementPlan = components['schemas']['StatementPlan'];
export type PlanStage = components['schemas']['PlanStage'];
export type PlanOperator = components['schemas']['PlanOperator'];

/**
 * A stage that used at least this share of all the CPU time is called out, if it
 * used a second or more: a stage that is most of nothing is not a bottleneck.
 */
export const EXPENSIVE_SHARE = 0.4;
export const EXPENSIVE_MIN_CPU_MS = 1000;
/** The busiest task used this many times the average task's CPU, and a second or more. */
export const SKEW_RATIO = 3;
export const SKEW_MIN_CPU_MS = 1000;

/** The number after the last dot of a Trino stage id ("20261204_q.3" is stage 3). */
export function stageNumber(id: string): string {
	const dot = id.lastIndexOf('.');
	return dot === -1 ? id : id.slice(dot + 1);
}

export type Highlight =
	| { kind: 'expensive'; stage: string; cpuMs: number; totalCpuMs: number; share: number }
	| { kind: 'skew'; stage: string; maxMs: number; averageMs: number; ratio: number; tasks: number }
	| { kind: 'spill'; stage: string; spilledBytes: number; peakMemoryBytes: number | null };

/** The kinds a stage is called out for, so the graph can mark it without color. */
export function highlightsByStage(highlights: Highlight[]): Map<string, Highlight['kind'][]> {
	const out = new Map<string, Highlight['kind'][]>();
	for (const h of highlights) out.set(h.stage, [...(out.get(h.stage) ?? []), h.kind]);
	return out;
}

/**
 * The expensive stages, the skewed ones and the ones that spilled, in the order
 * of the tree. Each carries the numbers that make it so; none is a guess: a
 * stage with a value the engine did not report is not flagged for it.
 */
export function highlightsOf(stages: PlanStage[], truncated = false): Highlight[] {
	const out: Highlight[] = [];
	const total = stages.reduce((sum, s) => sum + (s.measured.cpu_ms ?? 0), 0);
	// A share is only honest against a total that has every stage in it: one the
	// engine reported no CPU for would count as zero and inflate the others.
	const complete = !truncated && stages.every((s) => s.measured.cpu_ms != null);
	for (const s of stages) {
		const cpu = s.measured.cpu_ms;
		// Skew and spill depend on one stage and stay correct without the total.
		if (complete && stages.length > 1 && cpu != null && total > 0) {
			const share = cpu / total;
			if (share >= EXPENSIVE_SHARE && cpu >= EXPENSIVE_MIN_CPU_MS) {
				out.push({ kind: 'expensive', stage: s.id, cpuMs: cpu, totalCpuMs: total, share });
			}
		}
		const max = s.measured.task_cpu_ms_max;
		if (cpu != null && max != null && s.tasks >= 2) {
			const average = cpu / s.tasks;
			if (average > 0 && max >= SKEW_MIN_CPU_MS && max / average >= SKEW_RATIO) {
				out.push({
					kind: 'skew',
					stage: s.id,
					maxMs: max,
					averageMs: average,
					ratio: max / average,
					tasks: s.tasks
				});
			}
		}
		const spilled = s.measured.spilled_bytes;
		if (spilled != null && spilled > 0) {
			out.push({
				kind: 'spill',
				stage: s.id,
				spilledBytes: spilled,
				peakMemoryBytes: s.measured.peak_memory_bytes ?? null
			});
		}
	}
	return out;
}

export type Placed = { stage: PlanStage; depth: number; row: number };

/**
 * Each stage's depth (the output stage is 0) and row, in the order the API
 * returns them: parents first, so a row's parent is always above it.
 */
export function layout(stages: PlanStage[]): Placed[] {
	const depth = new Map<string, number>();
	return stages.map((stage, row) => {
		const parent = stage.parent_id ? depth.get(stage.parent_id) : undefined;
		const d = parent === undefined ? 0 : parent + 1;
		depth.set(stage.id, d);
		return { stage, depth: d, row };
	});
}

/** The stage a key moves to from `index`, or the same one. */
export function moveTo(placed: Placed[], index: number, key: string): number {
	const current = placed[index];
	if (!current) return index;
	switch (key) {
		case 'ArrowDown':
			return Math.min(placed.length - 1, index + 1);
		case 'ArrowUp':
			return Math.max(0, index - 1);
		case 'Home':
			return 0;
		case 'End':
			return placed.length - 1;
		case 'ArrowLeft': {
			const parent = current.stage.parent_id;
			const at = parent ? placed.findIndex((p) => p.stage.id === parent) : -1;
			return at === -1 ? index : at;
		}
		case 'ArrowRight': {
			const child = placed.findIndex((p) => p.stage.parent_id === current.stage.id);
			return child === -1 ? index : child;
		}
		default:
			return index;
	}
}

/** 0..1: how much of the heaviest stage's CPU a stage used, for the bar and the fill. */
export function cpuFraction(stage: PlanStage, stages: PlanStage[]): number {
	const max = Math.max(0, ...stages.map((s) => s.measured.cpu_ms ?? 0));
	const cpu = stage.measured.cpu_ms;
	return max > 0 && cpu != null ? cpu / max : 0;
}
