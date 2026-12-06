<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import SearchIcon from '@lucide/svelte/icons/search';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { browser } from '$app/env';
	import PanelResizer from '#lib/ui/PanelResizer.svelte';
	import { loadWidth } from '#lib/ui/panelWidth.js';
	import DataSourceTree from '#lib/components/DataSourceTree.svelte';
	import TableDetail from '#lib/components/TableDetail.svelte';
	import PopularTables from '#lib/metadata/PopularTables.svelte';
	import StarredTables from '#lib/metadata/StarredTables.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import { selection } from '#lib/stores/selection.svelte.js';
	import { findTable, loadCatalogs, type TableRef } from '#lib/metadata/client.js';
	import { parseSearchFilters } from '#lib/metadata/searchFilters.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { assistantUi } from '#lib/assistant/ui.svelte.js';

	let selectedTable = $state<TableRef | null>(null);
	// The open table can be shared with the assistant, if the person chooses (#1271).
	$effect(() => {
		const table = selectedTable;
		return assistantUi.provide(
			'data',
			table
				? [
						{
							kind: 'table',
							id: table.tableId,
							label: [table.catalogName, ...table.namespace, table.tableName].join('.')
						}
					]
				: []
		);
	});
	// The catalog tree can be widened for long names (#468).
	const TREE = { min: 240, max: 640, initial: 320 };
	let treeWidth = $state(browser ? loadWidth('data-tree', TREE) : TREE.initial);
	let search = $state('');
	const parsedSearch = $derived(parseSearchFilters(search));
	let tree = $state<DataSourceTree | null>(null);

	// A deep link (?catalog=<id>&ns=&table=) restores the table it names in
	// that catalog, revealed in the tree; it never falls back to another one.
	type LinkState = 'idle' | 'resolving' | 'missing' | 'error';
	let linkState = $state<LinkState>('idle');
	let linkError = $state('');

	async function restoreLink() {
		const catalogParam = selection.catalog;
		const ns = selection.ns;
		const table = selection.table;
		if (!catalogParam || !tree) return;
		linkState = 'resolving';
		linkError = '';
		try {
			await workspaceStore.load();
			const ws = workspaceStore.current?.id;
			if (!ws) {
				linkState = 'idle';
				return;
			}
			// Links written before #455 carry the catalog name.
			const catalogs = await loadCatalogs(ws);
			const catalog =
				catalogs.find((item) => item.id === catalogParam) ??
				catalogs.find((item) => item.name === catalogParam);
			if (!catalog) {
				linkState = table ? 'missing' : 'idle';
				return;
			}
			if (!table) {
				await tree.revealCatalog(catalog.id);
				linkState = 'idle';
				return;
			}
			const tableId = await findTable(ws, catalog.id, ns, table);
			if (!tableId) {
				linkState = 'missing';
				return;
			}
			await tree.revealTable(catalog.id, ns, { id: tableId, name: table });
			linkState = 'idle';
		} catch (e) {
			linkError = apiErrorMessage(e);
			linkState = 'error';
		}
	}

	onMount(() => {
		if (!selectedTable) void restoreLink();
	});

	function select(table: TableRef | null, tab?: string) {
		selectedTable = table;
		linkState = 'idle';
		// A table picked by hand is opened without a column target.
		const sameTable =
			!!table &&
			table.catalogId === selection.catalog &&
			table.tableName === selection.table &&
			table.namespace.join('.') === selection.ns.join('.');
		const column = sameTable ? selection.column : '';
		void selection.set({
			catalog: table?.catalogId ?? '',
			ns: table?.namespace ?? [],
			table: table?.tableName ?? '',
			column,
			// A section asked for by the table menu (#1331); otherwise the one open stays.
			...(tab ? { tab } : {})
		});
	}
</script>

