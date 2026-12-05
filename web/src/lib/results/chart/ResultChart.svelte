<script lang="ts">
	// A quick chart of a result (#1211). It draws the rows the grid already
	// holds, so no control here runs the query again, and everything it leaves
	// out (rows beyond the first page, sampled points, extra series) is said
	// above the chart. The drawing is plain SVG: nothing is fetched or bundled
	// until someone opens the Chart view.
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import type { ResultsStore } from '#lib/results/store.svelte.js';
	import { UNLOADED } from '#lib/results/format.js';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Button from '#lib/ui/Button.svelte';
	import {
		AGGREGATES,
		axisFor,
		BAR_AGGREGATES,
		CHART_TYPES,
		formatNumberTick,
		formatTimeTick,
		prepare,
		roleOf,
		suggest,
		validConfig,
		normalize,
		typeAvailable,
		withType,
		xRolesFor,
		type Aggregate,
		type ChartConfig,
		type ChartType,
		type Mark
	} from './model';

	let {
		store,
		truncated = false,
		onback
	}: {
		store: ResultsStore;
		/** The server cut the result at its row limit. */
		truncated?: boolean;
		/** Goes back to the table view. */
		onback?: () => void;
	} = $props();

	const columns = $derived(store.columns);
	const suggestion = $derived(suggest(columns, store.rowCount));

	// One config per set of columns: a new result starts from its own suggestion,
	// and the user's choices survive sorting and filtering, which keep the columns.
	const signature = $derived(columns.map((column) => `${column.name}:${column.type}`).join('|'));
	let chosen = $state<{ signature: string; config: ChartConfig } | null>(null);
	const config = $derived.by((): ChartConfig | null => {
		if (chosen && chosen.signature === signature && validConfig(chosen.config, columns)) {
			return chosen.config;
		}
		return 'config' in suggestion ? suggestion.config : null;
	});

	function update(next: Partial<ChartConfig>) {
		if (!config) return;
		chosen = { signature, config: normalize({ ...config, ...next }) };
	}

	function setType(type: ChartType) {
		if (!config) return;
		chosen = { signature, config: withType(config, type, columns) };
	}

	// The rows are read from the store's first page, which the grid may have
	// evicted or a new sort may be reloading: until it is in, the chart waits
	// rather than counting unloaded rows as empty ones.
	const ready = $derived(
		store.rowCount === 0 || (!store.viewLoading && store.cell(0, 0) !== UNLOADED)
	);
	$effect(() => {
		if (!ready && !store.loading && !store.viewLoading && !store.pageError) {
			void store.ensurePage(0).catch(() => {});
		}
	});

	const data = $derived(
		config && ready
			? prepare(columns, (row, column) => store.cell(row, column), store.rowCount, config, {
					truncated
				})
			: null
	);

	// --- controls ------------------------------------------------------------------
	const typeLabels: Record<ChartType, () => string> = {
		bar: () => m.chart_type_bar(),
		line: () => m.chart_type_line(),
		area: () => m.chart_type_area(),
		scatter: () => m.chart_type_scatter()
	};
	const aggregateLabels: Record<Aggregate, () => string> = {
		none: () => m.chart_agg_none(),
		sum: () => m.chart_agg_sum(),
		avg: () => m.chart_agg_avg(),
		count: () => m.chart_agg_count(),
		min: () => m.chart_agg_min(),
		max: () => m.chart_agg_max()
	};

	// A type the columns cannot make is not offered, and the line under the
	// controls says so, instead of picking it and falling back to another one.
	const availableTypes = $derived(CHART_TYPES.filter((type) => typeAvailable(type, columns)));
	const typeOptions = $derived(
		availableTypes.map((type) => ({ value: type, label: typeLabels[type]() }))
	);
	const typesHidden = $derived(availableTypes.length < CHART_TYPES.length);
	const xOptions = $derived(
		config
			? columns.flatMap((column, index) =>
					xRolesFor(config.type).includes(roleOf(column)) && index !== config.y
						? [{ value: String(index), label: column.name }]
						: []
				)
			: []
	);
	const yOptions = $derived(
		columns.flatMap((column, index) =>
			roleOf(column) === 'number' && index !== config?.x
				? [{ value: String(index), label: column.name }]
				: []
		)
	);
	const seriesOptions = $derived([
		{ value: '-1', label: m.chart_series_none() },
		...columns.flatMap((column, index) =>
			roleOf(column) !== 'unsupported' && index !== config?.x && index !== config?.y
				? [{ value: String(index), label: column.name }]
				: []
		)
	]);
	const aggregateOptions = $derived(
		(config?.type === 'bar' ? BAR_AGGREGATES : AGGREGATES).map((aggregate) => ({
			value: aggregate,
			label: aggregateLabels[aggregate]()
		}))
	);

	// --- geometry ------------------------------------------------------------------
	const W = 760;
	const H = 340;
	const pad = { left: 64, right: 16, top: 12, bottom: 56 };
	const plotW = W - pad.left - pad.right;
	const plotH = H - pad.top - pad.bottom;

	const COLORS = [
		'#0072B2',
		'#D55E00',
		'#009E73',
		'#CC79A7',
		'#E69F00',
		'#56B4E9',
		'#8C8C8C',
		'#B2182B'
	];
	const DASHES = ['', '7 3', '2 3', '8 3 2 3', '4 2', '1 3', '10 3', '3 3 1 3'];
	const SHAPES = [
		'circle',
		'square',
		'triangle',
		'diamond',
		'cross',
		'plus',
		'down',
		'star'
	] as const;
	type Shape = (typeof SHAPES)[number];

	function markerPath(shape: Shape, cx: number, cy: number, r: number): string {
		switch (shape) {
			case 'circle':
				return `M${cx - r},${cy}a${r},${r} 0 1,0 ${2 * r},0a${r},${r} 0 1,0 ${-2 * r},0`;
			case 'square':
				return `M${cx - r},${cy - r}h${2 * r}v${2 * r}h${-2 * r}z`;
			case 'triangle':
				return `M${cx},${cy - r}L${cx + r},${cy + r}L${cx - r},${cy + r}z`;
			case 'down':
				return `M${cx},${cy + r}L${cx + r},${cy - r}L${cx - r},${cy - r}z`;
			case 'diamond':
				return `M${cx},${cy - r}L${cx + r},${cy}L${cx},${cy + r}L${cx - r},${cy}z`;
			case 'cross':
				return `M${cx - r},${cy - r}L${cx + r},${cy + r}M${cx + r},${cy - r}L${cx - r},${cy + r}`;
			case 'plus':
				return `M${cx - r},${cy}h${2 * r}M${cx},${cy - r}v${2 * r}`;
			default:
				return `M${cx},${cy - r}L${cx + r * 0.4},${cy - r * 0.3}L${cx + r},${cy - r * 0.2}L${cx + r * 0.5},${cy + r * 0.2}L${cx + r * 0.7},${cy + r}L${cx},${cy + r * 0.5}L${cx - r * 0.7},${cy + r}L${cx - r * 0.5},${cy + r * 0.2}L${cx - r},${cy - r * 0.2}L${cx - r * 0.4},${cy - r * 0.3}z`;
		}
	}
	const strokeOnly = (shape: Shape) => shape === 'cross' || shape === 'plus';

	const ids = $props.id();

	const view = $derived.by(() => {
		if (!data || !config || data.marks.length === 0) return null;
		const category =
			data.categories.length > 0 && (data.xRole === 'category' || config.type === 'bar');
		const slotCount = data.categories.length;
		const includeZero = config.type === 'bar' || config.type === 'area';
		const yAxis = axisFor(data.yMin, data.yMax, { includeZero });
		const [y0, y1] = yAxis.domain;
		const y = (value: number) => pad.top + plotH - ((value - y0) / (y1 - y0 || 1)) * plotH;
		let x: (value: number) => number;
		let xTicks: { at: number; label: string }[];
		if (category) {
			const slot = plotW / Math.max(1, slotCount);
			x = (value) => pad.left + slot * (value + 0.5);
			xTicks = data.categories.map((label, index) => ({ at: x(index), label }));
		} else {
			const axis = axisFor(data.xMin, data.xMax, { count: 6 });
			const [x0, x1] = axis.domain;
			x = (value) => pad.left + ((value - x0) / (x1 - x0 || 1)) * plotW;
			const span = x1 - x0;
			xTicks = axis.ticks.map((tick) => ({
				at: x(tick),
				label: data.xRole === 'time' ? formatTimeTick(tick, span) : formatNumberTick(tick)
			}));
		}
		const bySeries = data.series.map((_, index) =>
			data.marks.filter((mark) => mark.series === index).sort((a, b) => a.x - b.x)
		);
		return {
			category,
			slotCount,
			yTicks: yAxis.ticks.map((tick) => ({ at: y(tick), label: formatNumberTick(tick) })),
			x,
			y,
			baseline: y(Math.max(y0, Math.min(0, y1))),
			xTicks,
			bySeries,
			rotate: category && slotCount > 8
		};
	});

	function linePath(marks: Mark[], close = false): string {
		if (!view || marks.length === 0) return '';
		const points = marks.map((mark) => `${view.x(mark.x).toFixed(1)},${view.y(mark.y).toFixed(1)}`);
		let d = `M${points.join('L')}`;
		if (close) {
			const first = view.x(marks[0].x).toFixed(1);
			const last = view.x(marks[marks.length - 1].x).toFixed(1);
			d += `L${last},${view.baseline.toFixed(1)}L${first},${view.baseline.toFixed(1)}z`;
		}
		return d;
	}

	function truncate(text: string, max = 14): string {
		return text.length > max ? `${text.slice(0, max - 1)}…` : text;
	}

	const dataRows = $derived(data ? [...data.marks].slice(0, 200) : []);
	const seriesName = (index: number) => data?.series[index] ?? '';
	const showLegend = $derived(Boolean(data && config && config.series >= 0));
	const xText = (mark: Mark) =>
		data && data.categories.length > 0 && (data.xRole === 'category' || config?.type === 'bar')
			? (data.categories[mark.x] ?? mark.xText)
			: mark.xText;
