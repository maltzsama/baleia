<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import FavoriteButton from '#lib/favorites/FavoriteButton.svelte';
	import { favoritePath } from '#lib/favorites/links.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { favorites } from '#lib/stores/favorites.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';

	const workspace = $derived(workspaceStore.current);
	const workspaceId = $derived(workspace?.id ?? '');
	const items = $derived(favorites.list(workspaceId));
	const favoritesStatus = $derived(favorites.status(workspaceId));

	$effect(() => {
		const id = workspaceId;
		if (id && authStore.user?.id) untrack(() => favorites.ensure(id));
	});
</script>

<div class="min-w-0 flex-1 overflow-y-auto p-7">
	<section class="w-full" aria-labelledby="favorites-title">
		<header class="mb-5">
			<h1 id="favorites-title" class="text-xl font-semibold tracking-[-0.3px]">
				{m.favorites_title()}
			</h1>
			{#if workspace}
				<p class="mt-1 text-[13px] text-text-muted">
					{m.favorites_subtitle({ workspace: workspace.name })}
				</p>
			{/if}
		</header>
		{#if !workspace}
			<EmptyState title={m.favorites_no_workspace()} />
		{:else if favoritesStatus === 'error'}
			<ErrorState
				title={m.favorites_could_not_load()}
				message={favorites.error(workspaceId)}
				onretry={() => void favorites.load(workspaceId)}
			/>
		{:else if favoritesStatus !== 'ready'}
			<div class="space-y-2" role="status" aria-label={m.favorites_loading()}>
				<Skeleton class="h-8 w-full" />
				<Skeleton class="h-8 w-2/3" />
			</div>
		{:else if items.length === 0}
			<EmptyState title={m.favorites_empty_title()} description={m.favorites_empty_description()} />
		{:else}
			<ul class="flex flex-col gap-1">
				{#each items as item (`${item.kind}:${item.resource_id}`)}
					<li
						class="flex items-center gap-2 rounded-md border border-border bg-bg-panel px-3 py-1.5"
					>
						<FavoriteButton {workspaceId} kind={item.kind} id={item.resource_id} name={item.name} />
						<a
							class="min-w-0 flex-1 truncate text-xs font-medium hover:underline"
							href={resolve(favoritePath(workspaceId, item) as '/')}
						>
							{item.name}
						</a>
						<span class="text-[10px] text-text-muted">
							{item.kind === 'saved_query'
								? m.favorites_kind_saved_query()
								: m.favorites_kind_table()}
						</span>
					</li>
				{/each}
			</ul>
		{/if}
	</section>
</div>
