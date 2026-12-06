<script lang="ts">
	import Table2Icon from '@lucide/svelte/icons/table-2';
	import { page } from '$app/state';
	import { m } from '#lib/paraglide/messages.js';
	import FavoriteButton from '#lib/favorites/FavoriteButton.svelte';
	import { favoritePath } from '#lib/favorites/links.js';
	import { loadCatalogs } from '#lib/metadata/client.js';
	import { favorites } from '#lib/stores/favorites.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';

	let {
		onselect
	}: {
		onselect: (catalogId: string, namespace: string[], tableId: string, name: string) => void;
	} = $props();

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	// Starred tables are a personal list: the star on a table's header keeps it
	// here, and it drops out the moment it is unstarred.
	const status = $derived(favorites.status(workspaceId));
	const items = $derived(favorites.list(workspaceId).filter((item) => item.kind === 'table'));
	// Workspace discovery finished without one: not empty, and not something that retries itself.
	const noWorkspace = $derived(!workspaceId && !workspaceStore.loading);

	// The favorite carries the catalog id; the row shows its name so a table is
	// never mistaken for a same-named one in another catalog.
	let catalogNames = $state<Record<string, string>>({});
	let filter = $state('');
	let sort = $state<'recent' | 'name'>('recent');
	const needle = $derived(filter.trim().toLowerCase());

	$effect(() => {
		const ws = workspaceId;
		if (ws) favorites.ensure(ws);
	});

	$effect(() => {
		const ws = workspaceId;
		if (!ws || items.length === 0) return;
		let cancelled = false;
		void loadCatalogs(ws)
			.then((catalogs) => {
				if (cancelled) return;
				const names: Record<string, string> = {};
				for (const catalog of catalogs) names[catalog.id] = catalog.name;
				catalogNames = names;
			})
			.catch(() => {
				// A failed catalog read only leaves the id showing; the row still opens.
			});
		return () => {
			cancelled = true;
		};
	});

	function pathOf(item: (typeof items)[number]): string {
		const catalog = item.catalog_id ? (catalogNames[item.catalog_id] ?? '') : '';
		return [catalog, ...(item.namespace ?? []), item.name].filter(Boolean).join('.');
	}

	function hrefOf(item: (typeof items)[number]): string {
		return new URL(favoritePath(workspaceId, item), page.url.origin).toString();
	}

	// The list is small (at most 100), so the filter and the order are local.
	const shown = $derived(
		[...items]
			.filter((item) => !needle || pathOf(item).toLowerCase().includes(needle))
			.sort((a, b) =>
				sort === 'name'
					? pathOf(a).localeCompare(pathOf(b))
					: Date.parse(b.created_at) - Date.parse(a.created_at)
			)
	);
</script>

{#if noWorkspace}
	<ErrorState
		title={m.data_starred_tables()}
		message={m.data_starred_tables_no_workspace()}
		onretry={() => void workspaceStore.load()}
	/>
{:else if status === 'error'}
	<ErrorState
		title={m.favorites_could_not_load()}
		message={favorites.error(workspaceId) || m.favorites_could_not_load()}
		onretry={() => void favorites.load(workspaceId)}
	/>
{:else if status !== 'ready'}
	<div class="space-y-2" role="status" aria-label={m.favorites_loading()}>
		<Skeleton class="h-8 w-full" />
		<Skeleton class="h-8 w-2/3" />
	</div>
{:else}
	<section aria-label={m.data_starred_tables()} class="flex flex-col gap-2">
		<div>
			<h2 class="text-sm font-semibold">
				{m.data_starred_tables()} <span class="text-text-muted">({items.length})</span>
			</h2>
			<p class="text-[11px] text-text-muted">
				{items.length > 0 ? m.data_starred_tables_description() : m.data_starred_tables_empty()}
			</p>
		</div>
		{#if items.length > 1 || filter.trim() !== ''}
			<div class="flex flex-wrap items-center gap-2">
				<input
					type="search"
					aria-label={m.data_starred_tables_filter()}
					placeholder={m.data_starred_tables_filter()}
					bind:value={filter}
					class="min-w-40 flex-1 rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
				/>
				<select
					aria-label={m.data_starred_tables_sort()}
					bind:value={sort}
					class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
				>
					<option value="recent">{m.data_starred_tables_sort_recent()}</option>
					<option value="name">{m.data_starred_tables_sort_name()}</option>
				</select>
			</div>
		{/if}
		{#if shown.length === 0 && items.length > 0}
			<p class="px-1 py-2 text-[11px] text-text-muted">{m.data_starred_tables_no_match()}</p>
		{:else}
			<ul class="flex flex-col gap-1">
				{#each shown as item (`${item.kind}:${item.resource_id}`)}
					<li class="flex items-center gap-1 rounded-md border border-border px-2 py-2 text-xs">
						<FavoriteButton {workspaceId} kind="table" id={item.resource_id} name={item.name} />
						<button
							type="button"
							class="flex min-w-0 flex-1 items-center gap-2 text-left hover:text-primary"
							onclick={() =>
								onselect(item.catalog_id ?? '', item.namespace ?? [], item.resource_id, item.name)}
						>
							<Table2Icon class="h-3.5 w-3.5 shrink-0 text-text-muted" aria-hidden="true" />
							<span class="truncate font-mono">{pathOf(item)}</span>
						</button>
						<CopyButton value={hrefOf(item)} label={pathOf(item)} text={m.common_copy_link()} />
					</li>
				{/each}
			</ul>
		{/if}
	</section>
{/if}
