<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import CatalogConnectionSelect from '#lib/engines/CatalogConnectionSelect.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { canGlobal } from '#lib/authz/can.js';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { readUrlState, useUrlState, type UrlSpec } from '#lib/util/urlState.svelte.js';
	import { plural } from '#lib/i18n/plural.js';
	import { sortFromParams, type SortState } from '#lib/util/sort.js';
	import DataTable from '#lib/ui/patterns/DataTable.svelte';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import EngineBadge from '#lib/ui/patterns/EngineBadge.svelte';
	import IconSelect from '#lib/ui/patterns/IconSelect.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';
	import ProviderForm from '#lib/connections/ProviderForm.svelte';
	import { loadProviders } from '#lib/connections/api.js';
	import {
		initialValues,
		missingFields,
		normalizeEngineName,
		type ConnectionProvider
	} from '#lib/connections/providers.js';
	import {
		createEngine,
		EngineAdminError,
		listEngines,
		readOnlyGuarantee,
		type Engine
	} from '#lib/engines/admin.js';

	let engines = $state<Engine[]>([]);
	let providers = $state<ConnectionProvider[]>([]);
	let loading = $state(true);
	let error = $state('');

	const SORT_KEYS = ['name', 'version', 'health', 'connection', 'catalogs', 'read_only', 'state'];
	// The filters and the sort are in the URL (#1265, #1267): a reload or a shared link restores them.
	const VIEW = {
		class: { param: 'class', allowed: ['federated', 'direct'] },
		kind: { param: 'kind', max: 64 },
		health: { param: 'health', allowed: ['ok', 'unreachable', 'unknown'] },
		state: { param: 'state', allowed: ['enabled', 'disabled'] },
		sort: { param: 'sort', fallback: 'name', allowed: SORT_KEYS },
		dir: { param: 'dir', fallback: 'asc', allowed: ['asc', 'desc'] }
	} satisfies UrlSpec;
	const initial = readUrlState(page.url, VIEW);
	let classFilter = $state(initial.class);
	let kindFilter = $state(initial.kind);
	let healthFilter = $state(initial.health);
	let enabledFilter = $state(initial.state);
	const sortOf = (view: { sort: string; dir: string }): SortState =>
		sortFromParams(view.sort, view.dir, SORT_KEYS) ?? { key: 'name', direction: 'asc' };
	let sort = $state<SortState>(sortOf(initial));
	const urlState = useUrlState(VIEW, (next) => {
		classFilter = next.class;
		kindFilter = next.kind;
		healthFilter = next.health;
		enabledFilter = next.state;
		sort = sortOf(next);
	});
	$effect(() => {
		urlState.commit({
			class: classFilter,
			kind: kindFilter,
			health: healthFilter,
			state: enabledFilter,
			sort: sort.key,
			dir: sort.direction
		});
	});

	let registerOpen = $state(false);
	let registerProviderKind = $state('');
	let registerName = $state('');
	let registerValues = $state<Record<string, string>>({});
	let registerSecrets = $state<Record<string, string>>({});
	let registerSource = $state('');
	let registering = $state(false);
	let registerError = $state('');
	// What the server refused, shown by its code.
	let registerRefusal = $state<{ code?: string; message?: string } | null>(null);

	const kinds = $derived([...new Set(engines.map((engine) => engine.kind))].sort());
	const filtered = $derived(
		engines.filter((engine) => {
			if (classFilter && engine.class !== classFilter) return false;
			if (kindFilter && engine.kind !== kindFilter) return false;
			if (healthFilter && engineHealth(engine) !== healthFilter) return false;
			if (enabledFilter === 'enabled' && !engine.enabled) return false;
			if (enabledFilter === 'disabled' && engine.enabled) return false;
			return true;
		})
	);
	const engineProviders = $derived(
		providers.filter(
			(provider) =>
				provider.roles.includes('federated_engine') &&
				(provider.status.state === 'supported' || provider.status.state === 'experimental')
		)
	);
	const registerProvider = $derived(
		engineProviders.find((provider) => provider.kind === registerProviderKind)
	);
	const experimentalKinds = $derived(
		new Set(
			providers
				.filter((provider) => provider.status.state === 'experimental')
				.map((provider) => provider.engine_kind ?? provider.kind)
		)
	);
	// The empty state carries its own call to action, so the header one would repeat it.
	const emptyList = $derived(!loading && !error && engines.length === 0);
	const canRegister = $derived(
		canGlobal(authStore.user, 'create_connection') && engineProviders.length > 0
	);

	const columns = [
		{
			key: 'name',
			get label() {
				return m.engines_engine();
			},
			sortable: true,
			primary: true
		},
		{
			key: 'version',
			get label() {
				return m.engines_version();
			},
			sortable: true
		},
		{
			key: 'health',
			get label() {
				return m.engines_health();
			},
			sortable: true
		},
		{
			key: 'connection',
			get label() {
				return m.engines_connection();
			},
			sortable: true
		},
		{
			key: 'catalogs',
			get label() {
				return m.engines_catalogs();
			},
			sortable: true,
			align: 'right' as const
		},
		{
			key: 'read_only',
			get label() {
				return m.engines_read_only();
			},
			sortable: true
		},
		{
			key: 'state',
			get label() {
				return m.engines_state();
			},
			sortable: true
		}
	];

	// Each column sorts by what its cell shows.
	function sortValue(row: Record<string, unknown>, key: string): unknown {
		const engine = row as unknown as Engine;
		switch (key) {
			case 'name':
				return engine.name;
			case 'version':
				return engine.version;
			case 'health':
				return engineHealth(engine);
			case 'connection':
				return engine.connection?.name ?? engine.connection_id;
			case 'catalogs':
				return engine.catalog_count ?? 0;
			case 'read_only':
				return readOnlyGuarantee(engine).label;
			default:
				return engine.enabled ? 1 : 0;
		}
	}

	function clearFilters() {
		classFilter = '';
		kindFilter = '';
		healthFilter = '';
		enabledFilter = '';
	}

	function engineHealth(engine: Engine): string {
		if (!engine.enabled) return 'disabled';
		return engine.health?.status ?? 'unknown';
	}

	async function load() {
		loading = true;
		error = '';
		try {
			[engines, providers] = await Promise.all([listEngines(), loadProviders()]);
		} catch (e) {
			error = apiErrorMessage(e);
		} finally {
			loading = false;
		}
	}

	function openRegister() {
		registerName = '';
		registerError = '';
		registerRefusal = null;
		registerSource = '';
		registerProviderKind = engineProviders[0]?.kind ?? '';
		registerValues = engineProviders[0] ? initialValues(engineProviders[0]) : {};
		registerSecrets = {};
		registerOpen = true;
	}

	async function submitRegister() {
		if (!registerProvider || !registerName.trim()) {
			registerError = m.engines_choose_a_kind_and_name_the_engine();
			return;
		}
		if (missingFields(registerProvider, registerValues, registerSecrets).length > 0) {
			registerError = m.connections_providerform_required();
			return;
		}
		const needsSource = Boolean(registerProvider.catalog_connection_types);
		if (needsSource && !registerSource) {
			registerError = m.engines_choose_a_catalog_connection();
			return;
		}
		registering = true;
		registerError = '';
		registerRefusal = null;
		try {
			// An engine is not a data source: its backing connection takes the engine's name.
			const name = normalizeEngineName(registerName.trim());
			const engine = await createEngine({
				name,
				catalog_connection_id: needsSource ? registerSource : undefined,
				connection: {
					name,
					type: registerProvider.kind,
					config: registerValues,
					credentials: registerSecrets,
					credentials_read_only: false
				}
			});
			registerOpen = false;
			void goto(resolve(`engines/${engine.id}`));
		} catch (e) {
			registerRefusal =
				e instanceof EngineAdminError
					? { code: e.code, message: e.detail }
					: { message: apiErrorMessage(e) };
		} finally {
			registering = false;
		}
	}

	onMount(load);
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4 flex flex-wrap items-end justify-between gap-3">
		<div>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.common_engines()}</h1>
			<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
				{m.engines_what_runs_your_sql_what_it_guarantees_and()}
			</p>
		</div>
		{#if canRegister && !emptyList}
			<Button variant="primary" onclick={openRegister}>{m.engines_register_engine()}</Button>
		{/if}
	</div>

	{#if loading}
		<div class="flex flex-col gap-2" role="status" aria-label={m.engines_loading_engines()}>
			{#each [0, 1, 2] as item (item)}
				<Skeleton class="h-12 w-full" />
			{/each}
		</div>
	{:else if error}
		<ErrorState title={m.engines_could_not_load_engines()} message={error} onretry={load} />
	{:else if engines.length === 0}
		<EmptyState title={m.engines_no_engines_yet()} description={m.engines_no_engines_description()}>
			<!-- The next step (#476): register one, or first add a database connection. -->
			<div class="flex flex-wrap justify-center gap-2">
				{#if canRegister}
					<Button variant="primary" onclick={openRegister}>{m.engines_register_engine()}</Button>
				{/if}
				{#if canGlobal(authStore.user, 'create_connection')}
					<Button
						variant={canRegister ? 'secondary' : 'primary'}
						onclick={() => goto(resolve('connections/new'))}
					>
						{m.connections_new_connection()}
					</Button>
				{/if}
			</div>
		</EmptyState>
	{:else}
		<div
			class="mb-3 grid gap-2 rounded-lg border border-border bg-bg-panel p-3 sm:grid-cols-2 lg:grid-cols-4"
		>
			<Select
				label={m.engines_class()}
				bind:value={classFilter}
				options={[
					{ value: '', label: m.monitoring_any() },
					{
						value: 'federated',
						get label() {
							return m.engines_federated();
						}
					},
					{
						value: 'direct',
						get label() {
							return m.engines_direct();
						}
					}
				]}
			/>
			<Select
				label={m.engines_kind()}
				bind:value={kindFilter}
				options={[
					{ value: '', label: m.monitoring_any() },
					...kinds.map((kind) => ({ value: kind, label: kind }))
				]}
			/>
			<Select
				label={m.engines_health()}
				bind:value={healthFilter}
				options={[
					{ value: '', label: m.monitoring_any() },
					{ value: 'ok', label: m.statusbadge_healthy() },
					{
						value: 'unreachable',
						get label() {
							return m.engines_unreachable();
						}
					},
					{
						value: 'unknown',
						get label() {
							return m.engines_unknown();
						}
					}
				]}
			/>
			<Select
				label={m.engines_state()}
				bind:value={enabledFilter}
				options={[
					{ value: '', label: m.monitoring_any() },
					{
						value: 'enabled',
						get label() {
							return m.engines_enabled();
						}
					},
					{
						value: 'disabled',
						get label() {
							return m.engines_disabled();
						}
					}
				]}
			/>
		</div>

		<DataTable
			{columns}
			rows={filtered.map((engine) => ({ ...engine }) as Record<string, unknown>)}
			rowKey={(row) => String(row.id)}
			rowHref={(row) => resolve(`engines/${row.id}`)}
			caption={m.common_engines()}
			bind:sort
			{sortValue}
			count={plural(filtered.length, m.engines_count_one, m.engines_count_other)}
			filtering={filtered.length === 0}
			onclear={clearFilters}
			filteredTitle={m.engines_no_engine_matches()}
		>
			{#snippet cell(row, column)}
				{@const engine = row as unknown as Engine}
				{#if column.key === 'name'}
					<EngineBadge {engine} />
					{#if experimentalKinds.has(engine.kind)}
						<Badge tone="warning">{m.connections_status_experimental()}</Badge>
					{/if}
				{:else if column.key === 'version'}
					<span class="font-mono">{engine.version ?? '—'}</span>
				{:else if column.key === 'health'}
					<div class="flex flex-col gap-0.5">
						<StatusBadge kind="engine" status={engineHealth(engine)} />
						{#if engine.health?.checked_at}
							<span class="text-[10px] text-slate-600 dark:text-slate-300">
								{m.engines_checked()}
								<RelativeTime at={engine.health.checked_at} />
							</span>
						{/if}
					</div>
				{:else if column.key === 'connection'}
					{#if engine.connection}
						{engine.connection.name}
					{:else}
						<span class="font-mono">{engine.connection_id}</span>
					{/if}
				{:else if column.key === 'catalogs'}
					{engine.catalog_count ?? 0}
				{:else if column.key === 'read_only'}
					{@const chip = readOnlyGuarantee(engine)}
					<span title={chip.detail}><Badge tone={chip.tone}>{chip.label}</Badge></span>
				{:else if column.key === 'state'}
					<Badge tone={engine.enabled ? 'success' : 'neutral'}>
						{engine.enabled ? m.engines_enabled() : m.engines_disabled()}
					</Badge>
				{/if}
			{/snippet}
		</DataTable>
	{/if}
</div>

<Modal bind:open={registerOpen} title={m.engines_register_engine()}>
	<div class="flex flex-col gap-3 text-[12px]">
		<p class="text-slate-600 dark:text-slate-300">
			{m.engines_you_are_registering_a_query_engine()}
		</p>
		<IconSelect
			label={m.engines_provider()}
			bind:value={registerProviderKind}
			options={engineProviders.map((provider) => ({
				value: provider.kind,
				label:
					provider.status.state === 'experimental'
						? `${provider.label} (${m.connections_status_experimental()})`
						: provider.label,
				kind: provider.kind
			}))}
			onchange={() => {
				registerValues = registerProvider ? initialValues(registerProvider) : {};
				registerSecrets = {};
				registerSource = '';
				registerError = '';
				registerRefusal = null;
			}}
		/>
		{#if registerProvider?.status.state === 'experimental'}
			<p class="text-warning">{m.engines_experimental_may_change()}</p>
		{/if}
		<Input
			label={m.engines_engine_name()}
			bind:value={registerName}
			placeholder={m.engines_trino_production()}
			class="font-mono"
		/>
		{#if registerProvider}
			<ProviderForm
				provider={registerProvider}
				bind:values={registerValues}
				bind:secrets={registerSecrets}
				disabled={registering}
			/>
			{#if registerProvider.catalog_connection_types}
				{#key registerProvider.kind}
					<CatalogConnectionSelect
						types={registerProvider.catalog_connection_types}
						bind:value={registerSource}
						disabled={registering}
					/>
				{/key}
			{/if}
		{/if}
		{#if registerRefusal}
			<ErrorPanel error={registerRefusal} scope="registration" open />
		{/if}
		{#if registerError}
			<p class="text-danger" role="alert">{registerError}</p>
		{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (registerOpen = false)} disabled={registering}>
				{m.common_cancel()}
			</Button>
			<Button
				variant="primary"
				loading={registering}
				disabled={registering}
				onclick={submitRegister}
			>
				{m.common_register()}
			</Button>
		</div>
	{/snippet}
</Modal>
