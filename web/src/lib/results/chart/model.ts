// The data side of the quick chart (#1211): which columns suit which axis,
// what the chart starts as, and how the rows the grid already holds become
// marks. Nothing here reads the network: a chart is drawn from the rows the
// results store has, so changing it never runs the query again, and every
// limit it applies is reported next to the chart instead of hidden.
import { cellText, formatDecimal, UNLOADED, type ColumnMeta } from '#lib/results/format.js';
import { RESULT_PAGE_SIZE } from '#lib/results/store.svelte.js';

export type ChartType = 'bar' | 'line' | 'area' | 'scatter';
export const CHART_TYPES: readonly ChartType[] = ['bar', 'line', 'area', 'scatter'];

export type Aggregate = 'none' | 'sum' | 'avg' | 'count' | 'min' | 'max';
export const AGGREGATES: readonly Aggregate[] = ['none', 'sum', 'avg', 'count', 'min', 'max'];
/** A bar needs one value per category, so it never plots rows as they are. */
export const BAR_AGGREGATES: readonly Aggregate[] = ['sum', 'avg', 'count', 'min', 'max'];

/** What a column can be on an axis. */
export type Role = 'time' | 'number' | 'category' | 'unsupported';

/** The rows a chart reads: the first page the grid always holds. */
export const CHART_ROW_LIMIT = RESULT_PAGE_SIZE;
/** Marks drawn for a line, area or scatter; more are sampled down to this. */
export const MAX_MARKS = 2_000;
/** Categories drawn on a bar chart or a category axis. */
export const MAX_CATEGORIES = 40;
/** Series told apart; a ninth would need a color or shape that does not exist. */
export const MAX_SERIES = 8;

export type ChartConfig = {
	type: ChartType;
	/** Column index of the X axis. */
	x: number;
	/** Column index of the plotted value (a numeric column). */
	y: number;
	/** Column index that splits the data into series, -1 for one. */
	series: number;
	aggregate: Aggregate;
};

export function roleOf(column: ColumnMeta): Role {
	switch (column.kind) {
		case 'timestamp':
		case 'date':
			return 'time';
		case 'number':
		case 'decimal':
			return 'number';
		case 'string':
		case 'boolean':
		case 'other':
			return 'category';
		default:
			return 'unsupported';
	}
}

/** The roles the X axis takes for a chart type. */
export function xRolesFor(type: ChartType): Role[] {
	return type === 'scatter' ? ['time', 'number'] : ['time', 'number', 'category'];
}

export type Unsuitable = 'no_numeric' | 'no_axis' | 'no_rows';

/**
 * What the chart starts as, or why the result cannot be charted. A date or
 * time column on X makes a line, a text column a bar, a number against a number
 * a scatter; the user can change all of it.
 */
export function suggest(
	columns: readonly ColumnMeta[],
	rows: number
): { config: ChartConfig } | { unsuitable: Unsuitable } {
	if (rows === 0) return { unsuitable: 'no_rows' };
	const roles = columns.map(roleOf);
	const numeric = roles.flatMap((role, index) => (role === 'number' ? [index] : []));
	if (numeric.length === 0) return { unsuitable: 'no_numeric' };
	const time = roles.indexOf('time');
	const category = roles.indexOf('category');
	let x = -1;
	let type: ChartType = 'bar';
	if (time >= 0) {
		x = time;
		type = 'line';
	} else if (category >= 0) {
		x = category;
		type = 'bar';
	} else if (numeric.length >= 2) {
		x = numeric[0];
		type = 'scatter';
	}
	if (x < 0) return { unsuitable: 'no_axis' };
	const y = numeric.find((index) => index !== x) ?? -1;
	if (y < 0) return { unsuitable: 'no_axis' };
	return {
		config: { type, x, y, series: -1, aggregate: type === 'bar' ? 'sum' : 'none' }
	};
}

/** Whether a config still makes sense for these columns. */
export function validConfig(config: ChartConfig, columns: readonly ColumnMeta[]): boolean {
	const at = (index: number) =>
		index >= 0 && index < columns.length ? roleOf(columns[index]) : null;
	const xRole = at(config.x);
	if (!xRole || !xRolesFor(config.type).includes(xRole)) return false;
	if (at(config.y) !== 'number') return false;
	if (config.series !== -1) {
		const role = at(config.series);
		if (!role || role === 'unsupported') return false;
		if (config.series === config.x || config.series === config.y) return false;
	}
	return config.type === 'bar' ? config.aggregate !== 'none' : true;
}

