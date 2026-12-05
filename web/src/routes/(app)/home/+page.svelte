<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import { client } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import FavoriteButton from '#lib/favorites/FavoriteButton.svelte';
	import { favoritePath } from '#lib/favorites/links.js';
	import { Section } from '#lib/home/section.svelte.js';
	import { can, canGlobal } from '#lib/authz/can.js';
	import { executionPath } from '#lib/history/link.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { favorites, type Favorite } from '#lib/stores/favorites.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import Duration from '#lib/ui/patterns/Duration.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';

	type Execution = components['schemas']['Execution'];

	// How many runs each list shows; History has the rest.
	const RUNS = 5;

	const workspace = $derived(workspaceStore.current);
	const workspaceId = $derived(workspace?.id ?? '');
	const userId = $derived(authStore.user?.id ?? '');

	const recent = new Section<Execution[]>();
	const failed = new Section<Execution[]>();
	const catalogs = new Section<unknown[]>();

	function loadRecent(id: string, user: string) {
		return recent.load(
			async () => {
				const res = await client.GET('/workspaces/{id}/executions', {
					params: { path: { id }, query: { user_id: user, limit: RUNS } }
				});
				return { data: res.data?.data, error: res.error };
			},
			() => m.home_recent_failed_to_load()
		);
	}

	function loadFailed(id: string, user: string) {
		return failed.load(
			async () => {
				const res = await client.GET('/workspaces/{id}/executions', {
					params: { path: { id }, query: { user_id: user, status: 'failed', limit: RUNS } }
				});
				return { data: res.data?.data, error: res.error };
			},
			() => m.home_failed_failed_to_load()
		);
	}

	function loadCatalogs(id: string) {
		return catalogs.load(
			async () => {
				const res = await client.GET('/workspaces/{id}/metadata/catalogs', {
					params: { path: { id } }
				});
				return { data: res.data, error: res.error };
			},
			() => m.home_started_failed_to_load()
		);
	}

	// Each section reads on its own, again whenever the workspace or the person
	// changes: nothing of the previous one stays on screen while the next loads.
	$effect(() => {
		const id = workspaceId;
		const user = userId;
		if (!id || !user) return;
		untrack(() => {
			favorites.ensure(id);
			void loadRecent(id, user);
			void loadFailed(id, user);
			void loadCatalogs(id);
		});
	});

	onDestroy(() => {
		recent.stop();
		failed.stop();
		catalogs.stop();
	});

	const items = $derived(favorites.list(workspaceId));
	const favoritesStatus = $derived(favorites.status(workspaceId));

	function firstLine(sql: string): string {
		return sql.trim().split('\n', 1)[0] ?? '';
	}

	function kindLabel(kind: Favorite['kind']): string {
		return kind === 'saved_query' ? m.favorites_kind_saved_query() : m.favorites_kind_table();
	}

	// What is still to set up, limited to what this person may do (FD9). The
	// section goes away once the workspace has data and the person has run a query.
	const hasCatalogs = $derived((catalogs.data?.length ?? 0) > 0);
	const hasRuns = $derived((recent.data?.length ?? 0) > 0);
	const steps = $derived(
		[
			{
				key: 'connect',
				show: canGlobal(authStore.user, 'create_connection'),
				done: hasCatalogs,
				href: '/connections',
				title: m.home_started_connect(),
				description: m.home_started_connect_description()
			},
			{
				key: 'explore',
				show: hasCatalogs,
				done: false,
				href: '/data',
				title: m.home_started_explore(),
				description: m.home_started_explore_description()
			},
			{
				key: 'query',
				show: can(workspace, 'run'),
				done: hasRuns,
				href: '/sql',
				title: m.home_started_query(),
				description: m.home_started_query_description()
			}
		].filter((step) => step.show)
	);
	// Known once the catalogs are read. A failed read of the recent runs only leaves
	// "ran a query" unknown, so the steps stay: connecting is still to do.
	const settingUp = $derived(
		steps.length > 0 &&
			catalogs.status === 'ready' &&
			(!hasCatalogs || recent.status === 'error' || (recent.status === 'ready' && !hasRuns))
	);
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mx-auto flex w-full max-w-4xl flex-col gap-6">
		<header>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.home_title()}</h1>
			{#if workspace}
				<p class="mt-0.5 text-xs text-text-muted">
					{m.home_subtitle({ workspace: workspace.name })}
				</p>
			{/if}
		</header>

		{#if !workspace}
			<EmptyState title={m.home_no_workspace()} />
		{:else}
			{#if catalogs.status === 'error'}
				<ErrorState
					title={m.home_started_failed_to_load()}
					message={catalogs.error}
					onretry={() => void loadCatalogs(workspaceId)}
				/>
			{:else if catalogs.status === 'loading' && steps.length > 0}
				<div class="space-y-2" role="status" aria-label={m.home_started_title()}>
					<Skeleton class="h-16 w-full" />
				</div>
			{:else if settingUp}
				<section aria-labelledby="home-started">
					<h2 id="home-started" class="mb-2 text-sm font-semibold">{m.home_started_title()}</h2>
					<ol class="grid gap-2 sm:grid-cols-3">
						{#each steps as step (step.key)}
							<li class="rounded-md border border-border bg-bg-panel p-3">
								<a
									class="text-xs font-semibold text-primary hover:underline"
									href={resolve(step.href as '')}
								>
									{step.title}
								</a>
								<p class="mt-1 text-[11px] text-text-muted">{step.description}</p>
								{#if step.done}
									<p class="mt-1 text-[11px] font-medium text-text-muted">
										{m.home_started_done()}
									</p>
								{/if}
							</li>
						{/each}
					</ol>
				</section>
			{/if}

			<section aria-labelledby="home-favorites">
				<h2 id="home-favorites" class="mb-2 text-sm font-semibold">{m.favorites_title()}</h2>
				{#if favoritesStatus === 'error'}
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
					<EmptyState
						title={m.favorites_empty_title()}
						description={m.favorites_empty_description()}
					/>
				{:else}
					<ul class="flex flex-col gap-1">
						{#each items as item (`${item.kind}:${item.resource_id}`)}
							<li
								class="flex items-center gap-2 rounded-md border border-border bg-bg-panel px-3 py-1.5"
							>
								<FavoriteButton
									{workspaceId}
									kind={item.kind}
									id={item.resource_id}
									name={item.name}
								/>
								<a
									class="min-w-0 flex-1 truncate text-xs font-medium hover:underline"
									href={resolve(favoritePath(workspaceId, item) as '/')}
								>
									{item.name}
								</a>
								<span class="text-[10px] text-text-muted">{kindLabel(item.kind)}</span>
							</li>
						{/each}
					</ul>
				{/if}
			</section>

			<div class="grid gap-6 lg:grid-cols-2">
				{#each [{ id: 'recent', title: m.home_recent_title(), section: recent, empty: m.home_recent_empty(), failure: m.home_recent_failed_to_load(), reload: () => loadRecent(workspaceId, userId) }, { id: 'failed', title: m.home_failed_title(), section: failed, empty: m.home_failed_empty(), failure: m.home_failed_failed_to_load(), reload: () => loadFailed(workspaceId, userId) }] as list (list.id)}
					<section aria-labelledby="home-{list.id}">
						<div class="mb-2 flex items-center justify-between">
							<h2 id="home-{list.id}" class="text-sm font-semibold">{list.title}</h2>
							<a
								class="text-[11px] text-primary hover:underline"
								href={resolve(
									(list.id === 'failed' ? 'history?status=failed' : 'history') as 'history'
								)}
							>
								{m.home_view_history()}
							</a>
						</div>
						{#if list.section.status === 'loading'}
							<div class="space-y-2" role="status" aria-label={list.title}>
								<Skeleton class="h-8 w-full" />
								<Skeleton class="h-8 w-2/3" />
							</div>
						{:else if list.section.status === 'error'}
							<ErrorState
								title={list.failure}
								message={list.section.error}
								onretry={() => void list.reload()}
							/>
						{:else if (list.section.data?.length ?? 0) === 0}
							<EmptyState title={list.empty} />
						{:else}
							<ul class="flex flex-col gap-1">
								{#each list.section.data ?? [] as run (run.id)}
									<li>
										<a
											class="flex items-center gap-2 rounded-md border border-border bg-bg-panel px-3 py-1.5 hover:bg-bg-toolbar"
											href={resolve(executionPath(workspaceId, run.id).slice(1) as 'history')}
										>
											<StatusBadge kind="execution" status={run.status} />
											<span class="min-w-0 flex-1 truncate font-mono text-[11px]">
												{firstLine(run.sql)}
											</span>
											{#if run.duration_ms != null}
												<span class="text-[10px] text-text-muted">
													<Duration ms={run.duration_ms} />
												</span>
											{/if}
											{#if run.started_at}
												<span class="text-[10px] text-text-muted">
													<RelativeTime at={run.started_at} />
												</span>
											{/if}
										</a>
									</li>
								{/each}
							</ul>
						{/if}
					</section>
				{/each}
			</div>
		{/if}
	</div>
</div>
