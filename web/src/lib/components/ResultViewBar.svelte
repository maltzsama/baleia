<script lang="ts">
	// Sort, filter, search and column layout of a result (#1203). Everything but
	// the layout is asked of the server, which covers the whole stored result.
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import ArrowDownIcon from '@lucide/svelte/icons/arrow-down';
	import ArrowUpIcon from '@lucide/svelte/icons/arrow-up';
	import Columns3Icon from '@lucide/svelte/icons/columns-3';
	import FunnelIcon from '@lucide/svelte/icons/funnel';
	import PinIcon from '@lucide/svelte/icons/pin';
	import SearchIcon from '@lucide/svelte/icons/search';
	import XIcon from '@lucide/svelte/icons/x';
	import { onDestroy } from 'svelte';
	import type { ResultsStore } from '#lib/results/store.svelte.js';
	import { needsValue, opsFor, type FilterOp } from '#lib/results/view.js';

	let { store, truncated = false }: { store: ResultsStore; truncated?: boolean } = $props();

	const opLabels: Record<FilterOp, () => string> = {
		eq: () => m.results_view_op_eq(),
		ne: () => m.results_view_op_ne(),
		lt: () => m.results_view_op_lt(),
		lte: () => m.results_view_op_lte(),
		gt: () => m.results_view_op_gt(),
		gte: () => m.results_view_op_gte(),
		contains: () => m.results_view_op_contains(),
		starts_with: () => m.results_view_op_starts_with(),
		ends_with: () => m.results_view_op_ends_with(),
		is_null: () => m.results_view_op_is_null(),
		not_null: () => m.results_view_op_not_null()
	};

	const ids = $props.id();
	const view = $derived(store.view);
	const shownCount = $derived(store.columns.length - view.hidden.length);

	// --- search: committed after a pause, or at once with Enter ---------------
	let searchText = $state('');
	let committed = '';
	let timer: ReturnType<typeof setTimeout> | undefined;

	$effect(() => {
		// A search cleared from elsewhere (the chip, Clear all) empties the box.
		const external = store.view.search;
		if (external !== committed) {
			committed = external;
			searchText = external;
		}
	});

	// A search typed just before the result changes must not land on the next one.
	onDestroy(() => clearTimeout(timer));

	function commitSearch() {
		clearTimeout(timer);
		const text = searchText.trim();
		if (text === committed) return;
		committed = text;
		store.setView({ ...store.view, search: text });
	}

	function onSearchInput() {
		clearTimeout(timer);
		timer = setTimeout(commitSearch, 350);
	}

	function clearSearch() {
		searchText = '';
		commitSearch();
	}

	// --- filter form --------------------------------------------------------
	let filterOpen = $state(false);
	let draftColumn = $state('');
	let draftOp = $state<FilterOp>('eq');
	let draftValue = $state('');
	let draftError = $state(false);
	let nextFilterId = 1;

	const draftMeta = $derived(
		store.columns.find((column) => column.name === (draftColumn || store.columns[0]?.name))
	);
	const draftOps = $derived(opsFor(draftMeta?.kind ?? 'other'));
	const draftIsTime = $derived(draftMeta?.kind === 'timestamp' || draftMeta?.kind === 'date');

	function openFilter() {
		filterOpen = !filterOpen;
		columnsOpen = false;
		if (filterOpen && !draftColumn) draftColumn = store.columns[0]?.name ?? '';
	}

	function pickColumn(name: string) {
		draftColumn = name;
		const column = store.columns.find((candidate) => candidate.name === name);
		const ops = opsFor(column?.kind ?? 'other');
		if (!ops.includes(draftOp)) draftOp = ops[0];
	}

	function addFilter(event: SubmitEvent) {
		event.preventDefault();
		const column = draftMeta;
		if (!column) return;
		if (needsValue(draftOp) && draftValue === '') {
			draftError = true;
			return;
		}
		draftError = false;
		store.setView({
			...store.view,
			filters: [
				...store.view.filters,
				{
					id: nextFilterId++,
					column: column.name,
					op: draftOp,
					value: needsValue(draftOp) ? draftValue : ''
				}
			]
		});
		draftValue = '';
	}

	// --- columns ------------------------------------------------------------
	let columnsOpen = $state(false);

	function toggleColumns() {
		columnsOpen = !columnsOpen;
		filterOpen = false;
	}

	function toggleHidden(name: string) {
		const hidden = view.hidden.includes(name)
			? view.hidden.filter((entry) => entry !== name)
			: [...view.hidden, name];
		if (hidden.length >= store.columns.length) return;
		store.setView({ ...view, hidden });
	}

	function togglePinned(name: string) {
		const pinned = view.pinned.includes(name)
			? view.pinned.filter((entry) => entry !== name)
			: [...view.pinned, name];
		store.setView({ ...view, pinned });
	}

	// --- chips --------------------------------------------------------------
	function removeSort(column: string) {
		store.setView({ ...view, sort: view.sort.filter((key) => key.column !== column) });
	}

	function removeFilter(id: number) {
		store.setView({ ...view, filters: view.filters.filter((filter) => filter.id !== id) });
	}

	function closePanels() {
		filterOpen = false;
		columnsOpen = false;
	}

	function onKeydown(event: KeyboardEvent) {
		if (event.key === 'Escape' && (filterOpen || columnsOpen)) {
			event.stopPropagation();
			closePanels();
		}
	}

	const button =
		'inline-flex items-center gap-1 rounded border border-border px-1.5 py-0.5 text-[11px] font-medium text-text-muted hover:border-border-hover hover:text-text-main';
	const field = 'rounded border border-border bg-bg-panel px-1.5 py-0.5 text-[11px] text-text-main';
