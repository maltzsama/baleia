<script lang="ts">
	import ArrowDownIcon from '@lucide/svelte/icons/arrow-down';
	import ArrowUpIcon from '@lucide/svelte/icons/arrow-up';
	import ArrowUpDownIcon from '@lucide/svelte/icons/arrow-up-down';
	import { m } from '#lib/paraglide/messages.js';
	import type { Snippet } from 'svelte';
	import Skeleton from './Skeleton.svelte';

	type Column = {
		key: string;
		label: string;
		sortable?: boolean;
		align?: 'left' | 'right';
		class?: string;
		/** The cell that names the row: it is the real link when the table has `rowHref`. */
		primary?: boolean;
		/** A column of row actions has no visible title; it still has an accessible one. */
		hideLabel?: boolean;
	};
	type Row = Record<string, unknown>;
	type Sort = { key: string; direction: 'asc' | 'desc' };

	let {
		columns,
		rows,
		rowKey,
		rowHref,
		sort,
		onsort,
		loading = false,
		caption,
		empty,
		cell
	}: {
		columns: Column[];
		rows: Row[];
		rowKey: (row: Row) => string;
		rowHref?: (row: Row) => string;
		sort?: Sort;
		onsort?: (key: string) => void;
		loading?: boolean;
		/** Names the table for a screen reader. */
		caption?: string;
		empty?: Snippet;
		cell?: Snippet<[Row, Column]>;
	} = $props();

	// The cell that carries the row's link: the one marked primary, else the first.
	const primaryKey = $derived((columns.find((column) => column.primary) ?? columns[0])?.key);

	function headerClass(column: Column): string {
		return `sticky top-0 z-[1] border-b border-border bg-bg-toolbar px-3.5 py-2 text-[11px] font-semibold uppercase text-text-muted ${
			column.align === 'right' ? 'text-right' : 'text-left'
		} ${column.class ?? ''}`;
	}

	function cellClass(column: Column): string {
		return `border-b border-border px-3.5 py-2 text-xs ${
			column.align === 'right' ? 'text-right' : 'text-left'
		}`;
	}

	function ariaSort(column: Column): 'ascending' | 'descending' | 'none' | undefined {
		if (!column.sortable || !onsort) return undefined;
		if (sort?.key !== column.key) return 'none';
		return sort.direction === 'asc' ? 'ascending' : 'descending';
	}
</script>

<div class="overflow-auto rounded-lg border border-border bg-bg-panel">
	<table class="w-full border-separate border-spacing-0" aria-busy={loading}>
		{#if caption}<caption class="sr-only">{caption}</caption>{/if}
		<thead>
			<tr>
				{#each columns as column (column.key)}
					<th scope="col" class={headerClass(column)} aria-sort={ariaSort(column)}>
						{#if column.sortable && onsort}
							<button
								type="button"
								class="inline-flex items-center gap-1 rounded font-semibold uppercase transition-colors hover:text-text-main focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
								onclick={() => onsort?.(column.key)}
							>
								{column.label}
								{#if sort?.key === column.key}
									{#if sort.direction === 'asc'}
										<ArrowUpIcon class="h-3 w-3" aria-hidden="true" />
									{:else}
										<ArrowDownIcon class="h-3 w-3" aria-hidden="true" />
									{/if}
								{:else}
									<ArrowUpDownIcon class="h-3 w-3 opacity-40" aria-hidden="true" />
								{/if}
							</button>
						{:else if column.hideLabel}
							<span class="sr-only">{column.label}</span>
						{:else}
							{column.label}
						{/if}
					</th>
				{/each}
			</tr>
		</thead>
		<tbody>
			{#if loading}
				{#each [0, 1, 2] as placeholder (placeholder)}
					<tr aria-hidden="true">
						{#each columns as column (column.key)}
							<td class={cellClass(column)}><Skeleton height="1rem" /></td>
						{/each}
					</tr>
				{/each}
				<tr class="sr-only">
					<td colspan={columns.length}><span role="status">{m.common_loading_2()}</span></td>
				</tr>
			{:else if rows.length === 0}
				<tr>
					<td colspan={columns.length} class="px-3.5 py-8 text-center text-xs text-text-muted">
						{#if empty}
							{@render empty()}
						{:else}
							{m.table_no_rows()}
						{/if}
					</td>
				</tr>
			{:else}
				{#each rows as row (rowKey(row))}
					<tr class="hover:[&>td]:bg-bg-toolbar">
						{#each columns as column (column.key)}
							<td class={cellClass(column)}>
								{#if rowHref && column.key === primaryKey}
									<!-- The row's main item is a real link: it opens in a new tab and a
									     screen reader lists it as one (#1267). -->
									<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -- href supplied by the caller (#105) -->
									<a class="font-medium text-primary hover:underline" href={rowHref(row)}>
										{#if cell}
											{@render cell(row, column)}
										{:else}
											{String(row[column.key] ?? '')}
										{/if}
									</a>
								{:else if cell}
									{@render cell(row, column)}
								{:else}
									{String(row[column.key] ?? '')}
								{/if}
							</td>
						{/each}
					</tr>
				{/each}
			{/if}
		</tbody>
	</table>
</div>
