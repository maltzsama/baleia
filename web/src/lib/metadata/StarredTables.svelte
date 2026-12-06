<script lang="ts">
	import Table2Icon from '@lucide/svelte/icons/table-2';
	import { m } from '#lib/paraglide/messages.js';
	import FavoriteButton from '#lib/favorites/FavoriteButton.svelte';
	import { loadCatalogs } from '#lib/metadata/client.js';
	import { favorites } from '#lib/stores/favorites.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import ErrorState from '#lib/ui/ErrorState.svelte';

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

	// The favorite carries the catalog id; the row shows its name so a table is
	// never mistaken for a same-named one in another catalog.
	let catalogNames = $state<Record<string, string>>({});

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
</script>

{#if status === 'error'}
	<ErrorState
		title={m.favorites_could_not_load()}
		message={favorites.error(workspaceId)}
		onretry={() => void favorites.load(workspaceId)}
	/>
{:else if status === 'ready' && items.length > 0}
	<section aria-label={m.data_starred_tables()} class="flex flex-col gap-2">
		<div>
			<h2 class="text-sm font-semibold">{m.data_starred_tables()}</h2>
			<p class="text-[11px] text-text-muted">{m.data_starred_tables_description()}</p>
		</div>
		<ul class="flex flex-col gap-1">
			{#each items as item (`${item.kind}:${item.resource_id}`)}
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
				</li>
			{/each}
		</ul>
	</section>
{/if}
