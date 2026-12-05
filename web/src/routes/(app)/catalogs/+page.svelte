<script lang="ts">
	import { originLabel } from '#lib/i18n/enumLabel.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import Button from '#lib/ui/Button.svelte';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { canGlobal } from '#lib/authz/can.js';
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { onEnter } from '#lib/util/onEnter.js';
	import { readUrlState, useUrlState, type UrlSpec } from '#lib/util/urlState.svelte.js';
	import { sortFromParams, type SortState } from '#lib/util/sort.js';
	import Badge from '#lib/ui/Badge.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';
	import DataTable from '#lib/ui/patterns/DataTable.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import EngineBadge from '#lib/ui/patterns/EngineBadge.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import { listCatalogs, type CatalogSummary } from '#lib/catalogs/admin.js';
	import { listEngines, type Engine } from '#lib/engines/admin.js';

	type SortKey = NonNullable<NonNullable<Parameters<typeof listCatalogs>[0]>['sort']>;
	const SORT_KEYS: SortKey[] = [
		'name',
		'origin',
		'provider',
		'connection',
		'metadata_synced_at',
		'attention'
	];
	// The server sorts the whole list and pages it (#1267).
	const PAGE = 50;

	// The filters and the sort live in the query string so a filtered list can be
	// shared and restored on reload (#731, #1265).
	const VIEW = {
		q: { param: 'q', max: 200 },
		origin: { param: 'origin', allowed: ['source', 'native'] },
		engine: { param: 'engine_id', max: 64 },
		attention: { param: 'attention', allowed: ['1'] },
		sort: { param: 'sort', fallback: 'name', allowed: SORT_KEYS },
		dir: { param: 'dir', fallback: 'asc', allowed: ['asc', 'desc'] }
	} satisfies UrlSpec;
	const fromUrl = readUrlState(page.url, VIEW);
	// A sort the page does not offer is the default one, in its own direction.
	const DEFAULT_SORT: SortState = { key: 'name', direction: 'asc' };
	const sortOfUrl = (url: URL): SortState =>
		sortFromParams(
			url.searchParams.get('sort') ?? '',
			url.searchParams.get('dir') ?? '',
			SORT_KEYS
		) ?? DEFAULT_SORT;

	let catalogs = $state<CatalogSummary[]>([]);
	let engines = $state<Engine[]>([]);
	let loading = $state(true);
	let error = $state('');
	let hasMore = $state(false);
	let loadingMore = $state(false);
	// How many rows of the server's list were read, duplicates included: the
	// next page starts there even when rows were inserted before the first page.
	let consumed = 0;
	let moreError = $state('');
	let q = $state(fromUrl.q);
	let origin = $state(fromUrl.origin);
	let engineId = $state(fromUrl.engine);
	let attention = $state(fromUrl.attention === '1');
	// What the list on screen was loaded with. The fields above are a draft until
	// they are applied, so the list, its URL and its empty message follow this
	// (#1245).
	let applied = $state({
		q: fromUrl.q.trim(),
		origin: fromUrl.origin,
		engineId: fromUrl.engine,
		attention: fromUrl.attention === '1',
		sort: sortOfUrl(new URL(page.url.href))
	});

	const urlState = useUrlState(VIEW, (next) => {
		q = next.q;
		origin = next.origin;
		engineId = next.engine;
		attention = next.attention === '1';
		applied = {
			q: next.q.trim(),
			origin: next.origin,
			engineId: next.engine,
			attention: next.attention === '1',
			sort: sortOfUrl(new URL(page.url.href))
		};
		void load();
	});

	// Each load takes a token: a response for an older filter, arriving late,
	// changes nothing (#1167).
	let loadToken = 0;

	function query(offset: number) {
		return {
			q: applied.q || undefined,
			origin: applied.origin || undefined,
			engine_id: applied.engineId || undefined,
			attention: applied.attention || undefined,
			sort: applied.sort.key as SortKey,
			order: applied.sort.direction,
			limit: PAGE,
			offset
		};
	}

	async function load() {
		const token = ++loadToken;
		loading = true;
		loadingMore = false;
		error = '';
		moreError = '';
		try {
			const [nextCatalogs, nextEngines] = await Promise.all([
				listCatalogs(query(0)),
				listEngines()
			]);
			if (token !== loadToken) return;
			catalogs = nextCatalogs;
			consumed = nextCatalogs.length;
			hasMore = nextCatalogs.length === PAGE;
			engines = nextEngines;
		} catch (e) {
			if (token !== loadToken) return;
			error = apiErrorMessage(e);
		} finally {
			if (token === loadToken) loading = false;
		}
	}

	// The next page of the same list, in the same order.
	async function loadMore() {
		const token = loadToken;
		loadingMore = true;
		moreError = '';
		try {
			const next = await listCatalogs(query(consumed));
			if (token !== loadToken) return;
			consumed += next.length;
			const seen = new Set(catalogs.map((catalog) => catalog.id));
			catalogs = [...catalogs, ...next.filter((catalog) => !seen.has(catalog.id))];
			hasMore = next.length === PAGE;
		} catch (e) {
			if (token === loadToken) moreError = apiErrorMessage(e);
		} finally {
			if (token === loadToken) loadingMore = false;
		}
	}

	// The list is filtered server-side; these say whether it was.
	const filtering = $derived(
		!!(applied.q || applied.origin || applied.engineId || applied.attention)
	);

	function writeUrl() {
		urlState.commit({
			q: applied.q,
			origin: applied.origin,
			engine: applied.engineId,
			attention: applied.attention ? '1' : '',
			sort: applied.sort.key,
			dir: applied.sort.direction
		});
	}

	// Applies the current filters and keeps them in the URL (#731).
	function applyFilters() {
		applied = { ...applied, q: q.trim(), origin, engineId, attention };
		writeUrl();
		void load();
	}

	function clearFilters() {
		q = '';
		origin = '';
		engineId = '';
		attention = false;
		applyFilters();
	}

	function sortBy(sort: SortState) {
		applied = { ...applied, sort };
		writeUrl();
		void load();
	}

	const columns = [
		{
			key: 'name',
			get label() {
				return m.catalogs_catalog();
			},
			sortable: true,
			primary: true
		},
		{
			key: 'origin',
			get label() {
				return m.catalogs_origin();
			},
			sortable: true
		},
		{
			key: 'provider',
			get label() {
				return m.catalogs_provider();
			},
			sortable: true
		},
		{
			key: 'connection',
			get label() {
				return m.catalogs_connection();
			},
			sortable: true
		},
		{
			key: 'engines',
			get label() {
				return m.catalogs_engines();
			}
		},
		{
			key: 'metadata_synced_at',
			get label() {
				return m.catalogs_metadata();
			},
			sortable: true
		},
		{
			key: 'attention',
			get label() {
				return m.catalogs_attention();
			},
			sortable: true
		}
	];
	const rows = $derived(catalogs.map((catalog) => ({ ...catalog }) as Record<string, unknown>));
	const count = $derived(
		hasMore
			? m.catalogs_count_more({ count: catalogs.length })
			: plural(catalogs.length, m.catalogs_count_one, m.catalogs_count_other)
	);

	onMount(load);
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4">
		<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.common_catalogs()}</h1>
		<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
			{m.catalogs_logical_catalogs_where_they_are_bound_and()}
		</p>
	</div>

	<div
		class="mb-3 grid gap-2 rounded-lg border border-border bg-bg-panel p-3 sm:grid-cols-2 lg:grid-cols-4"
	>
		<Input
			label={m.common_search()}
			bind:value={q}
			placeholder={m.common_orders()}
			onkeydown={onEnter(applyFilters)}
		/>
		<Select
			label={m.catalogs_origin()}
			bind:value={origin}
			options={[
				{ value: '', label: m.monitoring_any() },
				{ value: 'source', label: m.catalogs_source() },
				{
					value: 'native',
					get label() {
						return m.catalogs_native();
					}
				}
			]}
		/>
		<Select
			label={m.common_engine()}
			bind:value={engineId}
			options={[
				{ value: '', label: m.monitoring_any() },
				...engines.map((engine) => ({ value: engine.id, label: engine.name }))
			]}
		/>
		<label class="flex items-end gap-2 pb-1 text-[12px]">
			<input type="checkbox" bind:checked={attention} onchange={applyFilters} />
			{m.catalogs_needs_attention_only()}
		</label>
	</div>
	<div class="mb-3 flex justify-end">
		<button type="button" class="text-[12px] text-primary hover:underline" onclick={applyFilters}>
			{m.catalogs_apply_filters()}
		</button>
	</div>

	<DataTable
		{columns}
		{rows}
		rowKey={(row) => String(row.id ?? row.name)}
		rowHref={(row) => resolve(`catalogs/${row.id}`)}
		caption={m.common_catalogs()}
		sort={applied.sort}
		onsort={sortBy}
		serverSort
		{count}
		{loading}
		{error}
		errorTitle={m.catalogs_could_not_load_catalogs()}
		onretry={load}
		{filtering}
		onclear={clearFilters}
		filteredTitle={m.catalogs_no_catalog_matches_these_filters()}
		{hasMore}
		{loadingMore}
		onloadmore={loadMore}
	>
		{#snippet empty()}
			<!-- No catalog at all (#476): catalogs come from connections. -->
			<EmptyState
				title={m.catalogs_no_catalogs_yet()}
				description={m.catalogs_catalogs_come_from_connections()}
			>
				{#if canGlobal(authStore.user, 'create_connection')}
					<Button variant="primary" onclick={() => goto(resolve('connections'))}>
						{m.catalogs_go_to_connections()}
					</Button>
				{/if}
			</EmptyState>
		{/snippet}
		{#snippet cell(row, column)}
			{@const catalog = row as unknown as CatalogSummary}
			{#if column.key === 'name'}
				{catalog.name ?? catalog.id}
			{:else if column.key === 'origin'}
				<Badge tone={catalog.origin === 'native' ? 'neutral' : 'info'}>
					{originLabel(catalog.origin)}
				</Badge>
			{:else if column.key === 'provider'}
				{catalog.provider_kind ?? '—'}
			{:else if column.key === 'connection'}
				{catalog.connection?.name ?? '—'}
			{:else if column.key === 'engines'}
				<div class="flex flex-wrap gap-1">
					{#each catalog.bindings as binding (binding.id)}
						<span class="inline-flex items-center gap-1">
							<EngineBadge engine={binding.engine} />
							<Badge
								tone={binding.sync_status === 'synced'
									? 'success'
									: binding.sync_status === 'error'
										? 'danger'
										: 'neutral'}
							>
								{binding.sync_status ?? m.catalogs_pending()}
							</Badge>
						</span>
					{:else}
						<span class="text-slate-600 dark:text-slate-300">—</span>
					{/each}
				</div>
			{:else if column.key === 'metadata_synced_at'}
				{#if catalog.metadata_synced_at}
					<RelativeTime at={catalog.metadata_synced_at} />
				{:else}
					<span class="text-slate-600 dark:text-slate-300">{m.catalogs_never()}</span>
				{/if}
				{#if catalog.metadata_sync_status}
					<StatusBadge kind="metadataSync" status={catalog.metadata_sync_status} />
				{/if}
			{:else if column.key === 'attention'}
				{#if catalog.needs_attention}
					<Badge tone="warning">{m.catalogs_needs_attention()}</Badge>
				{:else}
					<span class="text-slate-600 dark:text-slate-300">—</span>
				{/if}
			{/if}
		{/snippet}
	</DataTable>
	{#if moreError}
		<p class="mt-2 text-[11px] text-danger" role="alert">{moreError}</p>
	{/if}
</div>
