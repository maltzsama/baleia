<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { can, canGlobal } from '#lib/authz/can.js';
	import { eachLimited } from '#lib/util/limit.js';
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import KindIcon from '#lib/ui/patterns/KindIcon.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import {
		bindingSupport,
		createCatalog,
		deleteConnection,
		getConnectionImpact,
		listCatalogBindings,
		listConnectionCatalogs,
		listConnections,
		listEngines,
		loadProviders,
		testStored,
		type BindingSupport,
		type Catalog,
		type CatalogBinding,
		type CatalogConnection,
		type ConnectionProvider,
		type Engine,
		type TestResult
	} from '#lib/connections/api.js';
	import { createLatest } from '#lib/util/latest.js';
	import { connectionDeleteImpact } from '#lib/connections/deleteImpact.js';
	import ConnectionTestResult from '#lib/connections/ConnectionTestResult.svelte';
	import EditConnectionDialog from '#lib/connections/EditConnectionDialog.svelte';
	import { filterConnections } from '#lib/connections/filter.js';
	import { sortRows } from '#lib/util/sort.js';
	import { readUrlState, useUrlState, type UrlSpec } from '#lib/util/urlState.svelte.js';
	import { page } from '$app/state';
	import ActivityPanel from '#lib/audit/ActivityPanel.svelte';
	import ProviderForm from '#lib/connections/ProviderForm.svelte';
	import {
		catalogDefaults,
		catalogIdentity,
		catalogOutputs,
		catalogOutputsValid,
		catalogValuesMissing
	} from '#lib/connections/providers.js';

	// Cards whose catalogs load at once; the rest wait their turn.
	const CATALOG_LOOKUPS = 4;

	/** A catalog and its bindings; null bindings means they failed to load. */
	type CatalogInfo = { catalog: Catalog; bindings: CatalogBinding[] | null };
	/** Each card fills in on its own (#477): loading, loaded or failed. */
	type CardState = { status: 'loading' | 'ready' | 'error'; error: string };

	let connections = $state<CatalogConnection[]>([]);
	let providers = $state<ConnectionProvider[]>([]);
	let engines = $state<Engine[]>([]);
	let support = $state<Record<string, Record<string, BindingSupport>>>({});
	let catalogs = $state<Record<string, CatalogInfo[]>>({});
	let cards = $state<Record<string, CardState>>({});
	let loading = $state(true);
	let error = $state('');
	// The search and the type are in the URL (#1265): a reload or a shared link
	// restores them, and typing replaces the entry instead of adding one.
	const SORTS = ['name', 'type', 'newest'];
	const VIEW = {
		q: { param: 'q' },
		type: { param: 'type', max: 64 },
		sort: { param: 'sort', fallback: 'name', allowed: SORTS }
	} satisfies UrlSpec;
	const initial = readUrlState(page.url, VIEW);
	let search = $state(initial.q);
	let typeFilter = $state(initial.type);
	// How the cards are ordered (#1267).
	let sortKey = $state(initial.sort);
	const urlState = useUrlState(VIEW, (next) => {
		search = next.q;
		typeFilter = next.type;
		sortKey = next.sort;
	});
	$effect(() => {
		urlState.commit({ q: search.trim(), type: typeFilter, sort: sortKey }, { debounce: 250 });
	});

	let editing = $state<CatalogConnection | null>(null);
	let editOpen = $state(false);
	let deleting = $state<CatalogConnection | null>(null);
	let deleteOpen = $state(false);
	let deleteBlocked = $state(false);
	let deleteEngine = $state<{ id: string; name: string } | null>(null);
	/** The latest delete-impact call; an older one cannot change the dialog. */
	let deleteLoad = 0;
	let adding = $state<CatalogConnection | null>(null);
	let addOpen = $state(false);
	let addName = $state('');
	let addConfig = $state<Record<string, string>>({});
	let addingBusy = $state(false);
	let testingId = $state('');
	let testTarget = $state<CatalogConnection | null>(null);
	let testResult = $state<TestResult | null>(null);
	let testError = $state('');
	let testOpen = $state(false);
	let activity = $state<CatalogConnection | null>(null);
	let activityOpen = $state(false);

	const filtered = $derived(
		sortRows(
			filterConnections(connections, search, typeFilter, (kind) => providerOf(kind)?.label),
			{ key: sortKey, direction: sortKey === 'newest' ? 'desc' : 'asc' },
			(connection, key) => {
				switch (key) {
					case 'type':
						return providerOf(connection.type)?.label ?? connection.type;
					case 'newest':
						return Date.parse(connection.created_at);
					default:
						return connection.name;
				}
			}
		)
	);
	const typeOptions = $derived([
		{ value: '', label: m.connections_filter_all_types() },
		...[...new Set(connections.map((c) => c.type))]
			.map((kind) => ({ value: kind, label: providerOf(kind)?.label ?? kind }))
			.sort((a, b) => a.label.localeCompare(b.label))
	]);

	// A type that no connection has any more cannot stay selected: it would
	// hide every connection that is left.
	$effect(() => {
		// A failed load has no types to compare with: it must not drop the link's.
		if (
			!loading &&
			!error &&
			typeFilter &&
			!typeOptions.some((option) => option.value === typeFilter)
		)
			typeFilter = '';
	});

	function providerOf(type: string): ConnectionProvider | undefined {
		return providers.find((p) => p.kind === type);
	}

	function enginesOf(connectionId: string): Engine[] {
		return engines.filter((e) => e.connection_id === connectionId);
	}

	function compatibleEngines(type: string): Engine[] {
		return engines.filter((e) => Boolean(support[e.id]?.[type]));
	}

	function connectorsFor(connection: CatalogConnection): string[] {
		const engine = compatibleEngines(connection.type)[0];
		return engine ? (support[engine.id]?.[connection.type]?.connectors ?? []) : [];
	}

	function summary(connection: CatalogConnection): string {
		const config = connection.config ?? {};
		if (config.host) {
			return [config.host, config.port, config.database].filter(Boolean).join('/');
		}
		return config.url ?? connection.url ?? '';
	}

	function syncStatus(status: string | undefined): 'ok' | 'running' | 'failed' | 'stale' {
		switch (status) {
			case 'finished':
				return 'ok';
			case 'running':
				return 'running';
			case 'failed':
				return 'failed';
			default:
				return 'stale';
		}
	}

	async function load() {
		loading = true;
		error = '';
		try {
			const [connectionList, providerList, engineList] = await Promise.all([
				listConnections(),
				loadProviders(),
				listEngines()
			]);
			connections = connectionList;
			providers = providerList;
			engines = engineList;
			const supports = await Promise.all(
				engineList.map(async (engine) => {
					try {
						return [engine.id, await bindingSupport(engine.id)] as const;
					} catch {
						return [engine.id, {}] as const;
					}
				})
			);
			support = Object.fromEntries(supports);
		} catch (e) {
			error = apiErrorMessage(e);
		} finally {
			loading = false;
		}
		// The list is on screen; each card's catalogs and bindings follow, a
		// few at a time, without holding the others back.
		if (!error) {
			cards = Object.fromEntries(
				connections.map((connection) => [connection.id, { status: 'loading', error: '' }])
			);
			void eachLimited(connections, CATALOG_LOOKUPS, async (connection) => {
				await loadCatalogs(connection);
			});
		}
	}

	async function loadCatalogs(
		connection: CatalogConnection
	): Promise<{ list: CatalogInfo[]; error: string }> {
		cards = { ...cards, [connection.id]: { status: 'loading', error: '' } };
		try {
			const list = await listConnectionCatalogs(connection.id);
			const withBindings = await Promise.all(
				list.map(async (catalog) => ({
					catalog,
					// A failed bindings lookup is not "no bindings".
					bindings: catalog.id ? await listCatalogBindings(catalog.id).catch(() => null) : []
				}))
			);
			catalogs = { ...catalogs, [connection.id]: withBindings };
			cards = { ...cards, [connection.id]: { status: 'ready', error: '' } };
			// The list this call fetched, so a caller does not read shared state
			// another lookup may have overwritten since (#1164).
			return { list: withBindings, error: '' };
		} catch (e) {
			const error = apiErrorMessage(e);
			cards = { ...cards, [connection.id]: { status: 'error', error } };
			return { list: [], error };
		}
	}

	/** The latest test; a slower answer for another connection is dropped. */
	const testRun = createLatest();

	async function test(connection: CatalogConnection) {
		const current = testRun.begin();
		testingId = connection.id;
		try {
			const result = await testStored(connection.id);
			if (!current()) return;
			testResult = result;
			testError = '';
		} catch (e) {
			if (!current()) return;
			testResult = null;
			testError = apiErrorMessage(e);
		} finally {
			if (current()) testingId = '';
		}
		testTarget = connection;
		testOpen = true;
	}

	function openAdd(connection: CatalogConnection) {
		adding = connection;
		addName = '';
		addConfig = catalogDefaults(providerOf(connection.type)?.catalog_schema ?? []);
		addOpen = true;
	}

	// The catalog outputs the dialog will create. One per connector: the API
	// expects every output the connection type declares (#1170).
	const addOutputs = $derived(
		adding ? catalogOutputs(addName.trim() || 'catalog', connectorsFor(adding)) : []
	);
	const addOutputsValid = $derived(catalogOutputsValid(addOutputs));

	async function addCatalog() {
		if (!adding) return;
		const target = adding;
		const base = addName.trim() || 'catalog';
		const outputs = catalogOutputs(base, connectorsFor(target));
		if (!catalogOutputsValid(outputs)) {
			toasts.error(m.connections_connectionwizard_catalog_name_invalid());
			return;
		}
		addingBusy = true;
		try {
			const schema = providerOf(target.type)?.catalog_schema ?? [];
			await createCatalog(target.id, {
				catalogs: outputs,
				warehouse: base,
				description: '',
				config: schema.length > 0 ? addConfig : undefined
			});
			toasts.success(m.connections_catalog_created({ addName }));
			addOpen = false;
			adding = null;
			await load();
		} catch (e) {
			toasts.error(apiErrorMessage(e));
		} finally {
			addingBusy = false;
		}
	}

	function onSaved(updated: CatalogConnection) {
		connections = connections.map((c) => (c.id === updated.id ? updated : c));
		toasts.success(m.connections_connection_saved());
	}

	/**
	 * The cards load their catalogs in the background (#477); the delete dialog
	 * waits for a fresh lookup and the current impact so it never omits a
	 * catalog (#1164).
	 */
	async function loadDeleteConsequences(): Promise<string[]> {
		const connection = deleting;
		if (!connection) return [];
		const token = ++deleteLoad;
		// Nothing of the previous connection's engine stays on screen meanwhile.
		deleteBlocked = false;
		deleteEngine = null;
		const [impact, lookup] = await Promise.all([
			getConnectionImpact(connection.id),
			loadCatalogs(connection)
		]);
		// This call's outcome, not the card's status: a slower background
		// lookup must not turn the dialog's result into a failure or the
		// other way around.
		if (lookup.error) throw new Error(lookup.error);
		// A dialog opened for another connection (or reopened) supersedes this
		// call; only the latest one may decide whether removal is blocked.
		const result = connectionDeleteImpact(
			impact,
			lookup.list.map((item) => item.catalog.name ?? item.catalog.id ?? '')
		);
		if (token === deleteLoad) {
			deleteBlocked = result.blocked;
			deleteEngine = result.engine;
		}
		return result.items;
	}

	async function remove() {
		if (!deleting) return;
		const target = deleting;
		await deleteConnection(target.id);
		connections = connections.filter((c) => c.id !== target.id);
		deleting = null;
		toasts.success(m.connections_connection_removed());
	}

	onMount(() => {
		void load();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-5 flex items-end justify-between">
		<div>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.common_connections()}</h1>
			<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
				{m.connections_providers_engines_catalogs_and_the_engines()}
			</p>
		</div>
		{#if canGlobal(authStore.user, 'create_connection')}
			<Button variant="primary" onclick={() => goto(resolve('connections/new'))}>
				{m.connections_new_connection()}
			</Button>
		{/if}
	</div>

	<div class="mb-5 flex items-center gap-2.5">
		<div class="w-64">
			<Input
				bind:value={search}
				placeholder={m.connections_search_connections()}
				ariaLabel={m.connections_search_connections()}
			/>
		</div>
		<div class="w-44">
			<Select
				bind:value={typeFilter}
				options={typeOptions}
				ariaLabel={m.connections_filter_type()}
			/>
		</div>
		<div class="w-44">
			<Select
				bind:value={sortKey}
				ariaLabel={m.connections_sort_by()}
				options={[
					{ value: 'name', label: m.connections_sort_name() },
					{ value: 'type', label: m.connections_sort_type() },
					{ value: 'newest', label: m.connections_sort_newest() }
				]}
			/>
		</div>
		<span class="ml-auto font-mono text-xs text-slate-600 dark:text-slate-300" role="status">
			{plural(filtered.length, m.connections_count_one, m.connections_count_other)}
		</span>
	</div>

	{#if loading}
		<div
			class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,320px),1fr))] gap-3"
			aria-label={m.connections_loading_connections()}
		>
			{#each [0, 1, 2] as item (item)}
				<Skeleton class="h-40 w-full" />
			{/each}
		</div>
	{:else if error}
		<ErrorState title={m.connections_could_not_load_connections()} message={error} onretry={load} />
	{:else if connections.length === 0}
		<!-- Nothing yet (#476): the first step, when the user may take it. -->
		<EmptyState
			title={m.connections_no_connections_yet()}
			description={m.connections_connect_a_catalog_manager_a_metastore_or_a_database()}
		>
			{#if canGlobal(authStore.user, 'create_connection')}
				<Button variant="primary" onclick={() => goto(resolve('connections/new'))}>
					{m.connections_new_connection()}
				</Button>
			{/if}
		</EmptyState>
	{:else if filtered.length === 0}
		<!-- Connections exist; only the search found none. -->
		<div role="status">
			<EmptyState
				title={m.connections_no_connection_matches({ query: search })}
				description={m.common_try_other_words_or_clear_the_search()}
			>
				<Button
					onclick={() => {
						search = '';
						typeFilter = '';
					}}
				>
					{m.common_clear_search()}
				</Button>
			</EmptyState>
		</div>
	{:else}
		<div class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,320px),1fr))] gap-3">
			{#each filtered as connection (connection.id)}
				{@const provider = providerOf(connection.type)}
				{@const ownEngines = enginesOf(connection.id)}
				{@const catalogsHere = catalogs[connection.id] ?? []}
				<article class="flex flex-col gap-3 rounded-lg border border-border bg-bg-panel p-4">
					<div class="flex items-center gap-2">
						<KindIcon kind={connection.type} family={provider?.family} size={20} />
						<div class="min-w-0 flex-1">
							<a
								class="block truncate text-left text-[13px] font-semibold hover:underline"
								href={resolve(`connections/${connection.id}`)}
							>
								{connection.name}
							</a>
							<div class="truncate font-mono text-[10px] text-slate-600 dark:text-slate-300">
								{provider?.label ?? connection.type}{summary(connection)
									? ` · ${summary(connection)}`
									: ''}
							</div>
						</div>
					</div>

					<div class="flex flex-wrap gap-1">
						{#if connection.credentials_read_only}
							<Badge tone="success">{m.connections_read_only_credentials()}</Badge>
						{/if}
						{#if connection.has_credentials}
							<Badge tone="neutral">{m.connections_credentials_stored()}</Badge>
						{/if}
						{#if catalogIdentity(provider, connection.config) === 'per_user'}
							<Badge tone="success">{m.connections_identity_per_user()}</Badge>
						{:else if catalogIdentity(provider, connection.config) === 'connection'}
							<Badge tone="warning">{m.connections_identity_connection()}</Badge>
						{/if}
					</div>

					{#if ownEngines.length > 0}
						<div class="text-[11px]">
							<span class="text-slate-600 dark:text-slate-300">{m.connections_engine()}</span>
							{#each ownEngines as engine (engine.id)}
								<span class="ml-1 inline-flex items-center gap-1 font-medium">
									<KindIcon kind={engine.kind} family="engine" size={14} />
									{engine.name}
								</span>
							{/each}
						</div>
					{/if}

					{#if cards[connection.id]?.status === 'loading'}
						<div role="status" aria-label={m.connections_loading_catalogs()}>
							<Skeleton class="h-4 w-2/3" />
						</div>
					{:else if cards[connection.id]?.status === 'error'}
						<p class="flex flex-wrap items-center gap-2 text-[11px] text-danger" role="alert">
							{m.connections_could_not_load_catalogs()}
							<Button size="sm" onclick={() => loadCatalogs(connection)}>{m.common_retry()}</Button>
						</p>
					{:else if catalogsHere.length > 0}
						<ul class="flex flex-col gap-1 text-[11px]">
							{#each catalogsHere as item (item.catalog.id)}
								<li class="flex items-center gap-1.5">
									<span class="font-mono">{item.catalog.name}</span>
									{#if item.catalog.metadata_sync_status}
										<StatusBadge
											kind="sync"
											status={syncStatus(item.catalog.metadata_sync_status)}
											title={m.connections_metadata_freshness()}
										/>
									{/if}
									{#if item.catalog.metadata_synced_at}
										<span class="text-slate-600 dark:text-slate-300">
											<RelativeTime at={item.catalog.metadata_synced_at} />
										</span>
									{/if}
									{#if item.bindings === null}
										<span class="text-danger">· {m.connections_bindings_unavailable()}</span>
									{:else if item.bindings.length > 0}
										<span class="text-slate-600 dark:text-slate-300">
											· {plural(
												item.bindings.length,
												m.connections_binding_count_one,
												m.connections_binding_count_other
											)}
										</span>
									{/if}
								</li>
							{/each}
						</ul>
					{/if}

					<div class="mt-auto flex flex-wrap gap-1.5">
						{#if can(connection, 'update')}
							<Button
								size="sm"
								onclick={() => {
									editing = connection;
									editOpen = true;
								}}
							>
								{m.connections_edit()}
							</Button>
						{/if}
						{#if can(connection, 'test')}
							<Button
								size="sm"
								loading={testingId === connection.id}
								onclick={() => test(connection)}
							>
								{m.connections_test()}
							</Button>
						{/if}
						{#if can(connection, 'create_catalog') && compatibleEngines(connection.type).length > 0}
							<Button size="sm" onclick={() => openAdd(connection)}>
								{m.connections_add_catalog()}
							</Button>
						{/if}
						<Button
							size="sm"
							onclick={() => {
								activity = connection;
								activityOpen = true;
							}}
						>
							{m.connections_activity()}
						</Button>
						{#if can(connection, 'delete')}
							<span
								title={ownEngines.length > 0 ? m.connections_delete_the_engine_first() : ''}
								class="inline-flex"
							>
								<Button
									size="sm"
									variant="danger"
									disabled={ownEngines.length > 0}
									onclick={() => {
										deleting = connection;
										deleteOpen = true;
									}}
								>
									{m.connections_delete()}
								</Button>
							</span>
						{/if}
					</div>
				</article>
			{/each}
		</div>
	{/if}
</div>

<Modal
	bind:open={testOpen}
	title={testTarget
		? `${m.connections_connection_test()}: ${testTarget.name}`
		: m.connections_connection_test()}
>
	{#if testError}
		<p class="text-[12px] text-danger" role="alert">{testError}</p>
	{:else if testResult}
		<ConnectionTestResult result={testResult} />
	{/if}
</Modal>

{#if editing}
	<EditConnectionDialog
		bind:open={editOpen}
		connection={editing}
		{providers}
		{engines}
		{support}
		onsaved={(updated) => {
			onSaved(updated);
			editing = null;
		}}
	/>
{/if}

{#if deleting}
	<ConfirmDialog
		bind:open={deleteOpen}
		title={m.connections_remove_connection()}
		resourceName={deleting.name}
		loadConsequences={loadDeleteConsequences}
		blocked={deleteBlocked}
		confirmLabel={m.connections_remove_connection()}
		typeToConfirm
		onconfirm={remove}
	>
		{#snippet details()}
			{#if deleteEngine}
				<a
					class="font-semibold text-primary hover:underline"
					href={resolve(`engines/${deleteEngine.id}`)}
				>
					{m.connections_open_engine({ name: deleteEngine.name })}
				</a>
			{/if}
		{/snippet}
	</ConfirmDialog>
{/if}

{#if adding}
	{@const addProvider = providerOf(adding.type)}
	{@const addSchema = addProvider?.catalog_schema ?? []}
	<Modal
		bind:open={addOpen}
		title={m.connections_add_catalog_to({ name: adding.name })}
		onclose={() => {
			adding = null;
		}}
	>
		<div class="flex flex-col gap-3">
			<Input
				label={m.connections_catalog_or_warehouse_name()}
				bind:value={addName}
				placeholder={m.connections_e_g_analytics()}
			/>
			<p class="text-[10px] text-slate-600 dark:text-slate-300">
				{m.connections_it_becomes_the_name_used_in_sql_on_the_fed()}
			</p>
			{#if addOutputs.length > 1}
				<p class="text-[11px] text-slate-600 dark:text-slate-300">
					{m.connections_catalogs_to_create({
						value: addOutputs.map((output) => output.trino_catalog_name).join(', ')
					})}
				</p>
			{/if}
			{#if addProvider && addSchema.length > 0}
				<ProviderForm provider={addProvider} schema={addSchema} bind:values={addConfig} />
			{/if}
		</div>
		{#snippet footer()}
			<div class="flex justify-end gap-2">
				<Button onclick={() => (adding = null)} disabled={addingBusy}>{m.common_cancel()}</Button>
				<Button
					variant="primary"
					loading={addingBusy}
					disabled={addingBusy ||
						!addName.trim() ||
						!addOutputsValid ||
						catalogValuesMissing(addSchema, addConfig)}
					onclick={addCatalog}
				>
					{m.common_add_catalog()}
				</Button>
			</div>
		{/snippet}
	</Modal>
{/if}

{#if activity}
	<Drawer
		size="lg"
		bind:open={activityOpen}
		title={m.connections_activity_2({ name: activity.name })}
		onclose={() => {
			activity = null;
		}}
	>
		<ActivityPanel resourceType="connection" resourceId={activity.id} />
	</Drawer>
{/if}