/** A column that takes an axis stops being the series, so one column is never both. */
export function normalize(config: ChartConfig): ChartConfig {
	return config.series >= 0 && (config.series === config.x || config.series === config.y)
		? { ...config, series: -1 }
		: config;
}

/** Whether the columns can make this type of chart at all. */
export function typeAvailable(type: ChartType, columns: readonly ColumnMeta[]): boolean {
	const roles = columns.map(roleOf);
	return roles.some(
		(role, y) =>
			role === 'number' && roles.some((xRole, x) => x !== y && xRolesFor(type).includes(xRole))
	);
}

/** Moves a config to the closest valid one when the type changes. */
export function withType(
	config: ChartConfig,
	type: ChartType,
	columns: readonly ColumnMeta[]
): ChartConfig {
	let next: ChartConfig = { ...config, type };
	if (type === 'bar' && next.aggregate === 'none') next = { ...next, aggregate: 'sum' };
	if (type !== 'bar' && config.type === 'bar') next = { ...next, aggregate: 'none' };
	if (!xRolesFor(type).includes(roleOf(columns[next.x]))) {
		const x = columns.findIndex((column, index) => {
			return index !== next.y && xRolesFor(type).includes(roleOf(column));
		});
		if (x >= 0) next = { ...next, x };
	}
	return normalize(next);
}

export type Mark = {
	/** Position on X: epoch ms, the number, or the category's slot. */
	x: number;
	/** The X value's identity (its text), which a position cannot always tell apart. */
	xKey: string;
	y: number;
	xText: string;
	yText: string;
	series: number;
};

export type ChartNotes = {
	/** Rows the chart read, and the rows the result has under the current view. */
	rowsRead: number;
	rowsTotal: number;
	/** Fewer rows than the result has were read, or the result itself was cut. */
	partial: boolean;
	/** Rows left out because X, the value or the series was empty or not a number. */
	skipped: number;
	/** Values whose position is approximate: past 2^53, or decimals of over 15 digits. */
	inexact: number;
	/** Marks before they were sampled down, when they were. */
	sampledFrom: number | null;
	categoriesCut: number;
	seriesCut: number;
	aggregated: boolean;
};

export type ChartData = {
	xRole: Role;
	/** The X labels in slot order, for a category axis and for bars. */
	categories: string[];
	series: string[];
	marks: Mark[];
	notes: ChartNotes;
	xMin: number;
	xMax: number;
	yMin: number;
	yMax: number;
};

export type Cells = (row: number, column: number) => unknown;

/** Whether a number's text survives the trip through a double. */
function exactText(text: string): boolean {
	if (/^-?\d+$/.test(text)) return Number.isSafeInteger(Number(text));
	return text.replace(/[^0-9]/g, '').replace(/^0+/, '').length <= 15;
}

export type Numeric = {
	/** The position to draw at; a double, so large values are approximate. */
	value: number;
	/** The double is the cell's exact value. */
	exact: boolean;
	/** The cell as an exact integer (unscaled for a decimal), when it is one. */
	scaled: bigint | null;
};

/** A cell as a number, and whether that number is the cell's exact value. */
export function numeric(value: unknown, column: ColumnMeta): Numeric | null {
	if (value === null || value === undefined || value === UNLOADED) return null;
	if (column.kind === 'decimal') {
		// Arrow decimals arrive as unscaled integers; the scale is applied to the text.
		const raw = String(value);
		const text = formatDecimal(value, column.scale ?? 0);
		const n = Number(text);
		if (!Number.isFinite(n)) return null;
		return { value: n, exact: exactText(text), scaled: /^-?\d+$/.test(raw) ? BigInt(raw) : null };
	}
	if (typeof value === 'bigint') {
		const n = Number(value);
		if (!Number.isFinite(n)) return null;
		return {
			value: n,
			exact: Number.isSafeInteger(n) && exactText(value.toString()),
			scaled: value
		};
	}
	const n = Number(value);
	if (!Number.isFinite(n)) return null;
	return { value: n, exact: true, scaled: Number.isSafeInteger(n) ? BigInt(n) : null };
}

