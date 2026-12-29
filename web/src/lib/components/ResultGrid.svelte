<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import Modal from '#lib/ui/Modal.svelte';
	import ArrowDownIcon from '@lucide/svelte/icons/arrow-down';
	import ArrowUpIcon from '@lucide/svelte/icons/arrow-up';
	import {
		UNLOADED,
		cellText,
		formatCell,
		fullJson,
		type ColumnMeta
	} from '#lib/results/format.js';
	import { RESULT_PAGE_SIZE, type ResultsStore } from '#lib/results/store.svelte.js';
	import { cycleSort, isSortable, serializeView, shownColumns } from '#lib/results/view.js';
	import ResultViewBar from './ResultViewBar.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import type { Snippet } from 'svelte';

	// `actions` sits at the end of the toolbar (export), so the results area
	// has one bar (#393). `truncated` says the stored result was cut at its row
	// limit, which a sort, filter or search then covers only up to.
	let {
		store,
		actions,
		truncated = false
	}: { store: ResultsStore; actions?: Snippet; truncated?: boolean } = $props();

	const ROW_HEIGHT = 28;
	const HEADER_HEIGHT = 32;
	const DEFAULT_WIDTH = 160;
	const OVERSCAN = 6;
	// A selection past this many cells is refused: copying it would build text
	// the browser cannot hold on a clipboard.
	const MAX_COPY_CELLS = 200_000;

	let scrollEl: HTMLDivElement | undefined = $state();
	let scrollTop = $state(0);
	let scrollLeft = $state(0);
	let viewportWidth = $state(0);
	let viewportHeight = $state(0);

	let widths = $state<Record<string, number>>({});
	// Columns are addressed by their position among the columns shown; the
	// other end of a range is `anchor`, and `selected` is the active cell.
	let selected = $state<{ row: number; col: number } | null>(null);
	let anchor = $state<{ row: number; col: number } | null>(null);
	let observedColumns: ColumnMeta[] | undefined;
	let observedRows = '';
	let observedLayout = '';
	let expanded = $state<{ value: unknown; column: ColumnMeta } | null>(null);
	let retryTick = $state(0);

	// The rows of the view: a new sort, filter or search puts other rows under
	// the selection, so it ends.
	const rowsKey = $derived(serializeView(store.view, store.columns));
	const shown = $derived(shownColumns(store.columns, store.view));
	// Hiding or pinning a column moves the others, so the positions a selection
	// holds would name other cells: it ends with the layout too.
	const layoutKey = $derived(JSON.stringify(shown.map((column) => column.name)));

	$effect(() => {
		const columns = store.columns;
		const rows = rowsKey;
		const layout = layoutKey;
		if (columns === observedColumns && rows === observedRows && layout === observedLayout) return;
		observedColumns = columns;
		observedRows = rows;
		observedLayout = layout;
		selected = null;
		anchor = null;
	});

	type Layout = {
		column: ColumnMeta;
		/** Position among the columns shown. */
		position: number;
		/** Index in the stored result. */
		index: number;
		start: number;
		width: number;
		pinned: boolean;
	};

	// Pinned columns stay put while the rest scroll, which only works when they
	// leave room for the rest: wider than most of the viewport, they scroll like
	// any column (still first), so every column stays reachable.
	const sticky = $derived(
		viewportWidth === 0 ||
			shown.reduce(
				(sum, column) =>
					sum +
					(store.view.pinned.includes(column.name) ? (widths[column.name] ?? DEFAULT_WIDTH) : 0),
				0
			) <=
				viewportWidth * 0.6
	);

	const columnLayouts = $derived.by<Layout[]>(() => {
		let x = 0;
		// A local lookup built and dropped inside this derivation, not state.
		// eslint-disable-next-line svelte/prefer-svelte-reactivity
		const indexByName = new Map<string, number>();
		store.columns.forEach((column, index) => {
			if (!indexByName.has(column.name)) indexByName.set(column.name, index);
		});
		return shown.map((column, position) => {
			const width = widths[column.name] ?? DEFAULT_WIDTH;
			const layout = {
				column,
				position,
				index: indexByName.get(column.name) ?? position,
				start: x,
				width,
				pinned: sticky && store.view.pinned.includes(column.name)
			};
			x += width;
			return layout;
		});
	});

	const totalWidth = $derived(columnLayouts.reduce((sum, layout) => sum + layout.width, 0));
	const totalHeight = $derived(HEADER_HEIGHT + store.rowCount * ROW_HEIGHT);
	const pinnedWidth = $derived(
		columnLayouts.reduce((sum, layout) => sum + (layout.pinned ? layout.width : 0), 0)
	);

	// Pinned columns stay put; the others are the ones in the viewport.
	const visibleColumns = $derived.by(() => {
		const left = scrollLeft - DEFAULT_WIDTH + pinnedWidth;
		const right = scrollLeft + viewportWidth + DEFAULT_WIDTH;
		return columnLayouts.filter(
			(layout) => layout.pinned || (layout.start + layout.width >= left && layout.start <= right)
		);
	});

	/** Where a column is drawn: pinned ones follow the horizontal scroll. */
	const leftOf = (layout: Layout) => (layout.pinned ? scrollLeft + layout.start : layout.start);

	const visibleRows = $derived.by(() => {
		const first = Math.max(0, Math.floor((scrollTop - HEADER_HEIGHT) / ROW_HEIGHT) - OVERSCAN);
		const count = Math.ceil(viewportHeight / ROW_HEIGHT) + OVERSCAN * 2;
		const last = Math.min(store.rowCount, first + Math.max(count, 1));
		return Array.from({ length: Math.max(0, last - first) }, (_, i) => first + i);
	});

	// Fetch the pages that cover the visible rows. Rows whose page has not
	// arrived yet render blank until it lands (#238).
	$effect(() => {
		const rows = visibleRows;
		void retryTick;
		if (rows.length === 0 || store.rowCount === 0) return;
		const firstPage = Math.floor(rows[0] / RESULT_PAGE_SIZE);
		const lastPage = Math.floor(rows[rows.length - 1] / RESULT_PAGE_SIZE);
		for (let page = firstPage; page <= lastPage; page++) {
			void store.ensurePage(page).catch(() => {});
		}
	});

	function onScroll() {
		if (!scrollEl) return;
		scrollTop = scrollEl.scrollTop;
		scrollLeft = scrollEl.scrollLeft;
	}

	// Keyboard (#471): focus stays on the grid, which points at the active
	// cell with aria-activedescendant, so it keeps working while rows and
	// columns virtualize. Focusing a non-empty grid starts on its first cell.
	const gridId = $props.id();
	const cellId = (row: number, col: number) => `${gridId}-r${row}-c${col}`;

	function select(row: number, col: number, extend = false) {
		if (extend) anchor = anchor ?? selected ?? { row, col };
		else anchor = null;
		selected = { row, col };
	}

	function onGridFocus() {
		if (!selected && store.rowCount > 0 && shown.length > 0) select(0, 0);
	}

	/** The cells selected: the active one, or the rectangle from the anchor to it. */
	const range = $derived.by(() => {
		if (!selected) return null;
		const from = anchor ?? selected;
		return {
			row0: Math.min(from.row, selected.row),
			row1: Math.max(from.row, selected.row),
			col0: Math.min(from.col, selected.col),
			col1: Math.max(from.col, selected.col)
		};
	});
	const isRange = $derived(
		range !== null && (range.row0 !== range.row1 || range.col0 !== range.col1)
	);
	const inRange = (row: number, col: number) =>
		range !== null &&
		row >= range.row0 &&
		row <= range.row1 &&
		col >= range.col0 &&
		col <= range.col1;

	/** Scrolls the viewport just enough to show a cell. */
	function reveal(row: number, col: number) {
		if (!scrollEl) return;
		const top = HEADER_HEIGHT + row * ROW_HEIGHT;
		if (top - HEADER_HEIGHT < scrollEl.scrollTop) scrollEl.scrollTop = top - HEADER_HEIGHT;
		else if (top + ROW_HEIGHT > scrollEl.scrollTop + viewportHeight) {
			scrollEl.scrollTop = top + ROW_HEIGHT - viewportHeight;
		}
		const layout = columnLayouts[col];
		// A pinned column is always in view; the others scroll out from under it.
		if (!layout || layout.pinned) return onScroll();
		if (layout.start - pinnedWidth < scrollEl.scrollLeft) {
			scrollEl.scrollLeft = layout.start - pinnedWidth;
		} else if (layout.start + layout.width > scrollEl.scrollLeft + viewportWidth) {
			scrollEl.scrollLeft = layout.start + layout.width - viewportWidth;
		}
		onScroll();
	}

	function onGridKey(event: KeyboardEvent) {
		// A key pressed in a header button is that button's.
		if (event.target !== event.currentTarget) return;
		if (!selected) return;
		const { row, col } = selected;
		const page = Math.max(1, Math.floor((viewportHeight - HEADER_HEIGHT) / ROW_HEIGHT));
		const keys: Record<string, [number, number]> = {
			ArrowDown: [1, 0],
			ArrowUp: [-1, 0],
			ArrowRight: [0, 1],
			ArrowLeft: [0, -1],
			PageDown: [page, 0],
			PageUp: [-page, 0]
		};
		const delta = keys[event.key];
		if (delta) {
			event.preventDefault();
			const next = {
				row: Math.min(Math.max(0, row + delta[0]), Math.max(0, store.rowCount - 1)),
				col: Math.min(Math.max(0, col + delta[1]), shown.length - 1)
			};
			select(next.row, next.col, event.shiftKey);
			reveal(next.row, next.col);
			return;
		}
		if (event.key === 'Home' || event.key === 'End') {
			event.preventDefault();
			select(row, event.key === 'Home' ? 0 : shown.length - 1, event.shiftKey);
			reveal(row, selected?.col ?? col);
		} else if (event.key === 'Enter') {
			event.preventDefault();
			void expandAt(row, col);
		} else if (event.key === 'c' && (event.ctrlKey || event.metaKey)) {
			event.preventDefault();
			void copyRange(false);
		}
	}

	async function expandAt(row: number, col: number) {
		const layout = columnLayouts[col];
		if (!layout?.column.nested) return;
		// The selected page may have been evicted; load it before reading.
		await store.ensurePage(Math.floor(row / RESULT_PAGE_SIZE)).catch(() => {});
		expanded = { value: store.cell(row, layout.index), column: layout.column };
	}

	async function copy(text: string) {
		try {
			await navigator.clipboard.writeText(text);
			toasts.success(m.components_resultgrid_copied_to_clipboard());
		} catch {
			toasts.error(m.components_resultgrid_could_not_copy_to_the_clipboard());
		}
	}

	/**
	 * Reads rows [first, last] of the layouts as tab-separated lines, page by
	 * page, each as soon as it is in memory (the next may evict it). Null when a
	 * page could not be read or other rows replaced these meanwhile: a copy is
	 * whole or it is not made.
	 */
	async function readLines(
		first: number,
		last: number,
		layouts: Layout[]
	): Promise<string[] | null> {
		const epoch = store.epoch;
		const lines: string[] = [];
		for (
			let page = Math.floor(first / RESULT_PAGE_SIZE);
			page <= Math.floor(last / RESULT_PAGE_SIZE);
			page++
		) {
			try {
				await store.ensurePage(page);
			} catch {
				return null;
			}
			if (store.epoch !== epoch) return null;
			const from = Math.max(first, page * RESULT_PAGE_SIZE);
			const to = Math.min(last, (page + 1) * RESULT_PAGE_SIZE - 1);
			for (let row = from; row <= to; row++) {
				const cells: string[] = [];
				for (const layout of layouts) {
					const value = store.cell(row, layout.index);
					if (value === UNLOADED) return null;
					cells.push(cellText(value, layout.column));
				}
				lines.push(cells.join('\t'));
			}
		}
		return lines;
	}

	async function copyLines(first: number, last: number, layouts: Layout[], header: boolean) {
		const lines = await readLines(first, last, layouts);
		if (!lines) {
			toasts.error(m.results_view_copy_incomplete());
			return;
		}
		if (header) lines.unshift(layouts.map((layout) => layout.column.name).join('\t'));
		void copy(lines.join('\n'));
	}

	/** The selection as tab-separated text, with the column names first if asked. */
	async function copyRange(withHeaders: boolean) {
		if (!range) return;
		const { row0, row1, col0, col1 } = range;
		const cells = (row1 - row0 + 1) * (col1 - col0 + 1);
		if (cells > MAX_COPY_CELLS) {
			toasts.error(
				m.results_view_copy_too_large({
					count: cells.toLocaleString(),
					max: MAX_COPY_CELLS.toLocaleString()
				})
			);
			return;
		}
		await copyLines(row0, row1, columnLayouts.slice(col0, col1 + 1), withHeaders);
	}

	async function copyRow() {
		if (!selected) return;
		await copyLines(selected.row, selected.row, columnLayouts, false);
	}

	async function copyColumn() {
		if (!selected) return;
		const layout = columnLayouts[selected.col];
		if (!layout || store.rowCount === 0) return;
		await copyLines(0, store.rowCount - 1, [layout], false);
	}

	function toggleSort(name: string, add: boolean) {
		store.setView({ ...store.view, sort: cycleSort(store.view, name, add) });
	}

	const sortOf = (name: string) => store.view.sort.find((key) => key.column === name);

	function startResize(event: PointerEvent, name: string) {
		event.preventDefault();
		const startX = event.clientX;
		const startWidth = widths[name] ?? DEFAULT_WIDTH;
		const onMove = (moveEvent: PointerEvent) => {
			widths = { ...widths, [name]: Math.max(80, startWidth + moveEvent.clientX - startX) };
		};
		const onUp = () => {
			window.removeEventListener('pointermove', onMove);
			window.removeEventListener('pointerup', onUp);
		};
		window.addEventListener('pointermove', onMove);
		window.addEventListener('pointerup', onUp);
	}

	function formatBytes(bytes: number): string {
		if (bytes < 1024) return `${bytes} B`;
		if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
		return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
	}