</script>

<!-- Escape closes the panels from anywhere inside the bar. -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="border-b border-border" onkeydown={onKeydown}>
	<div class="flex flex-wrap items-center gap-2 px-3 py-1.5">
		<div class="relative">
			<SearchIcon
				class="pointer-events-none absolute left-1.5 top-1/2 h-3 w-3 -translate-y-1/2 text-text-muted"
				aria-hidden="true"
			/>
			<input
				type="search"
				class="{field} w-56 pl-6"
				placeholder={m.results_view_search_placeholder()}
				aria-label={m.results_view_search_label()}
				bind:value={searchText}
				oninput={onSearchInput}
				onkeydown={(event) => {
					if (event.key === 'Enter') {
						event.preventDefault();
						commitSearch();
					} else if (event.key === 'Escape' && searchText !== '') {
						event.stopPropagation();
						clearSearch();
					}
				}}
			/>
		</div>

		<div class="relative">
			<button
				type="button"
				class={button}
				aria-expanded={filterOpen}
				aria-controls={`${ids}-filter`}
				onclick={openFilter}
			>
				<FunnelIcon class="h-3 w-3" aria-hidden="true" />
				{m.results_view_filter_button()}
			</button>
			{#if filterOpen}
				<form
					id={`${ids}-filter`}
					class="absolute left-0 top-full z-30 mt-1 flex w-80 flex-col gap-2 rounded-lg border border-border bg-bg-panel p-3 shadow-lg"
					aria-label={m.results_view_filter_title()}
					onsubmit={addFilter}
				>
					<label class="flex flex-col gap-0.5 text-[11px] text-text-muted">
						{m.common_column()}
						<select
							class={field}
							value={draftColumn}
							onchange={(event) => pickColumn(event.currentTarget.value)}
						>
							{#each store.columns as column (column.name)}
								<option value={column.name}>{column.name}</option>
							{/each}
						</select>
					</label>
					<label class="flex flex-col gap-0.5 text-[11px] text-text-muted">
						{m.results_view_filter_condition()}
						<select class={field} bind:value={draftOp}>
							{#each draftOps as op (op)}
								<option value={op}>{opLabels[op]()}</option>
							{/each}
						</select>
					</label>
					{#if needsValue(draftOp)}
						<label class="flex flex-col gap-0.5 text-[11px] text-text-muted">
							{m.results_view_filter_value()}
							<input
								class={field}
								bind:value={draftValue}
								aria-invalid={draftError}
								aria-describedby={draftError ? `${ids}-value-error` : undefined}
								oninput={() => (draftError = false)}
							/>
						</label>
						{#if draftError}
							<p id={`${ids}-value-error`} class="text-[11px] text-danger" role="alert">
								{m.results_view_filter_value_required()}
							</p>
						{/if}
						{#if draftIsTime}
							<p class="text-[11px] text-text-muted">{m.results_view_filter_time_help()}</p>
						{/if}
					{/if}
					<div class="flex justify-end">
						<button type="submit" class={button}>{m.results_view_filter_add()}</button>
					</div>
				</form>
			{/if}
		</div>

		<div class="relative">
			<button
				type="button"
				class={button}
				aria-expanded={columnsOpen}
				aria-controls={`${ids}-columns`}
				onclick={toggleColumns}
			>
				<Columns3Icon class="h-3 w-3" aria-hidden="true" />
				{m.results_view_columns_button()}
				{#if view.hidden.length > 0}
					<span class="text-text-muted">({shownCount}/{store.columns.length})</span>
				{/if}
			</button>
			{#if columnsOpen}
				<div
					id={`${ids}-columns`}
					role="group"
					aria-label={m.results_view_columns_title()}
					class="absolute left-0 top-full z-30 mt-1 flex max-h-72 w-72 flex-col gap-0.5 overflow-auto rounded-lg border border-border bg-bg-panel p-2 shadow-lg"
				>
					{#each store.columns as column (column.name)}
						{@const hidden = view.hidden.includes(column.name)}
						{@const pinned = view.pinned.includes(column.name)}
						<div class="flex items-center gap-2 text-[11px]">
							<label class="flex min-w-0 flex-1 cursor-pointer items-center gap-2">
								<input
									type="checkbox"
									class="h-3.5 w-3.5 accent-primary"
									checked={!hidden}
									disabled={!hidden && shownCount <= 1}
									aria-label={m.results_view_column_show({ name: column.name })}
									onchange={() => toggleHidden(column.name)}
								/>
								<span class="truncate">{column.name}</span>
							</label>
							<button
								type="button"
								class="rounded p-1 hover:bg-bg-toolbar {pinned
									? 'text-primary'
									: 'text-text-muted'}"
								aria-pressed={pinned}
								aria-label={pinned
									? m.results_view_column_unpin({ name: column.name })
									: m.results_view_column_pin({ name: column.name })}
								title={pinned
									? m.results_view_column_unpin({ name: column.name })
									: m.results_view_column_pin({ name: column.name })}
								onclick={() => togglePinned(column.name)}
							>
								<PinIcon class="h-3 w-3" aria-hidden="true" />
							</button>
						</div>
					{/each}
					{#if view.hidden.length > 0}
						<button
							type="button"
							class="mt-1 self-start text-[11px] text-primary hover:underline"
							onclick={() => store.setView({ ...view, hidden: [] })}
						>
							{m.results_view_columns_reset()}
						</button>
					{/if}
				</div>
			{/if}
		</div>

		<span class="flex-1"></span>

		{#if store.viewLoading}
			<span class="text-[11px] text-text-muted" role="status">{m.results_view_applying()}</span>
		{:else if store.viewActive && !store.viewError}
			<span class="text-[11px] text-text-muted" role="status">
				{store.rowCount.toLocaleString()}
				{plural(store.totalRows, m.results_view_rows_of_one, m.results_view_rows_of_other)}
			</span>
		{/if}
	</div>

	{#if store.viewActive}
		<ul
			class="flex flex-wrap items-center gap-1.5 px-3 pb-1.5"
			aria-label={m.results_view_active()}
		>
			{#each view.sort as key, index (key.column)}
				{@const text = key.desc
					? m.results_view_chip_sort_desc({ column: key.column })
					: m.results_view_chip_sort_asc({ column: key.column })}
				<li
					class="inline-flex items-center gap-1 rounded-full bg-bg-toolbar px-2 py-0.5 text-[11px]"
				>
					{#if key.desc}
						<ArrowDownIcon class="h-3 w-3" aria-hidden="true" />
					{:else}
						<ArrowUpIcon class="h-3 w-3" aria-hidden="true" />
					{/if}
					<span title={text}>
						{#if view.sort.length > 1}<span class="text-text-muted">{index + 1}.</span>{/if}
						{key.column}
					</span>
					<button
						type="button"
						class="rounded-full p-0.5 text-text-muted hover:text-text-main"
						aria-label={m.results_view_chip_remove({ what: text })}
						onclick={() => removeSort(key.column)}
					>
						<XIcon class="h-3 w-3" aria-hidden="true" />
					</button>
				</li>
			{/each}
			{#each view.filters as filter (filter.id)}
				{@const text = `${filter.column} ${opLabels[filter.op]()}${needsValue(filter.op) ? ` “${filter.value}”` : ''}`}
				<li
					class="inline-flex items-center gap-1 rounded-full bg-bg-toolbar px-2 py-0.5 text-[11px]"
				>
					<FunnelIcon class="h-3 w-3" aria-hidden="true" />
					<span class="max-w-72 truncate" title={text}>{text}</span>
					<button
						type="button"
						class="rounded-full p-0.5 text-text-muted hover:text-text-main"
						aria-label={m.results_view_chip_remove({ what: text })}
						onclick={() => removeFilter(filter.id)}
					>
						<XIcon class="h-3 w-3" aria-hidden="true" />
					</button>
				</li>
			{/each}
			{#if view.search.trim() !== ''}
				{@const text = m.results_view_chip_search({ text: view.search })}
				<li
					class="inline-flex items-center gap-1 rounded-full bg-bg-toolbar px-2 py-0.5 text-[11px]"
				>
					<SearchIcon class="h-3 w-3" aria-hidden="true" />
					<span class="max-w-72 truncate" title={text}>{text}</span>
					<button
						type="button"
						class="rounded-full p-0.5 text-text-muted hover:text-text-main"
						aria-label={m.results_view_chip_remove({ what: text })}
						onclick={clearSearch}
					>
						<XIcon class="h-3 w-3" aria-hidden="true" />
					</button>
				</li>
			{/if}
			<li>
				<button
					type="button"
					class="text-[11px] text-primary hover:underline"
					onclick={() => store.clearView()}
				>
					{m.results_view_clear()}
				</button>
			</li>
		</ul>
		{#if truncated}
			<p class="px-3 pb-1.5 text-[11px] text-amber-700 dark:text-amber-300" role="status">
				{m.results_view_truncated()}
			</p>
		{/if}
	{/if}

	{#if store.viewError}
		<p class="px-3 pb-1.5 text-[11px] text-danger" role="alert">
			{m.results_view_error()}
			{store.viewError}
		</p>
	{/if}
</div>
