<script lang="ts">
	// The list every page shares (#1267): a titled table whose columns sort, whose
	// main item is a real link, whose rows page, and whose loading, empty,
	// filtered-empty and error states read the same everywhere.
	import { m } from '#lib/paraglide/messages.js';
	import type { Snippet } from 'svelte';
	import { nextSort, sortRows, type SortState } from '#lib/util/sort.js';
	import Button from '../Button.svelte';
	import EmptyState from '../EmptyState.svelte';
	import ErrorState from '../ErrorState.svelte';
	import Table from '../Table.svelte';

	type Column = {
		key: string;
		label: string;
		sortable?: boolean;
		align?: 'left' | 'right';
		class?: string;
		primary?: boolean;
		hideLabel?: boolean;
	};
	type Row = Record<string, unknown>;

	let {
		columns,
		rows,
		rowKey,
		rowHref,
		caption,
		sort = $bindable(),
		onsort,
		serverSort = false,
		sortValue,
		pageSize,
		resetKey = '',
		count,
		loading = false,
		error = '',
		onretry,
		errorTitle = '',
		filtering = false,
		onclear,
		emptyTitle = '',
		emptyDescription = '',
		filteredTitle = '',
		hasMore = false,
		loadingMore = false,
		onloadmore,
		empty,
		cell
	}: {
		columns: Column[];
		rows: Row[];
		rowKey: (row: Row) => string;
		/** The main item of a row links here. */
		rowHref?: (row: Row) => string;
		/** Names the table for a screen reader. */
		caption: string;
		sort?: SortState;
		onsort?: (sort: SortState) => void;
		/** The rows arrive in the order of `sort` (the server sorted all of them). */
		serverSort?: boolean;
		/** The value a sortable column compares, when it is not the row's own field. */
		sortValue?: (row: Row, key: string) => unknown;
		/** Rows per page when all of them are loaded; none shows every row. */
		pageSize?: number;
		/** A different value starts again from the first page, even if the row count is the same. */
		resetKey?: string;
		/** What the list holds, said once: "12 engines". */
		count?: string;
		loading?: boolean;
		error?: string;
		onretry?: () => void;
		errorTitle?: string;
		/** A filter or a search narrowed the list: empty then means nothing matches. */
		filtering?: boolean;
		onclear?: () => void;
		emptyTitle?: string;
		emptyDescription?: string;
		filteredTitle?: string;
		/** More rows wait on the server. */
		hasMore?: boolean;
		loadingMore?: boolean;
		onloadmore?: () => void;
		empty?: Snippet;
		cell?: Snippet<[Row, Column]>;
	} = $props();

	let page = $state(1);
	// What a screen reader is told after a sort changes; nothing at first.
	let announcement = $state('');

	const ordered = $derived(serverSort ? rows : sortRows(rows, sort, sortValue));
	const pages = $derived(pageSize ? Math.max(1, Math.ceil(ordered.length / pageSize)) : 1);
	const current = $derived(Math.min(page, pages));
	const visible = $derived(
		pageSize ? ordered.slice((current - 1) * pageSize, current * pageSize) : ordered
	);

	// A different set of rows starts again from the first page.
	$effect(() => {
		void rows.length;
		void resetKey;
		page = 1;
	});

	function sortBy(key: string) {
		const next = nextSort(sort, key);
		sort = next;
		page = 1;
		const column = columns.find((item) => item.key === key);
		announcement = m.datatable_sorted_by({
			column: column?.label ?? key,
			direction: next.direction === 'asc' ? m.datatable_ascending() : m.datatable_descending()
		});
		onsort?.(next);
	}
</script>

<div class="flex flex-col gap-2">
	{#if error}
		<ErrorState title={errorTitle} message={error} {onretry} />
	{:else if !loading && rows.length === 0 && !hasMore}
		<div role="status">
			{#if filtering}
				<EmptyState title={filteredTitle} description={m.common_change_or_clear_the_filters()}>
					{#if onclear}<Button onclick={onclear}>{m.common_clear_filters()}</Button>{/if}
				</EmptyState>
			{:else if empty}
				{@render empty()}
			{:else}
				<EmptyState title={emptyTitle} description={emptyDescription} />
			{/if}
		</div>
	{:else}
		{#if count}
			<p class="text-right font-mono text-xs text-text-muted" role="status">{count}</p>
		{/if}
		<Table
			{columns}
			rows={visible}
			{rowKey}
			{rowHref}
			{caption}
			{sort}
			onsort={sortBy}
			{loading}
			{cell}
		/>
		<p class="sr-only" role="status">{announcement}</p>
		{#if pageSize && pages > 1}
			<div class="flex items-center justify-between text-[12px] text-text-muted">
				<span>
					{m.datatable_showing({
						shown: visible.length,
						total: ordered.length
					})}
				</span>
				<div class="flex items-center gap-2">
					<Button size="sm" disabled={current <= 1} onclick={() => (page = current - 1)}>
						{m.datatable_previous()}
					</Button>
					<span>{m.datatable_page_of({ page: current, pages })}</span>
					<Button size="sm" disabled={current >= pages} onclick={() => (page = current + 1)}>
						{m.datatable_next()}
					</Button>
				</div>
			</div>
		{/if}
		{#if hasMore}
			<div class="flex justify-center">
				<Button
					size="sm"
					onclick={() => onloadmore?.()}
					disabled={loading || loadingMore}
					loading={loading || loadingMore}
				>
					{m.datatable_load_more()}
				</Button>
			</div>
		{/if}
	{/if}
</div>