type Group = {
	x: number;
	xKey: string;
	xText: string;
	xExact: boolean;
	series: number;
	count: number;
	sum: number;
	min: number;
	max: number;
	/** Exact sum, min and max while every value so far was an exact integer. */
	big: { sum: bigint; min: bigint; max: bigint } | null;
	inputsExact: boolean;
};

/** The aggregate of a group: its plotted value, its exact text and whether it is approximate. */
function aggregateOf(
	aggregate: Aggregate,
	group: Group,
	scale: number
): { y: number; text: string; exact: boolean } {
	if (aggregate === 'count') return { y: group.count, text: String(group.count), exact: true };
	const big = group.big;
	const fromBig = (value: bigint) => {
		const text = formatDecimal(value.toString(), scale);
		return { y: Number(text), text, exact: exactText(text) };
	};
	if (aggregate === 'avg') {
		const total = big ? Number(formatDecimal(big.sum.toString(), scale)) : group.sum;
		const y = total / group.count;
		return { y, text: formatNumber(y), exact: group.inputsExact };
	}
	if (big) {
		return fromBig(aggregate === 'sum' ? big.sum : aggregate === 'min' ? big.min : big.max);
	}
	const y = aggregate === 'sum' ? group.sum : aggregate === 'min' ? group.min : group.max;
	return { y, text: formatNumber(y), exact: group.inputsExact };
}

/**
 * The marks of a chart from the rows the grid holds. `rowCount` is the result's
 * row count under the current view; only its first `CHART_ROW_LIMIT` rows are
 * read, and the notes say so. The rows must be loaded: the caller shows a
 * loading state until the first page is in.
 */