<div class="panel-split">
	<aside
		class="flex shrink-0 flex-col overflow-hidden rounded-[var(--radius)] border border-border bg-bg-panel shadow-sm"
		style:width="{treeWidth}px"
	>
		<div class="border-b border-border px-3 py-2">
			<div
				class="flex items-center gap-1.5 rounded-md border border-border bg-bg-toolbar px-2 py-1 focus-within:border-primary"
			>
				<SearchIcon class="h-3 w-3 shrink-0 text-text-muted" />
				<input
					type="text"
					placeholder={m.data_search_tables_and_columns_2()}
					aria-label={m.data_search_tables_and_columns()}
					bind:value={search}
					onkeydown={(event) => tree?.handleSearchKey(event)}
					{...tree?.comboboxAttrs()}
					class="w-full border-none bg-transparent text-xs text-text-main outline-none placeholder:text-text-muted"
				/>
			</div>
			{#if parsedSearch.kind || parsedSearch.tags.length > 0 || parsedSearch.certified != null || parsedSearch.namespace?.length}
				<div class="mt-1.5 flex flex-wrap gap-1">
					{#if parsedSearch.kind}
						<span
							class="rounded-full border border-border bg-bg-toolbar px-2 py-0.5 text-[10px] text-text-muted"
						>
							{m.data_search_filter_type({ value: parsedSearch.kind })}
						</span>
					{/if}
					{#each parsedSearch.tags as tag (tag)}
						<span
							class="rounded-full border border-border bg-bg-toolbar px-2 py-0.5 text-[10px] text-text-muted"
						>
							{m.data_search_filter_tag({ value: tag })}
						</span>
					{/each}
					{#if parsedSearch.certified != null}
						<span
							class="rounded-full border border-border bg-bg-toolbar px-2 py-0.5 text-[10px] text-text-muted"
						>
							{m.data_search_filter_certified({
								value: parsedSearch.certified ? m.engines_detail_yes() : m.engines_detail_no()
							})}
						</span>
					{/if}
					{#if parsedSearch.namespace}
						<span
							class="rounded-full border border-border bg-bg-toolbar px-2 py-0.5 text-[10px] text-text-muted"
						>
							{m.data_search_filter_namespace({ value: parsedSearch.namespace.join('.') })}
						</span>
					{/if}
				</div>
			{/if}
		</div>
		<DataSourceTree bind:this={tree} onSelectTable={select} bind:search />
	</aside>
	<PanelResizer
		bind:value={treeWidth}
		bounds={TREE}
		side="left"
		storageKey="data-tree"
		label={m.ui_panelresizer_resize_tree()}
	/>

	<section
		class="flex min-w-0 flex-1 flex-col overflow-hidden rounded-[var(--radius)] border border-border bg-bg-panel shadow-sm"
	>
		{#if selectedTable}
			<TableDetail
				table={selectedTable}
				focusColumn={selection.column}
				tab={selection.tab}
				ontabchange={(tab) => void selection.set({ tab })}
			/>
		{:else if linkState === 'resolving'}
			<div class="space-y-2 p-4" role="status" aria-label={m.data_opening_the_linked_table()}>
				<Skeleton class="h-5 w-1/3" />
				<Skeleton class="h-4 w-2/3" />
			</div>
		{:else if linkState === 'missing'}
			<EmptyState
				title={m.data_table_not_found()}
				description={m.data_table_not_found_description({
					table: [...selection.ns, selection.table].join('.')
				})}
			/>
		{:else if linkState === 'error'}
			<ErrorState
				title={m.data_could_not_open_the_linked_table()}
				message={linkError}
				onretry={restoreLink}
			/>
		{:else}
			<div class="mx-auto flex min-h-0 w-full max-w-2xl flex-1 flex-col gap-4 overflow-y-auto p-6">
				<StarredTables
					onselect={(catalogId, namespace, tableId, name) =>
						void tree?.revealTable(catalogId, namespace, { id: tableId, name })}
				/>
				<PopularTables
					onselect={(catalogId, namespace, tableId, name) =>
						void tree?.revealTable(catalogId, namespace, { id: tableId, name })}
				/>
			</div>
		{/if}
	</section>
</div>
