// The data side of the quick chart (#1211): which columns suit which axis,
// what the chart starts as, and how the rows the grid already holds become
// marks. Nothing here reads the network: a chart is drawn from the rows the
// results store has, so changing it never runs the query again, and every
// limit it applies is reported next to the chart instead of hidden.
import { cellText, formatDecimal, UNLOADED, type ColumnMeta } from '$lib/results/format';
import { RESULT_PAGE_SIZE } from '$lib/results/store.svelte';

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
		if (!role || role === 'unsupported' || config.series === config.x) return false;
	}
	return config.type === 'bar' ? config.aggregate !== 'none' : true;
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
	return next;
}

export type Mark = {
	/** Position on X: epoch ms, the number, or the category's slot. */
	x: number;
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

/** A cell as a number, and whether that number is the cell's exact value. */
export function numeric(
	value: unknown,
	column: ColumnMeta
): { value: number; exact: boolean } | null {
	if (value === null || value === undefined || value === UNLOADED) return null;
	let n: number;
	let exact = true;
	if (column.kind === 'decimal') {
		// Arrow decimals arrive as unscaled integers; the scale is applied to the text.
		const text = formatDecimal(value, column.scale ?? 0);
		n = Number(text);
		exact = text.replace(/[^0-9]/g, '').replace(/^0+/, '').length <= 15;
	} else if (typeof value === 'bigint') {
		n = Number(value);
		exact = value >= BigInt(Number.MIN_SAFE_INTEGER) && value <= BigInt(Number.MAX_SAFE_INTEGER);
	} else {
		n = Number(value);
	}
	return Number.isFinite(n) ? { value: n, exact } : null;
}

type Group = { x: number; xText: string; series: number; values: number[]; sum: number };

/**
 * The marks of a chart from the rows the grid holds. `rowCount` is the result's
 * row count under the current view; only its first `CHART_ROW_LIMIT` rows are
 * read, and the notes say so.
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
	const categoryNames: string[] = [];
	const categorySlot = new Map<string, number>();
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

	type Point = { x: number; xText: string; y: number; yText: string; series: number };
	const points: Point[] = [];
	for (let row = 0; row < read; row++) {
		const xValue = cell(row, config.x);
		const yValue = cell(row, config.y);
		if (xValue === UNLOADED || yValue === UNLOADED) {
			notes.skipped++;
			continue;
		}
		const y = numeric(yValue, yColumn);
		let x: number | null = null;
		let xText = '';
		let xExact = true;
		if (xValue !== null && xValue !== undefined) {
			xText = cellText(xValue, xColumn);
			if (xRole === 'category') {
				let slot = categorySlot.get(xText);
				if (slot === undefined) {
					slot = categoryNames.length;
					categoryNames.push(xText);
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
		if (!y.exact || !xExact) notes.inexact++;
		points.push({ x, xText, y: y.value, yText: cellText(yValue, yColumn), series });
	}

	let marks: Mark[];
	let categories: string[] = [];
	const wantsSlots = xRole === 'category';
	if (config.aggregate === 'none') {
		marks = points.map((p) => ({ ...p }));
		if (!wantsSlots) marks.sort((a, b) => a.x - b.x);
	} else {
		const groups = new Map<string, Group>();
		for (const p of points) {
			const key = `${p.series}\u0000${p.x}`;
			let group = groups.get(key);
			if (!group) {
				group = { x: p.x, xText: p.xText, series: p.series, values: [], sum: 0 };
				groups.set(key, group);
			}
			group.values.push(p.y);
			group.sum += p.y;
		}
		marks = [...groups.values()].map((g) => {
			const y = aggregateOf(config.aggregate, g);
			return { x: g.x, xText: g.xText, y, yText: formatNumber(y), series: g.series };
		});
		if (!wantsSlots) marks.sort((a, b) => a.x - b.x);
	}

	// A category axis (and a bar chart's slots) are the distinct X values in the
	// order the rows first showed them, or ascending for numbers and times.
	if (wantsSlots || config.type === 'bar') {
		const distinct = new Map<number, string>();
		for (const mark of marks) if (!distinct.has(mark.x)) distinct.set(mark.x, mark.xText);
		const ordered = [...distinct.entries()];
		if (!wantsSlots) ordered.sort((a, b) => a[0] - b[0]);
		const kept = ordered.slice(0, MAX_CATEGORIES);
		notes.categoriesCut = ordered.length - kept.length;
		const slot = new Map<number, number>(kept.map(([x], index) => [x, index]));
		categories = kept.map(([, text]) => text);
		marks = marks.flatMap((mark) => {
			const at = slot.get(mark.x);
			return at === undefined ? [] : [{ ...mark, x: at }];
		});
	} else if (marks.length > MAX_MARKS) {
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

function aggregateOf(aggregate: Aggregate, group: Group): number {
	switch (aggregate) {
		case 'sum':
			return group.sum;
		case 'avg':
			return group.sum / group.values.length;
		case 'count':
			return group.values.length;
		case 'min':
			return Math.min(...group.values);
		default:
			return Math.max(...group.values);
	}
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

/** Round tick values covering [min, max], about `count` of them. */
export function niceTicks(min: number, max: number, count = 5): number[] {
	if (!Number.isFinite(min) || !Number.isFinite(max)) return [];
	if (min === max) {
		const pad = min === 0 ? 1 : Math.abs(min) * 0.1;
		min -= pad;
		max += pad;
	}
	const span = max - min;
	const rough = span / Math.max(1, count);
	const magnitude = 10 ** Math.floor(Math.log10(rough));
	const residual = rough / magnitude;
	const step = (residual >= 7.5 ? 10 : residual >= 3.5 ? 5 : residual >= 1.5 ? 2 : 1) * magnitude;
	const first = Math.ceil(min / step) * step;
	const ticks: number[] = [];
	for (let value = first; value <= max + step * 1e-9; value += step) {
		ticks.push(Number(value.toPrecision(12)));
		if (ticks.length > 100) break;
	}
	return ticks;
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
	let ticks = niceTicks(min, max, options.count ?? 5);
	if (ticks.length < 2) return { domain: [min, max === min ? min + 1 : max], ticks };
	const step = ticks[1] - ticks[0];
	const lo = ticks[0] > min ? ticks[0] - step : ticks[0];
	const hi =
		ticks[ticks.length - 1] < max ? ticks[ticks.length - 1] + step : ticks[ticks.length - 1];
	ticks = [];
	for (let value = lo; value <= hi + step * 1e-9; value += step) {
		ticks.push(Number(value.toPrecision(12)));
	}
	return { domain: [ticks[0], ticks[ticks.length - 1]], ticks };
}