export function prepare(
	columns: readonly ColumnMeta[],
	cell: Cells,
	rowCount: number,
	config: ChartConfig,
	options: { truncated?: boolean } = {}
): ChartData {
	const xColumn = columns[config.x];
	const yColumn = columns[config.y];
	const seriesColumn = config.series >= 0 ? columns[config.series] : null;
	const xRole = roleOf(xColumn);
	const yScale = yColumn.kind === 'decimal' ? (yColumn.scale ?? 0) : 0;
	const read = Math.min(rowCount, CHART_ROW_LIMIT);
	const notes: ChartNotes = {
		rowsRead: read,
		rowsTotal: rowCount,
		partial: rowCount > read || Boolean(options.truncated),
		skipped: 0,
		inexact: 0,
		sampledFrom: null,
		categoriesCut: 0,
		seriesCut: 0,
		aggregated: config.aggregate !== 'none'
	};

	const seriesNames: string[] = [];
	const seriesSlot = new Map<string, number>();
	const categorySlot = new Map<string, number>();
	let categoryCount = 0;
	const cutSeries = new Set<string>();
	const seriesOf = (row: number): number | null => {
		if (!seriesColumn) return 0;
		const value = cell(row, config.series);
		if (value === null || value === undefined || value === UNLOADED) return null;
		const name = cellText(value, seriesColumn);
		let slot = seriesSlot.get(name);
		if (slot === undefined) {
			if (seriesNames.length >= MAX_SERIES) {
				cutSeries.add(name);
				notes.seriesCut = cutSeries.size;
				return -1;
			}
			slot = seriesNames.length;
			seriesNames.push(name);
			seriesSlot.set(name, slot);
		}
		return slot;
	};

	type Point = {
		x: number;
		xKey: string;
		xText: string;
		xExact: boolean;
		y: number;
		yText: string;
		yNumber: Numeric;
		series: number;
	};
	const points: Point[] = [];
	for (let row = 0; row < read; row++) {
		const xValue = cell(row, config.x);
		const yValue = cell(row, config.y);
		// An unloaded cell is not an empty one; the caller waits for the page.
		if (xValue === UNLOADED || yValue === UNLOADED) continue;
		const y = numeric(yValue, yColumn);
		let x: number | null = null;
		let xText = '';
		let xExact = true;
		if (xValue !== null && xValue !== undefined) {
			// The text is the X value's identity: two values that draw at the same
			// position (a double cannot tell 2^53 from 2^53 + 1) stay two values.
			xText = cellText(xValue, xColumn);
			if (xRole === 'category') {
				let slot = categorySlot.get(xText);
				if (slot === undefined) {
					slot = categoryCount++;
					categorySlot.set(xText, slot);
				}
				x = slot;
			} else {
				const parsed = numeric(xValue, xColumn);
				if (parsed) {
					x = parsed.value;
					xExact = parsed.exact;
				}
			}
		}
		const series = seriesOf(row);
		if (x === null || !y || series === null || series < 0) {
			if (series !== -1) notes.skipped++;
			continue;
		}
		points.push({
			x,
			xKey: xText,
			xText,
			xExact,
			y: y.value,
			yText: cellText(yValue, yColumn),
			yNumber: y,
			series
		});
	}

	let marks: Mark[];
	let categories: string[] = [];
	const wantsSlots = xRole === 'category';
	if (config.aggregate === 'none') {
		marks = points.map((p) => {
			if (!p.yNumber.exact) notes.inexact++;
			if (!p.xExact) notes.inexact++;
			return { x: p.x, xKey: p.xKey, xText: p.xText, y: p.y, yText: p.yText, series: p.series };
		});
		if (!wantsSlots) marks.sort((a, b) => a.x - b.x);
	} else {
		// Sums, minimums and maximums of integers and decimals are exact (bigint);
		// only the position is a double. A float column falls back to doubles.
		const groups = new Map<string, Group>();
		for (const p of points) {
			const key = `${p.series}\u0000${p.xKey}`;
			let group = groups.get(key);
			if (!group) {
				group = {
					x: p.x,
					xKey: p.xKey,
					xText: p.xText,
					xExact: p.xExact,
					series: p.series,
					count: 0,
					sum: 0,
					min: Infinity,
					max: -Infinity,
					big: { sum: 0n, min: 0n, max: 0n },
					inputsExact: true
				};
				groups.set(key, group);
			}
			const scaled = p.yNumber.scaled;
			if (group.big && scaled !== null) {
				group.big =
					group.count === 0
						? { sum: scaled, min: scaled, max: scaled }
						: {
								sum: group.big.sum + scaled,
								min: scaled < group.big.min ? scaled : group.big.min,
								max: scaled > group.big.max ? scaled : group.big.max
							};
			} else {
				group.big = null;
			}
			group.count++;
			group.sum += p.y;
			group.min = Math.min(group.min, p.y);
			group.max = Math.max(group.max, p.y);
			if (!p.yNumber.exact) group.inputsExact = false;
		}
		marks = [...groups.values()].map((g) => {
			const result = aggregateOf(config.aggregate, g, yScale);
			if (!result.exact) notes.inexact++;
			if (!g.xExact) notes.inexact++;
			return {
				x: g.x,
				xKey: g.xKey,
				xText: g.xText,
				y: result.y,
				yText: result.text,
				series: g.series
			};
		});
		if (!wantsSlots) marks.sort((a, b) => a.x - b.x);
	}

	// A category axis (and a bar chart's slots) are the distinct X values in the
	// order the rows first showed them, or ascending for numbers and times.
	if (wantsSlots || config.type === 'bar') {
		const distinct = new Map<string, { x: number; text: string }>();
		for (const mark of marks) {
			if (!distinct.has(mark.xKey)) distinct.set(mark.xKey, { x: mark.x, text: mark.xText });
		}
		const ordered = [...distinct.entries()];
		if (!wantsSlots) ordered.sort((a, b) => a[1].x - b[1].x);
		const kept = ordered.slice(0, MAX_CATEGORIES);
		notes.categoriesCut = ordered.length - kept.length;
		const slot = new Map<string, number>(kept.map(([key], index) => [key, index]));
		categories = kept.map(([, entry]) => entry.text);
		marks = marks.flatMap((mark) => {
			const at = slot.get(mark.xKey);
			return at === undefined ? [] : [{ ...mark, x: at }];
		});
	}
	// Lines, areas and scatters are bounded by their points whatever the X axis is.
	if (config.type !== 'bar' && marks.length > MAX_MARKS) {
		notes.sampledFrom = marks.length;
		marks = sampleEvenly(marks, MAX_MARKS);
	}

	let xMin = Infinity;
	let xMax = -Infinity;
	let yMin = Infinity;
	let yMax = -Infinity;
	for (const mark of marks) {
		xMin = Math.min(xMin, mark.x);
		xMax = Math.max(xMax, mark.x);
		yMin = Math.min(yMin, mark.y);
		yMax = Math.max(yMax, mark.y);
	}
	return {
		xRole,
		categories,
		series: seriesColumn ? seriesNames : [yColumn.name],
		marks,
		notes,
		xMin,
		xMax,
		yMin,
		yMax
	};
}