</script>

<div class="flex min-h-0 flex-1 flex-col overflow-auto" data-testid="result-chart">
	{#if store.viewError}
		<ErrorState title={m.chart_load_failed()} message={store.viewError} />
	{:else if !ready}
		{#if store.pageError}
			<ErrorState
				title={m.chart_load_failed()}
				message={store.pageError}
				onretry={() => void store.ensurePage(0).catch(() => {})}
			/>
		{:else}
			<div class="space-y-2 p-4" aria-label={m.chart_loading()}>
				<Skeleton class="h-4 w-1/3" />
				<Skeleton class="h-4 w-2/3" />
			</div>
		{/if}
	{:else if !config || !data}
		{@const reason = 'unsuitable' in suggestion ? suggestion.unsuitable : 'no_axis'}
		<div class="p-4">
			<EmptyState
				title={m.chart_unsuitable_title()}
				description={reason === 'no_numeric'
					? m.chart_unsuitable_no_numeric()
					: reason === 'no_rows'
						? m.chart_unsuitable_no_rows()
						: m.chart_unsuitable_no_axis()}
			/>
			{#if onback}
				<div class="mt-2 flex justify-center">
					<Button size="sm" variant="secondary" onclick={onback}>{m.chart_view_table()}</Button>
				</div>
			{/if}
		</div>
	{:else}
		<div class="flex shrink-0 flex-wrap items-end gap-2 border-b border-border px-3 py-2">
			<Select
				class="h-7 w-28"
				label={m.chart_type()}
				value={config.type}
				options={typeOptions}
				onchange={(e) => setType((e.currentTarget as HTMLSelectElement).value as ChartType)}
			/>
			<Select
				class="h-7 w-36"
				label={m.chart_x()}
				value={String(config.x)}
				options={xOptions}
				onchange={(e) => update({ x: Number((e.currentTarget as HTMLSelectElement).value) })}
			/>
			<Select
				class="h-7 w-36"
				label={m.chart_y()}
				value={String(config.y)}
				options={yOptions}
				onchange={(e) => update({ y: Number((e.currentTarget as HTMLSelectElement).value) })}
			/>
			<Select
				class="h-7 w-36"
				label={m.chart_series()}
				value={String(config.series)}
				options={seriesOptions}
				onchange={(e) => update({ series: Number((e.currentTarget as HTMLSelectElement).value) })}
			/>
			<Select
				class="h-7 w-36"
				label={m.chart_aggregate()}
				value={config.aggregate}
				options={aggregateOptions}
				onchange={(e) =>
					update({ aggregate: (e.currentTarget as HTMLSelectElement).value as Aggregate })}
			/>
		</div>

		<ul class="shrink-0 space-y-0.5 px-3 pt-2 text-[11px] text-text-muted">
			{#if typesHidden}
				<li>{m.chart_types_hidden()}</li>
			{/if}
			{#if config.aggregate !== 'none'}
				<li>
					{m.chart_note_aggregated({
						aggregate: aggregateLabels[config.aggregate](),
						y: columns[config.y].name,
						x: columns[config.x].name
					})}
				</li>
			{/if}
			{#if data.notes.rowsTotal > data.notes.rowsRead}
				<li class="text-amber-700 dark:text-amber-300" role="status">
					{m.chart_note_partial({
						read: data.notes.rowsRead.toLocaleString(),
						total: data.notes.rowsTotal.toLocaleString()
					})}
				</li>
			{:else if truncated}
				<li class="text-amber-700 dark:text-amber-300" role="status">
					{m.chart_note_cut({ read: data.notes.rowsRead.toLocaleString() })}
				</li>
			{/if}
			{#if data.notes.sampledFrom}
				<li class="text-amber-700 dark:text-amber-300" role="status">
					{m.chart_note_sampled({
						shown: data.marks.length.toLocaleString(),
						total: data.notes.sampledFrom.toLocaleString()
					})}
				</li>
			{/if}
			{#if data.notes.categoriesCut > 0}
				<li class="text-amber-700 dark:text-amber-300" role="status">
					{m.chart_note_categories({
						shown: data.categories.length.toLocaleString(),
						total: (data.categories.length + data.notes.categoriesCut).toLocaleString()
					})}
				</li>
			{/if}
			{#if data.notes.seriesCut > 0}
				<li class="text-amber-700 dark:text-amber-300" role="status">
					{m.chart_note_series({ max: data.series.length, count: data.notes.seriesCut })}
				</li>
			{/if}
			{#if data.notes.skipped > 0}
				<li>
					{plural(data.notes.skipped, m.chart_note_skipped_one, m.chart_note_skipped_other)}
				</li>
			{/if}
			{#if data.notes.inexact > 0}
				<li class="text-amber-700 dark:text-amber-300" role="status">
					{plural(data.notes.inexact, m.chart_note_inexact_one, m.chart_note_inexact_other)}
				</li>
			{/if}
		</ul>

		{#if !view}
			<div class="p-4">
				<EmptyState
					title={m.chart_nothing_to_plot_title()}
					description={m.chart_nothing_to_plot()}
				/>
			</div>
		{:else}
			<div class="min-h-0 flex-1 px-3 py-2">
				<svg
					viewBox="0 0 {W} {H}"
					class="h-auto max-h-full w-full max-w-[900px] text-text-main"
					role="img"
					aria-labelledby="{ids}-title {ids}-desc"
				>
					<title id="{ids}-title">
						{m.chart_title({ y: columns[config.y].name, x: columns[config.x].name })}
					</title>
					<desc id="{ids}-desc">
						{m.chart_desc({
							type: typeLabels[config.type](),
							y: columns[config.y].name,
							x: columns[config.x].name,
							marks: data.marks.length,
							rows: data.notes.rowsRead
						})}
					</desc>
					<defs>
						{#each data.series.keys() as index (index)}
							<pattern
								id="{ids}-p{index}"
								width="6"
								height="6"
								patternUnits="userSpaceOnUse"
								patternTransform={index % 2 === 1 ? 'rotate(45)' : 'rotate(-45)'}
							>
								<rect
									width="6"
									height="6"
									fill={COLORS[index]}
									fill-opacity={index === 0 ? 0.85 : 0.18}
								/>
								{#if index > 0}
									{#if index % 3 === 1}
										<line x1="0" y1="0" x2="0" y2="6" stroke={COLORS[index]} stroke-width="2.5" />
									{:else if index % 3 === 2}
										<circle cx="3" cy="3" r="1.4" fill={COLORS[index]} />
									{:else}
										<path d="M0,0H6M0,0V6" stroke={COLORS[index]} stroke-width="1.2" fill="none" />
									{/if}
								{/if}
							</pattern>
						{/each}
					</defs>

					<!-- grid and axes -->
					{#each view.yTicks as tick (tick.at)}
						<line
							x1={pad.left}
							x2={W - pad.right}
							y1={tick.at}
							y2={tick.at}
							stroke="currentColor"
							stroke-opacity="0.12"
						/>
						<text
							x={pad.left - 6}
							y={tick.at}
							text-anchor="end"
							dominant-baseline="middle"
							font-size="10"
							fill="currentColor"
							fill-opacity="0.7"
						>
							{tick.label}
						</text>
					{/each}
					<line
						x1={pad.left}
						x2={W - pad.right}
						y1={view.baseline}
						y2={view.baseline}
						stroke="currentColor"
						stroke-opacity="0.5"
					/>
					<line
						x1={pad.left}
						x2={pad.left}
						y1={pad.top}
						y2={pad.top + plotH}
						stroke="currentColor"
						stroke-opacity="0.5"
					/>
					{#each view.xTicks as tick, index (index)}
						<text
							x={tick.at}
							y={pad.top + plotH + 14}
							text-anchor={view.rotate ? 'end' : 'middle'}
							font-size="10"
							fill="currentColor"
							fill-opacity="0.7"
							transform={view.rotate ? `rotate(-40 ${tick.at} ${pad.top + plotH + 14})` : undefined}
						>
							{truncate(tick.label, view.rotate ? 16 : 12)}
						</text>
					{/each}
					<text
						x={pad.left + plotW / 2}
						y={H - 6}
						text-anchor="middle"
						font-size="11"
						font-weight="600"
						fill="currentColor"
					>
						{columns[config.x].name}
					</text>
					<text
						x="12"
						y={pad.top + plotH / 2}
						text-anchor="middle"
						font-size="11"
						font-weight="600"
						fill="currentColor"
						transform="rotate(-90 12 {pad.top + plotH / 2})"
					>
						{columns[config.y].name}
					</text>

					<!-- marks -->
					{#if config.type === 'bar'}
						{@const groupW = (plotW / Math.max(1, view.slotCount)) * 0.8}
						{@const barW = groupW / Math.max(1, data.series.length)}
						{#each view.bySeries as marks, s (s)}
							{#each marks as mark, i (i)}
								{@const left = view.x(mark.x) - groupW / 2 + s * barW}
								{@const top = Math.min(view.y(mark.y), view.baseline)}
								<rect
									x={left}
									y={top}
									width={Math.max(1, barW - 1)}
									height={Math.abs(view.y(mark.y) - view.baseline)}
									fill="url(#{ids}-p{s})"
									stroke={COLORS[s]}
									stroke-width="1"
								>
									<title>{xText(mark)} · {seriesName(s)}: {mark.yText}</title>
								</rect>
							{/each}
						{/each}
					{:else}
						{#each view.bySeries as marks, s (s)}
							{#if config.type === 'area'}
								<path d={linePath(marks, true)} fill="url(#{ids}-p{s})" stroke="none" />
							{/if}
							{#if config.type !== 'scatter'}
								<path
									d={linePath(marks)}
									fill="none"
									stroke={COLORS[s]}
									stroke-width="2"
									stroke-dasharray={DASHES[s]}
								/>
							{/if}
							{#if config.type === 'scatter' || marks.length <= 80}
								{#each marks as mark, i (i)}
									<path
										d={markerPath(
											SHAPES[s],
											view.x(mark.x),
											view.y(mark.y),
											marks.length > 400 ? 2.2 : 3.5
										)}
										fill={strokeOnly(SHAPES[s]) ? 'none' : COLORS[s]}
										fill-opacity={config.type === 'scatter' ? 0.75 : 1}
										stroke={COLORS[s]}
										stroke-width="1.5"
									>
										<title>{xText(mark)} · {seriesName(s)}: {mark.yText}</title>
									</path>
								{/each}
							{/if}
						{/each}
					{/if}
				</svg>

				{#if showLegend || data.series.length > 1}
					<ul class="mt-1 flex flex-wrap gap-x-4 gap-y-1 text-[11px]" aria-label={m.chart_legend()}>
						{#each data.series as name, s (s)}
							<li class="flex items-center gap-1.5">
								<svg width="22" height="12" aria-hidden="true">
									{#if config.type === 'bar' || config.type === 'area'}
										<rect width="22" height="12" fill="url(#{ids}-p{s})" stroke={COLORS[s]} />
									{:else}
										{#if config.type === 'line'}
											<line
												x1="0"
												x2="22"
												y1="6"
												y2="6"
												stroke={COLORS[s]}
												stroke-width="2"
												stroke-dasharray={DASHES[s]}
											/>
										{/if}
										<path
											d={markerPath(SHAPES[s], 11, 6, 3.5)}
											fill={strokeOnly(SHAPES[s]) ? 'none' : COLORS[s]}
											stroke={COLORS[s]}
											stroke-width="1.5"
										/>
									{/if}
								</svg>
								<span>{name}</span>
							</li>
						{/each}
					</ul>
				{/if}

				<!-- The values behind the chart, for a screen reader; the Table view has them all. -->
				<table class="sr-only">
					<caption>{m.chart_data_caption()}</caption>
					<thead>
						<tr>
							<th>{columns[config.x].name}</th>
							<th>{columns[config.y].name}</th>
							{#if showLegend}<th>{m.chart_series()}</th>{/if}
						</tr>
					</thead>
					<tbody>
						{#each dataRows as mark, i (i)}
							<tr>
								<td>{xText(mark)}</td>
								<td>{mark.yText}</td>
								{#if showLegend}<td>{seriesName(mark.series)}</td>{/if}
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	{/if}
</div>
