<script lang="ts">
	import { untrack } from 'svelte';
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import EllipsisVerticalIcon from '@lucide/svelte/icons/ellipsis-vertical';
	import FileIcon from '@lucide/svelte/icons/file';
	import LockIcon from '@lucide/svelte/icons/lock';
	import StarIcon from '@lucide/svelte/icons/star';
	import { m } from '#lib/paraglide/messages.js';
	import { editor } from '#lib/stores/editor.svelte.js';
	import { savedQueries, type SavedQuery, type Space } from '#lib/stores/savedQueries.svelte.js';
	import { favorites } from '#lib/stores/favorites.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import FavoriteButton from '#lib/favorites/FavoriteButton.svelte';
	import { mayCreateRetriever, startRetrieverFromQuery } from '#lib/retrievers/start.js';
	import MoveToSpaceDialog from './MoveToSpaceDialog.svelte';
	import SpaceAccessDialog from './SpaceAccessDialog.svelte';
	import SpaceDialog from './SpaceDialog.svelte';

	let { search = '' }: { search?: string } = $props();

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const spaces = $derived(savedQueries.spaces);
	const needle = $derived(search.trim().toLowerCase());
	const searching = $derived(needle !== '');
	// Starred queries are pinned above their spaces; a search still finds every
	// query where it lives, so the section steps aside and the tree shows them all.
	const starredIds = $derived(
		new Set(
			favorites
				.list(workspaceId)
				.filter((item) => item.kind === 'saved_query')
				.map((item) => item.resource_id)
		)
	);
	const starredQueries = $derived(savedQueries.list.filter((q) => starredIds.has(q.id)));
	/** The saved queries of a space that the search keeps (all of them without one). */
	function visibleIn(spaceId: string): SavedQuery[] {
		const all = savedQueries.queriesIn(spaceId);
		// A favorite lives in the Starred section, not repeated under its space.
		const pool = searching ? all : all.filter((q) => !starredIds.has(q.id));
		if (!searching) return pool;
		return pool.filter(
			(q) => q.name.toLowerCase().includes(needle) || q.slug.toLowerCase().includes(needle)
		);
	}
	/**
	 * Whether a space's section is shown: it has queries left after the starred
	 * ones moved up, it is truly empty, or a search is running. A space whose
	 * queries are all starred is hidden, so it never reads as empty with a count.
	 */
	function showSpace(spaceId: string): boolean {
		const visible = visibleIn(spaceId).length;
		if (searching) return visible > 0 || !hasQueries;
		return visible > 0 || savedQueries.queriesIn(spaceId).length === 0;
	}
	// Searching with saved queries to search: spaces without a match leave the list.
	const hasQueries = $derived(spaces.some((space) => savedQueries.queriesIn(space.id).length > 0));
	const noMatch = $derived(
		searching && hasQueries && !spaces.some((s) => visibleIn(s.id).length > 0)
	);
	const loading = $derived(savedQueries.loading);
	const loadError = $derived(savedQueries.error);
	const canCreateSpace = $derived(
		!!workspaceStore.current?.allowed_actions?.includes('create_space')
	);

	let actionError = $state('');
	let collapsed = $state<Record<string, boolean>>({});
	let menuOpen = $state<string | null>(null);
	let renameId = $state<string | null>(null);
	let renameValue = $state('');

	let spaceDialogOpen = $state(false);
	let editingSpace = $state<Space | null>(null);
	let accessSpace = $state<Space | null>(null);
	let accessSpaceOpen = $state(false);
	let movingQuery = $state<SavedQuery | null>(null);
	let movingQueryOpen = $state(false);
	let deletingQuery = $state<SavedQuery | null>(null);
	let deleteQueryOpen = $state(false);
	let deletingSpace = $state<Space | null>(null);
	let deleteSpaceOpen = $state(false);
	let menuRoot: HTMLDivElement | undefined = $state();

	$effect(() => {
		if (workspaceId) void savedQueries.reload(workspaceId);
	});

	// The favorites are read on their own: the starred section must not tie the
	// content reload to the favorites store's state.
	$effect(() => {
		const ws = workspaceId;
		if (ws) untrack(() => favorites.ensure(ws));
	});

	$effect(() => {
		if (!menuOpen) return;
		function onKey(event: KeyboardEvent) {
			if (event.key === 'Escape') menuOpen = null;
		}
		function onClick(event: MouseEvent) {
			if (menuRoot && !menuRoot.contains(event.target as Node)) menuOpen = null;
		}
		document.addEventListener('keydown', onKey);
		document.addEventListener('click', onClick);
		return () => {
			document.removeEventListener('keydown', onKey);
			document.removeEventListener('click', onClick);
		};
	});

	function toggle(spaceId: string) {
		collapsed = { ...collapsed, [spaceId]: !collapsed[spaceId] };
	}

	function openQuery(q: SavedQuery) {
		editor.openSavedQuery(q, !savedQueries.canEdit(q.space_id));
	}

	async function renameQuery(q: SavedQuery) {
		const res = await savedQueries.renameQuery(q, renameValue.trim());
		if (res.error) {
			actionError = res.error;
			return;
		}
		actionError = '';
		renameId = null;
	}

	function startRename(q: SavedQuery) {
		renameId = q.id;
		renameValue = q.name;
		menuOpen = null;
	}

	async function deleteQuery() {
		if (!deletingQuery) return;
		const res = await savedQueries.deleteQuery(deletingQuery);
		if (res.error) throw new Error(res.error);
		deletingQuery = null;
		menuOpen = null;
	}

	async function deleteSpace() {
		if (!deletingSpace) return;
		const res = await savedQueries.deleteSpace(deletingSpace.id, true);
		if (res.error) throw new Error(res.error);
		deletingSpace = null;
		menuOpen = null;
	}

	function focusOnMount(node: HTMLInputElement) {
		node.focus();
	}

	function startSpaceCreate() {
		editingSpace = null;
		spaceDialogOpen = true;
	}

	function startSpaceRename(space: Space) {
		editingSpace = space;
		spaceDialogOpen = true;
		menuOpen = null;
	}