/** Keeps `limit` marks spread over the whole range, first and last included. */
export function sampleEvenly<T>(items: readonly T[], limit: number): T[] {
	if (items.length <= limit) return [...items];
	if (limit < 2) return items.slice(0, limit);
	const out: T[] = [];
	const step = (items.length - 1) / (limit - 1);
	let last = -1;
	for (let i = 0; i < limit; i++) {
		const index = Math.round(i * step);
		if (index !== last) out.push(items[index]);
		last = index;
	}
	return out;
}

function formatNumber(value: number): string {
	return Number.isInteger(value) ? String(value) : String(Number(value.toPrecision(12)));
}

/** Decimals that keep a tick at the precision of its step, and no more. */
function snap(value: number, step: number): number {
	const decimals = Math.min(15, Math.max(0, 2 - Math.floor(Math.log10(step))));
	return Number(value.toFixed(decimals));
}

/** The tick step for a range: 1, 2 or 5 times a power of ten. */
function niceStep(span: number, count: number): number {
	const rough = span / Math.max(1, count);
	const magnitude = 10 ** Math.floor(Math.log10(rough));
	const residual = rough / magnitude;
	return (residual >= 7.5 ? 10 : residual >= 3.5 ? 5 : residual >= 1.5 ? 2 : 1) * magnitude;
}

/** Round tick values covering [min, max], about `count` of them. */
export function niceTicks(min: number, max: number, count = 5): number[] {
	if (!Number.isFinite(min) || !Number.isFinite(max) || max < min) return [];
	if (min === max) {
		const pad = min === 0 ? 1 : Math.abs(min) * 0.1;
		min -= pad;
		max += pad;
	}
	const step = niceStep(max - min, count);
	// A range too narrow for doubles at this magnitude has no usable step.
	if (!(step > 0) || !Number.isFinite(step) || min + step === min) return [min, max];
	const first = Math.ceil(min / step);
	const last = Math.floor(max / step + 1e-9);
	const ticks: number[] = [];
	for (let i = first; i <= last && ticks.length <= 100; i++) ticks.push(snap(i * step, step));
	return ticks;
}

/** The ticks of an axis and the domain they span, which always holds [min, max]. */
export function axisFor(
	min: number,
	max: number,
	options: { includeZero?: boolean; count?: number } = {}
): { domain: [number, number]; ticks: number[] } {
	if (options.includeZero) {
		min = Math.min(min, 0);
		max = Math.max(max, 0);
	}
	const ticks = niceTicks(min, max, options.count ?? 5);
	if (ticks.length < 2) return { domain: [min, max === min ? min + 1 : max], ticks };
	const step = ticks[1] - ticks[0];
	if (!(step > 0)) return { domain: [min, max === min ? min + 1 : max], ticks };
	const lo = ticks[0] > min ? snap(ticks[0] - step, step) : ticks[0];
	const hi =
		ticks[ticks.length - 1] < max
			? snap(ticks[ticks.length - 1] + step, step)
			: ticks[ticks.length - 1];
	const all = ticks.slice();
	if (lo < all[0]) all.unshift(lo);
	if (hi > all[all.length - 1]) all.push(hi);
	return { domain: [all[0], all[all.length - 1]], ticks: all };
}

/** A tick on a time axis: the date, with the time when the span is short. */
export function formatTimeTick(ms: number, span: number): string {
	const date = new Date(ms);
	if (Number.isNaN(date.getTime())) return String(ms);
	const iso = date.toISOString();
	return span > 2 * 86_400_000 ? iso.slice(0, 10) : `${iso.slice(0, 10)} ${iso.slice(11, 16)}`;
}

/** A compact tick label for a number: 1.2K, 3M, 0.05. */
export function formatNumberTick(value: number): string {
	const abs = Math.abs(value);
	if (abs !== 0 && (abs >= 1e6 || abs < 1e-3)) {
		return new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 2 }).format(
			value
		);
	}
	return new Intl.NumberFormat('en', { maximumFractionDigits: 4 }).format(value);
}