</script>

<div class="flex min-h-0 flex-1 flex-col">
	<div
		class="flex items-center gap-2 border-b border-border px-3 py-1.5 text-[11px] text-text-muted"
	>
		<!-- The run summary has the row count; here it is the download progress. -->
		{#if store.loading && !store.done}
			<span>{store.rowCount.toLocaleString()} {m.common_rows()}</span>
			<span class="flex items-center gap-1">
				<span class="h-2 w-2 animate-pulse rounded-full bg-primary"></span>
				{formatBytes(store.bytes)}
				{#if store.totalBytes > 0}
					{m.components_resultgrid_of()} {formatBytes(store.totalBytes)}
				{/if}
			</span>
		{/if}
		<span class="flex-1"></span>
		<button
			type="button"
			class="rounded border border-border px-1.5 py-0.5 font-medium text-text-muted hover:border-border-hover hover:text-text-main disabled:opacity-40"
			disabled={!selected}
			onclick={() => copyRange(false)}
		>
			{isRange ? m.results_view_copy_selection() : m.components_resultgrid_copy_cell()}
		</button>
		<button
			type="button"
			class="rounded border border-border px-1.5 py-0.5 font-medium text-text-muted hover:border-border-hover hover:text-text-main disabled:opacity-40"
			disabled={!selected}
			onclick={() => copyRange(true)}
		>
			{m.results_view_copy_headers()}
		</button>
		<button
			type="button"
			class="rounded border border-border px-1.5 py-0.5 font-medium text-text-muted hover:border-border-hover hover:text-text-main disabled:opacity-40"
			disabled={!selected}
			onclick={copyRow}
		>
			{m.components_resultgrid_copy_row()}
		</button>
		<button
			type="button"
			class="rounded border border-border px-1.5 py-0.5 font-medium text-text-muted hover:border-border-hover hover:text-text-main disabled:opacity-40"
			disabled={!selected}
			onclick={copyColumn}
		>
			{m.components_resultgrid_copy_column()}
		</button>
		{#if selected && columnLayouts[selected.col]?.column.nested}
			<button
				type="button"
				class="rounded px-1.5 py-0.5 text-primary hover:bg-bg-toolbar"
				onclick={() => {
					if (selected) void expandAt(selected.row, selected.col);
				}}
			>
				{m.common_expand()}
			</button>
		{/if}
		{@render actions?.()}
	</div>

	<ResultViewBar {store} {truncated} />

	{#if store.pageError}
		<div
			class="flex items-center gap-2 border-b border-amber-200 bg-amber-50 px-3 py-1 text-[11px] text-amber-700 dark:border-[#4d3600] dark:bg-[#241a06] dark:text-amber-300"
			role="status"
		>
			{#if store.pageGone}
				<span class="flex-1">
					{m.components_resultspanel_results_no_longer_stored()}
					{m.components_resultspanel_run_the_query_again_to_get_them()}
				</span>
			{:else}
				<span class="flex-1">
					{m.components_resultgrid_could_not_load_some_rows()}
					{store.pageError}
				</span>
				<button type="button" class="font-semibold underline" onclick={() => retryTick++}>
					{m.common_retry()}
				</button>
			{/if}
		</div>
	{/if}

	<div
		bind:this={scrollEl}
		bind:clientWidth={viewportWidth}
		bind:clientHeight={viewportHeight}
		class="relative min-h-0 flex-1 overflow-auto outline-none"
		role="grid"
		tabindex="0"
		aria-label={m.components_resultgrid_result_rows()}
		aria-rowcount={store.rowCount + 1}
		aria-colcount={shown.length}
		aria-multiselectable="true"
		aria-activedescendant={selected ? cellId(selected.row, selected.col) : undefined}
		onscroll={onScroll}
		onfocus={onGridFocus}
		onkeydown={onGridKey}
	>
		<div style="position: relative; width: {totalWidth}px; height: {totalHeight}px;">
			<div
				style="position: sticky; top: 0; z-index: 10; height: {HEADER_HEIGHT}px; width: {totalWidth}px; background: var(--color-bg-toolbar); border-bottom: 1px solid var(--color-border);"
				role="row"
				aria-rowindex={1}
			>
				{#each visibleColumns as layout (layout.column.name)}
					{@const sort = sortOf(layout.column.name)}
					{@const sortable = isSortable(layout.column)}
					<div
						role="columnheader"
						aria-colindex={layout.position + 1}
						aria-sort={sortable
							? sort
								? sort.desc
									? 'descending'
									: 'ascending'
								: 'none'
							: undefined}
						style="position: absolute; left: {leftOf(
							layout
						)}px; width: {layout.width}px; height: {HEADER_HEIGHT}px; display: flex; align-items: center; gap: 6px; padding: 0 10px; border-right: 1px solid var(--color-border); box-sizing: border-box;{layout.pinned
							? ' z-index: 3; background: var(--color-bg-toolbar);'
							: ''}"
					>
						{#if sortable}
							<button
								type="button"
								class="flex min-w-0 flex-1 items-center gap-1 text-left hover:text-primary"
								title={`${layout.column.nativeType || layout.column.type}. ${m.results_view_sort_hint()}`}
								onclick={(event) => toggleSort(layout.column.name, event.shiftKey)}
							>
								<span
									class="min-w-0 overflow-hidden text-ellipsis whitespace-nowrap text-[11px] font-semibold"
								>
									{layout.column.name}
								</span>
								{#if sort}
									{#if sort.desc}
										<ArrowDownIcon class="h-3 w-3 shrink-0 text-primary" aria-hidden="true" />
									{:else}
										<ArrowUpIcon class="h-3 w-3 shrink-0 text-primary" aria-hidden="true" />
									{/if}
									{#if store.view.sort.length > 1}
										<span class="shrink-0 text-[9px] text-primary" aria-hidden="true">
											{store.view.sort.indexOf(sort) + 1}
										</span>
									{/if}
								{/if}
							</button>
						{:else}
							<span
								class="min-w-0 flex-1 overflow-hidden text-ellipsis whitespace-nowrap text-[11px] font-semibold"
								title={`${layout.column.nativeType || layout.column.type}`}
							>
								{layout.column.name}
							</span>
						{/if}
						<span class="shrink-0 font-mono text-[9px] font-normal text-text-muted">
							{layout.column.nativeType || layout.column.type}
						</span>
						<div
							role="separator"
							aria-orientation="vertical"
							aria-label={m.components_resultgrid_resize({ name: layout.column.name })}
							class="absolute right-0 top-0 h-full w-1 cursor-col-resize hover:bg-primary"
							onpointerdown={(event) => startResize(event, layout.column.name)}
						></div>
					</div>
				{/each}
			</div>

			{#each visibleRows as row (row)}
				<div
					role="row"
					aria-rowindex={row + 2}
					style="position: absolute; top: {HEADER_HEIGHT +
						row * ROW_HEIGHT}px; left: 0; width: {totalWidth}px; height: {ROW_HEIGHT}px;"
				>
					{#each visibleColumns as layout (layout.column.name)}
						{@const display = formatCell(store.cell(row, layout.index), layout.column)}
						{@const active = selected?.row === row && selected?.col === layout.position}
						{@const picked = inRange(row, layout.position)}
						<!-- The grid owns the keyboard (aria-activedescendant); a click picks the cell. -->
						<!-- svelte-ignore a11y_click_events_have_key_events -->
						<div
							role="gridcell"
							tabindex="-1"
							id={cellId(row, layout.position)}
							aria-colindex={layout.position + 1}
							aria-selected={picked}
							style="position: absolute; left: {leftOf(
								layout
							)}px; width: {layout.width}px; height: {ROW_HEIGHT}px; display: flex; align-items: center; padding: 0 10px; box-sizing: border-box; border-right: 1px solid var(--color-border); border-bottom: 1px solid var(--color-border); cursor: default;{layout.pinned
								? ` z-index: 2; background: ${picked ? 'color-mix(in srgb, var(--color-primary) 10%, var(--color-bg-panel))' : 'var(--color-bg-panel)'};`
								: ''}"
							class="font-data text-xs {display.null ? 'italic text-text-muted' : ''} {picked
								? 'bg-primary/10'
								: 'hover:bg-bg-toolbar'} {active ? 'ring-1 ring-inset ring-primary' : ''}"
							title={display.text}
							onclick={(event) => {
								select(row, layout.position, event.shiftKey);
								scrollEl?.focus();
							}}
						>
							<span
								class="min-w-0 overflow-hidden text-ellipsis whitespace-nowrap {display.align ===
								'right'
									? 'flex-1 text-right'
									: 'flex-1 text-left'}"
							>
								{display.text}
							</span>
						</div>
					{/each}
				</div>
			{/each}
		</div>
		{#if store.viewActive && store.rowCount === 0 && !store.viewLoading && !store.viewError}
			<p
				class="pointer-events-none absolute left-0 right-0 top-12 px-4 text-center text-xs text-text-muted"
				role="status"
			>
				{m.results_view_no_match()}
			</p>
		{/if}
	</div>
</div>

{#if expanded}
	<Modal
		open={true}
		title={`${expanded.column.name} · ${expanded.column.type}`}
		size="lg"
		onclose={() => (expanded = null)}
	>
		<CodeBlock code={fullJson(expanded.value)} language="json" />
	</Modal>
{/if}
