<script lang="ts">
	import { spaceRoleLabel } from '#lib/i18n/enumLabel.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import { onMount } from 'svelte';
	import { can } from '#lib/authz/can.js';
	import { watchWorkspace } from '#lib/stores/workspaceScope.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import { onEnter } from '#lib/util/onEnter.js';
	import { savedQueries } from '#lib/stores/savedQueries.svelte.js';
	import { favorites } from '#lib/stores/favorites.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import FavoriteButton from '#lib/favorites/FavoriteButton.svelte';
	import { contentHref, searchContent, type ContentSearchItem } from '#lib/content/client.js';
	import { kindEntry } from '#lib/content/kinds.js';
	import SpaceDialog from '#lib/components/SpaceDialog.svelte';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	import { page } from '$app/state';
	import { readUrlState, useUrlState, type UrlSpec } from '#lib/util/urlState.svelte.js';
	import { sortRows } from '#lib/util/sort.js';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const spaces = $derived(savedQueries.spaces);
	const loading = $derived(savedQueries.loading);
	const error = $derived(savedQueries.error);

	let spaceOpen = $state(false);
	// The search that was run is in the URL (#1265): a link opens its results.
	const SORTS = ['name', 'updated', 'queries'];
	const VIEWS = ['all', 'starred'];
	const VIEW = {
		q: { param: 'q', max: 200 },
		sort: { param: 'sort', fallback: 'name', allowed: SORTS },
		view: { param: 'view', fallback: 'all', allowed: VIEWS }
	} satisfies UrlSpec;
	const initial = readUrlState(page.url, VIEW);
	let query = $state(initial.q);
	// How the spaces are ordered (#1267); in the URL so a link keeps it.
	let sortKey = $state(initial.sort);
	// The search the URL holds: a link or Back to another one runs it again, and
	// a change of sort alone does not. It is not the text typed in the box.
	let urlQuery = initial.q;
	// Spaces or the person's starred queries; in the URL so a link keeps it.
	let view = $state(initial.view);
	const urlState = useUrlState(VIEW, (next) => {
		sortKey = next.sort;
		view = next.view;
		if (next.q !== urlQuery) {
			urlQuery = next.q;
			query = next.q;
			void search();
		}
	});
	function setView(next: string) {
		view = next;
		urlState.commit({ view: next });
	}
	// Starred saved queries, kept per person and workspace (#1213).
	const starredIds = $derived(
		new Set(
			favorites
				.list(workspaceId)
				.filter((item) => item.kind === 'saved_query')
				.map((item) => item.resource_id)
		)
	);
	const starredQueries = $derived(savedQueries.list.filter((q) => starredIds.has(q.id)));
	// Distinct from empty: both reads behind the Starred list can be loading or failed.
	const starredLoading = $derived(
		loading ||
			workspaceStore.loading ||
			(!!workspaceId &&
				(favorites.status(workspaceId) === 'loading' || favorites.status(workspaceId) === 'idle'))
	);
	// Workspace discovery finished without one: not empty, and not something that retries itself.
	const starredNoWorkspace = $derived(!workspaceId && !workspaceStore.loading);
	const starredError = $derived(
		error ||
			(workspaceId && favorites.status(workspaceId) === 'error' ? favorites.error(workspaceId) : '')
	);
	// When each query was starred, for the "recently added" order.
	const starredAt = $derived(
		new Map(
			favorites
				.list(workspaceId)
				.filter((item) => item.kind === 'saved_query')
				.map((item) => [item.resource_id, Date.parse(item.created_at)])
		)
	);
	let starredFilter = $state('');
	let starredSort = $state<'recent' | 'name'>('recent');
	const starredNeedle = $derived(starredFilter.trim().toLowerCase());
	const shownStarred = $derived(
		[...starredQueries]
			.filter(
				(q) =>
					!starredNeedle ||
					q.name.toLowerCase().includes(starredNeedle) ||
					(savedQueries.space(q.space_id)?.name ?? '').toLowerCase().includes(starredNeedle)
			)
			.sort((a, b) =>
				starredSort === 'name'
					? a.name.localeCompare(b.name)
					: (starredAt.get(b.id) ?? 0) - (starredAt.get(a.id) ?? 0)
			)
	);
	function queryHref(id: string): string {
		const url = new URL(`/sql/q/${id}`, page.url.origin);
		// The query is scoped by workspace, so the link selects the one it lives in.
		url.searchParams.set('ws', workspaceId);
		return url.toString();
	}
	let searching = $state(false);
	let searchError = $state('');
	let results = $state<ContentSearchItem[]>([]);

	async function load() {
		await workspaceStore.load();
		if (workspaceId) await savedQueries.reload(workspaceId);
	}

	const searches = createLatest();

	// The search has its own states (#476), apart from the spaces list: too
	// short, searching, results, no results and error.
	let searchedFor = $state('');
	let tooShort = $state(false);

	async function search() {
		const q = query.trim();
		searchError = '';
		tooShort = q.length > 0 && q.length < 2;
		urlQuery = q.length >= 2 ? q : '';
		urlState.commit({ q: urlQuery });
		const current = searches.begin();
		if (!workspaceId || q.length < 2) {
			results = [];
			searchedFor = '';
			searching = false;
			return;
		}
		searching = true;
		try {
			const found = await searchContent(workspaceId, q, { limit: 50 });
			if (!current()) return;
			results = found;
			searchedFor = q;
		} catch (e) {
			if (!current()) return;
			results = [];
			searchedFor = '';
			searchError = apiErrorMessage(e);
		} finally {
			if (current()) searching = false;
		}
	}

	const ordered = $derived(
		sortRows(
			spaces,
			{ key: sortKey, direction: sortKey === 'name' ? 'asc' : 'desc' },
			(space, key) => {
				switch (key) {
					case 'updated':
						return space.updated_at ? Date.parse(space.updated_at) : null;
					case 'queries':
						return space.counts?.saved_queries ?? 0;
					default:
						return space.name;
				}
			}
		)
	);

	function clearSearch() {
		query = '';
		urlQuery = '';
		urlState.commit({ q: '' });
		results = [];
		searchedFor = '';
		searchError = '';
		tooShort = false;
	}

	function openItem(item: ContentSearchItem) {
		// contentHref may carry a query string, so it cannot go through resolve() (#757).
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(contentHref(item));
	}

	function kindLabel(kind: string): string {
		return kindEntry(kind).label;
	}

	onMount(() => workspaceStore.load());

	// The starred view follows the workspace: the person's favorites are read
	// with the spaces, so a switch never shows the previous one's stars.
	$effect(() => {
		if (workspaceId) favorites.ensure(workspaceId);
	});

	// The spaces come from the store; the search results belong to one workspace
	// and are dropped with it, late answers included (#1226).
	watchWorkspace((id) => {
		searches.cancel();
		results = [];
		searchedFor = '';
		searchError = '';
		searching = false;
		tooShort = false;
		spaceOpen = false;
		if (!id) return;
		void savedQueries.reload(id);
		if (query.trim().length >= 2) void search();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4 flex flex-wrap items-end justify-between gap-3">
		<div>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.common_content()}</h1>
			<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
				{m.content_spaces_folders_saved_queries_and_metrics_a()}
			</p>
		</div>
		{#if can(workspaceStore.current, 'create_space')}
			<Button variant="primary" onclick={() => (spaceOpen = true)}>{m.content_new_space()}</Button>
		{/if}
	</div>

	{#if view !== 'starred'}
		<div class="mb-4 flex flex-wrap items-end gap-2">
			<div class="min-w-64 flex-1">
				<Input
					label={m.content_search_content()}
					bind:value={query}
					placeholder={m.common_orders()}
					onkeydown={onEnter(search)}
				/>
			</div>
			<Button loading={searching} disabled={searching} onclick={search}>{m.common_search()}</Button>
		</div>
	{/if}
	<div class="mb-4 flex flex-wrap items-center gap-2" role="group" aria-label={m.content_filter()}>
		<span class="text-[11px] font-medium text-text-muted">{m.content_filter()}</span>
		<button
			type="button"
			aria-pressed={view === 'all'}
			class="rounded-md border px-2.5 py-1 text-xs font-medium {view === 'all'
				? 'border-primary bg-bg-toolbar text-text-main'
				: 'border-border text-text-muted hover:text-text-main'}"
			onclick={() => setView('all')}
		>
			{m.content_filter_all()}
		</button>
		<button
			type="button"
			aria-pressed={view === 'starred'}
			class="rounded-md border px-2.5 py-1 text-xs font-medium {view === 'starred'
				? 'border-primary bg-bg-toolbar text-text-main'
				: 'border-border text-text-muted hover:text-text-main'}"
			onclick={() => setView('starred')}
		>
			{m.content_filter_starred()}
		</button>
	</div>
	{#if view !== 'starred'}
		<div role="status" class="contents">
			{#if tooShort}
				<p class="mb-3 text-[11px] text-slate-600 dark:text-slate-300">
					{m.content_type_at_least_two_characters()}
				</p>
			{:else if searchedFor && !searching && results.length === 0 && !searchError}
				<div class="mb-5 rounded-lg border border-border bg-bg-panel p-3 text-[12px]">
					<p>{m.content_no_content_matches({ query: searchedFor })}</p>
					<Button size="sm" class="mt-2" onclick={clearSearch}>{m.common_clear_search()}</Button>
				</div>
			{/if}
		</div>
		{#if searchError}
			<div class="mb-3">
				<ErrorState title={m.content_search_failed()} message={searchError} onretry={search} />
			</div>
		{/if}
		{#if results.length > 0}
			<div class="mb-5 rounded-lg border border-border bg-bg-panel p-3">
				<h2 class="text-[12px] font-semibold">{m.common_results()}</h2>
				<ul class="mt-2 flex flex-col gap-1 text-[11px]">
					{#each results as item (item.kind + item.id)}
						<li>
							<button
								type="button"
								class="text-left hover:underline"
								onclick={() => openItem(item)}
							>
								<Badge tone="neutral">{kindLabel(item.kind)}</Badge>
								<span class="ml-1 font-medium">{item.title}</span>
								<span class="ml-1 text-slate-600 dark:text-slate-300">
									· {item.space.name}{#if item.folder_path.length > 0}
										· {item.folder_path.map((folder) => folder.name).join(' / ')}{/if}
								</span>
							</button>
						</li>
					{/each}
				</ul>
			</div>
		{/if}
	{/if}

	{#if view === 'starred'}
		{#if starredNoWorkspace}
			<ErrorState
				title={m.content_starred_queries()}
				message={m.content_starred_no_workspace()}
				onretry={() => void workspaceStore.load()}
			/>
		{:else if starredError}
			<ErrorState
				title={m.content_could_not_load_content()}
				message={starredError}
				onretry={() => {
					void savedQueries.reload(workspaceId);
					void favorites.load(workspaceId);
				}}
			/>
		{:else if starredLoading}
			<div class="space-y-2" role="status" aria-label={m.content_starred_queries()}>
				<Skeleton class="h-9 w-full" />
				<Skeleton class="h-9 w-5/6" />
			</div>
		{:else if starredQueries.length === 0}
			<EmptyState title={m.content_starred_queries()} description={m.content_starred_empty()} />
		{:else}
			<div class="mb-2 flex flex-wrap items-end justify-between gap-2">
				<h2 class="text-sm font-semibold">
					{m.content_starred_queries()}
					<span class="text-text-muted">({starredQueries.length})</span>
				</h2>
			</div>
			{#if starredQueries.length > 1 || starredFilter.trim() !== ''}
				<div class="mb-3 flex flex-wrap items-center gap-2">
					<input
						type="search"
						aria-label={m.content_starred_filter()}
						placeholder={m.content_starred_filter()}
						bind:value={starredFilter}
						class="min-w-40 flex-1 rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
					/>
					<select
						aria-label={m.content_starred_sort()}
						bind:value={starredSort}
						class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
					>
						<option value="recent">{m.content_starred_sort_recent()}</option>
						<option value="name">{m.content_starred_sort_name()}</option>
					</select>
				</div>
			{/if}
			{#if shownStarred.length === 0}
				<p class="px-1 py-2 text-[11px] text-text-muted">{m.content_starred_no_match()}</p>
			{:else}
				<ul class="flex flex-col gap-1">
					{#each shownStarred as q (q.id)}
						<li
							class="flex items-center gap-1 rounded-md border border-border bg-bg-panel px-3 py-2 text-xs"
						>
							<FavoriteButton {workspaceId} kind="saved_query" id={q.id} name={q.name} />
							<a
								class="min-w-0 flex-1 truncate font-medium hover:underline"
								href={resolve(`/sql/q/${q.id}` as '/')}
							>
								{q.name}
							</a>
							<span class="text-[10px] text-text-muted">
								{savedQueries.space(q.space_id)?.name ?? ''}
							</span>
							<CopyButton value={queryHref(q.id)} label={q.name} text={m.common_copy_link()} />
						</li>
					{/each}
				</ul>
			{/if}
		{/if}
	{:else}
		{#if loading}
			<div
				class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,320px),1fr))] gap-3"
				role="status"
				aria-label={m.content_loading_spaces()}
			>
				{#each [0, 1, 2] as item (item)}
					<Skeleton class="h-28 w-full" />
				{/each}
			</div>
		{:else if error}
			<ErrorState title={m.content_could_not_load_content()} message={error} onretry={load} />
		{:else if spaces.length === 0}
			<EmptyState
				title={m.content_no_spaces()}
				description={m.content_create_a_space_to_organize_saved()}
			/>
		{:else}
			<div class="mb-3 flex flex-wrap items-end justify-between gap-2">
				<div class="w-48">
					<Select
						label={m.content_sort_by()}
						bind:value={sortKey}
						onchange={() => urlState.commit({ sort: sortKey })}
						options={[
							{ value: 'name', label: m.content_sort_name() },
							{ value: 'updated', label: m.content_sort_updated() },
							{ value: 'queries', label: m.content_sort_queries() }
						]}
					/>
				</div>
				<p class="font-mono text-xs text-text-muted" role="status">
					{plural(spaces.length, m.content_spaces_count_one, m.content_spaces_count_other)}
				</p>
			</div>
			<div class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,320px),1fr))] gap-3">
				{#each ordered as space (space.id)}
					<article class="flex flex-col gap-2 rounded-lg border border-border bg-bg-panel p-4">
						<div class="flex items-start justify-between gap-2">
							<a
								class="text-left text-[13px] font-semibold hover:underline"
								href={resolve(`content/spaces/${space.id}`)}
							>
								{space.name}
							</a>
							{#if space.is_default}<Badge tone="neutral">{m.content_default()}</Badge>{/if}
						</div>
						<p class="line-clamp-2 text-[11px] text-slate-600 dark:text-slate-300">
							{space.description ?? m.content_no_description()}
						</p>
						<div class="flex flex-wrap gap-1">
							<Badge tone={space.visibility === 'workspace' ? 'info' : 'warning'}>
								{space.visibility === 'workspace'
									? m.content_everyone_in_the_workspace()
									: m.content_restricted()}
							</Badge>
							{#if space.my_role}<Badge tone="success">{spaceRoleLabel(space.my_role)}</Badge>{/if}
						</div>
						<div class="text-[10px] text-slate-600 dark:text-slate-300">
							{[
								plural(
									space.counts?.saved_queries ?? 0,
									m.content_query_count_one,
									m.content_query_count_other
								),
								plural(
									space.counts?.semantic_metrics ?? 0,
									m.content_metric_count_one,
									m.content_metric_count_other
								),
								plural(
									space.counts?.semantic_models ?? 0,
									m.content_model_count_one,
									m.content_model_count_other
								),
								plural(
									space.counts?.folders ?? 0,
									m.content_folder_count_one,
									m.content_folder_count_other
								)
							].join(' · ')}
							{#if space.updated_at}{m.content_updated()}
								<RelativeTime at={space.updated_at} />{/if}
						</div>
					</article>
				{/each}
			</div>
		{/if}
	{/if}
</div>

<SpaceDialog bind:open={spaceOpen} ondone={() => workspaceId && savedQueries.reload(workspaceId)} />