</script>

<div class="flex min-h-0 flex-1 flex-col" bind:this={menuRoot}>
	<div class="flex items-center gap-2 border-b border-border px-2 py-1.5">
		<span class="flex-1 text-[10px] font-bold tracking-wide text-text-muted uppercase">
			{m.common_content()}
		</span>
		{#if canCreateSpace}
			<Button variant="ghost" size="sm" onclick={startSpaceCreate}>
				{m.components_savedquerieslist_space()}
			</Button>
		{/if}
	</div>
	{#if actionError}
		<p
			class="border-b border-danger/30 bg-danger/5 px-2 py-1.5 text-[11px] text-danger"
			role="alert"
		>
			{actionError}
		</p>
	{/if}

	<div class="flex-1 overflow-y-auto px-1.5 pt-1.5 pb-2">
		{#if loading}
			<p class="px-2 py-4 text-xs text-text-muted">{m.common_loading()}</p>
		{:else if loadError}
			<div class="p-2">
				<ErrorState
					title={m.components_savedquerieslist_could_not_load()}
					message={loadError}
					onretry={() => savedQueries.reload(workspaceId)}
				/>
			</div>
		{:else if spaces.length === 0}
			<p class="px-2 py-6 text-center text-xs text-text-muted">
				{m.components_savedquerieslist_no_spaces_yet()}
			</p>
		{:else if noMatch}
			<p class="px-2 py-6 text-center text-xs text-text-muted" role="status">
				{m.components_savedquerieslist_no_match({ search: search.trim() })}
			</p>
		{:else}
			{#if !searching && starredQueries.length > 0}
				<section class="mb-2" aria-label={m.components_savedquerieslist_starred()}>
					<div class="flex items-center gap-1 px-2 py-1">
						<StarIcon class="h-3 w-3 text-primary" aria-hidden="true" />
						<span class="truncate text-xs font-semibold">
							{m.components_savedquerieslist_starred()}
						</span>
						<span class="ml-auto text-[10px] text-text-muted">{starredQueries.length}</span>
					</div>
					{#each starredQueries as q (q.id)}
						<div class="group relative">
							<button
								class="mb-px flex w-full items-center gap-2 rounded-md border-none bg-none px-2 py-1.5 pl-6 pr-9 text-left text-inherit hover:bg-slate-100 dark:hover:bg-[#1c2128]"
								onclick={() => openQuery(q)}
							>
								<FileIcon class="h-3.5 w-3.5 shrink-0 text-text-muted" />
								<div class="min-w-0 flex-1">
									<div class="overflow-hidden text-ellipsis whitespace-nowrap text-xs font-medium">
										{q.name}
									</div>
									<div class="mt-px text-[10px] text-text-muted">
										{savedQueries.space(q.space_id)?.name ?? ''}
									</div>
								</div>
							</button>
							<FavoriteButton
								{workspaceId}
								kind="saved_query"
								id={q.id}
								name={q.name}
								class="absolute right-1 top-1 h-5 w-5"
							/>
						</div>
					{/each}
				</section>
			{/if}
			{#each spaces as space (space.id)}
				{@const spaceQueries = visibleIn(space.id)}
				{#if showSpace(space.id)}
					{@const editable = savedQueries.canEdit(space.id)}
					<section class="mb-1.5">
						<div class="group relative flex items-center gap-1">
							<button
								class="flex min-w-0 flex-1 items-center gap-1.5 rounded-md border-none bg-none px-2 py-1.5 text-left text-inherit hover:bg-slate-100 dark:hover:bg-[#1c2128]"
								onclick={() => toggle(space.id)}
								aria-expanded={searching || !collapsed[space.id]}
							>
								<ChevronDownIcon
									class="h-3 w-3 shrink-0 text-text-muted transition-transform {collapsed[
										space.id
									] && !searching
										? '-rotate-90'
										: ''}"
								/>
								<span class="truncate text-xs font-semibold">{space.name}</span>
								{#if space.is_default}<Badge>{m.components_savedquerieslist_default()}</Badge>{/if}
								{#if space.visibility === 'restricted'}
									<LockIcon
										class="h-3 w-3 shrink-0 text-text-muted"
										aria-label={m.components_savedquerieslist_restricted()}
									/>
								{/if}
								<span class="ml-auto text-[10px] text-text-muted">{spaceQueries.length}</span>
								{#if !editable}
									<LockIcon
										class="h-3 w-3 text-text-muted"
										aria-label={m.components_savedquerieslist_read_only()}
									/>
								{/if}
							</button>
							{#if savedQueries.canManage(space.id)}
								<button
									class="flex h-5 w-5 items-center justify-center rounded border-none bg-none text-text-muted opacity-0 group-hover:opacity-100 hover:bg-border hover:text-text-main"
									onclick={(e) => {
										e.stopPropagation();
										menuOpen = menuOpen === space.id ? null : space.id;
									}}
									aria-label={m.components_savedquerieslist_manage({ name: space.name })}
								>
									<EllipsisVerticalIcon class="h-3 w-3" />
								</button>
								{#if menuOpen === space.id}
									<div
										class="absolute right-0 top-7 z-50 min-w-[120px] overflow-hidden rounded-lg border border-border bg-bg-panel shadow-[0_8px_24px_rgba(0,0,0,.1)]"
									>
										<button
											class="flex w-full items-center gap-2 border-none bg-none px-3 py-[7px] text-left text-xs font-medium text-text-main hover:bg-slate-50 dark:hover:bg-[#1c2128]"
											onclick={() => startSpaceRename(space)}
										>
											{m.components_savedquerieslist_rename()}
										</button>
										<button
											class="flex w-full items-center gap-2 border-none bg-none px-3 py-[7px] text-left text-xs font-medium text-text-main hover:bg-slate-50 dark:hover:bg-[#1c2128]"
											onclick={() => {
												accessSpace = space;
												accessSpaceOpen = true;
												menuOpen = null;
											}}
										>
											{m.components_savedquerieslist_access()}
										</button>
										{#if !space.is_default}
											<button
												class="flex w-full items-center gap-2 border-none bg-none px-3 py-[7px] text-left text-xs font-medium text-red-600 hover:bg-red-50 dark:hover:bg-[#1f0f0f]"
												onclick={() => {
													deletingSpace = space;
													deleteSpaceOpen = true;
													menuOpen = null;
												}}
											>
												{m.components_savedquerieslist_delete()}
											</button>
										{/if}
									</div>
								{/if}
							{/if}
						</div>

						{#if searching || !collapsed[space.id]}
							{#if spaceQueries.length === 0}
								<p class="px-5 py-2 text-[11px] text-text-muted">
									{m.components_savedquerieslist_no_saved_queries()}
								</p>
							{:else}
								{#each spaceQueries as q (q.id)}
									{@const canEdit = savedQueries.canEdit(space.id)}
									<div class="group relative">
										<button
											class="mb-px flex w-full items-center gap-2 rounded-md border-none bg-none px-2 py-1.5 pl-6 pr-12 text-left text-inherit hover:bg-slate-100 dark:hover:bg-[#1c2128]"
											onclick={() => openQuery(q)}
										>
											<FileIcon class="h-3.5 w-3.5 shrink-0 text-text-muted" />
											<div class="min-w-0 flex-1">
												{#if renameId === q.id}
													<input
														class="h-6 w-full rounded border border-primary bg-bg-toolbar px-1.5 text-xs outline-none"
														type="text"
														bind:value={renameValue}
														aria-label={m.components_savedquerieslist_rename_2({ name: q.name })}
														onkeydown={(e) => e.key === 'Enter' && void renameQuery(q)}
														onblur={() => (renameId = null)}
														use:focusOnMount
													/>
												{:else}
													<div
														class="overflow-hidden text-ellipsis whitespace-nowrap text-xs font-medium"
													>
														{q.name}
													</div>
													<div class="mt-px text-[10px] text-text-muted">
														{q.sql.substring(0, 40)}{q.sql.length > 40 ? '...' : ''}
													</div>
												{/if}
											</div>
											{#if !canEdit}
												<LockIcon
													class="h-3 w-3 text-text-muted"
													aria-label={m.components_savedquerieslist_read_only()}
												/>
											{/if}
										</button>
										<FavoriteButton
											{workspaceId}
											kind="saved_query"
											id={q.id}
											name={q.name}
											class="absolute top-1 h-5 w-5 {canEdit || mayCreateRetriever()
												? 'right-6'
												: 'right-0'}"
										/>
										{#if canEdit || mayCreateRetriever()}
											<button
												class="absolute right-0 top-1 flex h-5 w-5 items-center justify-center rounded border-none bg-none text-text-muted opacity-0 group-hover:opacity-100 hover:bg-border hover:text-text-main"
												onclick={(e) => {
													e.stopPropagation();
													menuOpen = menuOpen === q.id ? null : q.id;
												}}
												aria-label={m.components_savedquerieslist_actions_for({ name: q.name })}
											>
												<EllipsisVerticalIcon class="h-3 w-3" />
											</button>
											{#if menuOpen === q.id}
												<div
													class="absolute right-0 top-7 z-50 min-w-[130px] overflow-hidden rounded-lg border border-border bg-bg-panel shadow-[0_8px_24px_rgba(0,0,0,.1)]"
												>
													{#if canEdit}
														<button
															class="flex w-full items-center gap-2 border-none bg-none px-3 py-[7px] text-left text-xs font-medium text-text-main hover:bg-slate-50 dark:hover:bg-[#1c2128]"
															onclick={() => startRename(q)}
														>
															{m.components_savedquerieslist_rename()}
														</button>
													{/if}
													{#if mayCreateRetriever()}
														<button
															class="flex w-full items-center gap-2 border-none bg-none px-3 py-[7px] text-left text-xs font-medium text-text-main hover:bg-slate-50 dark:hover:bg-[#1c2128]"
															onclick={() => {
																menuOpen = null;
																void startRetrieverFromQuery(workspaceId, q);
															}}
														>
															{m.retrievers_create_from_query()}
														</button>
													{/if}
													{#if canEdit && spaces.length > 1}
														<button
															class="flex w-full items-center gap-2 border-none bg-none px-3 py-[7px] text-left text-xs font-medium text-text-main hover:bg-slate-50 dark:hover:bg-[#1c2128]"
															onclick={() => {
																movingQuery = q;
																movingQueryOpen = true;
																menuOpen = null;
															}}
														>
															{m.components_savedquerieslist_move_to_space()}
														</button>
													{/if}
													{#if canEdit}
														<button
															class="flex w-full items-center gap-2 border-none bg-none px-3 py-[7px] text-left text-xs font-medium text-red-600 hover:bg-red-50 dark:hover:bg-[#1f0f0f]"
															onclick={() => {
																deletingQuery = q;
																deleteQueryOpen = true;
																menuOpen = null;
															}}
														>
															{m.components_savedquerieslist_delete()}
														</button>
													{/if}
												</div>
											{/if}
										{/if}
									</div>
								{/each}
							{/if}
						{/if}
					</section>
				{/if}
			{/each}
		{/if}
	</div>
</div>

<SpaceDialog bind:open={spaceDialogOpen} space={editingSpace} />
<SpaceAccessDialog bind:open={accessSpaceOpen} space={accessSpace} />
<MoveToSpaceDialog bind:open={movingQueryOpen} query={movingQuery} />
<ConfirmDialog
	bind:open={deleteQueryOpen}
	title={m.components_savedquerieslist_delete_saved_query()}
	resourceName={deletingQuery?.name ?? ''}
	consequences={[
		m.components_savedquerieslist_the_query_and_its_edit_history(),
		m.components_savedquerieslist_executions_already_run_keep_their_history()
	]}
	confirmLabel={m.components_savedquerieslist_delete_query()}
	onconfirm={deleteQuery}
/>
<ConfirmDialog
	bind:open={deleteSpaceOpen}
	title={m.components_savedquerieslist_delete_space()}
	resourceName={deletingSpace?.name ?? ''}
	consequences={[
		m.components_savedquerieslist_the_space_and_its_access_list(),
		m.components_savedquerieslist_every_folder_and_saved_query_in_it_is_dele(),
		m.components_savedquerieslist_this_cannot_be_undone()
	]}
	confirmLabel={m.components_savedquerieslist_delete_space()}
	onconfirm={deleteSpace}
/>
