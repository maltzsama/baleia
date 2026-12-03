<script lang="ts">
	import { apiErrorMessage } from '$lib/api/errors';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { m } from '$lib/paraglide/messages';
	import { authStore } from '$lib/stores/auth.svelte';
	import { canGlobal } from '$lib/authz/can';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { readUrlState, useUrlState, type UrlSpec } from '$lib/util/urlState.svelte';
	import Badge from '$lib/ui/Badge.svelte';
	import Button from '$lib/ui/Button.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorState from '$lib/ui/ErrorState.svelte';
	import Input from '$lib/ui/Input.svelte';
	import Modal from '$lib/ui/Modal.svelte';
	import Select from '$lib/ui/Select.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import EngineBadge from '$lib/ui/patterns/EngineBadge.svelte';
	import IconSelect from '$lib/ui/patterns/IconSelect.svelte';
	import RelativeTime from '$lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '$lib/ui/patterns/StatusBadge.svelte';
	import ProviderForm from '$lib/connections/ProviderForm.svelte';
	import { loadProviders } from '$lib/connections/api';
	import {
		initialValues,
		missingFields,
		normalizeEngineName,
		type ConnectionProvider
	} from '$lib/connections/providers';
	import { createEngine, listEngines, readOnlyGuarantee, type Engine } from '$lib/engines/admin';

	let engines = $state<Engine[]>([]);
	let providers = $state<ConnectionProvider[]>([]);
	let loading = $state(true);
	let error = $state('');

	// The filters are in the URL (#1265): a reload or a shared link restores them.
	const VIEW = {
		class: { param: 'class', allowed: ['federated', 'direct'] },
		kind: { param: 'kind', max: 64 },
		health: { param: 'health', allowed: ['ok', 'unreachable', 'unknown'] },
		state: { param: 'state', allowed: ['enabled', 'disabled'] }
	} satisfies UrlSpec;
	const initial = readUrlState(page.url, VIEW);
	let classFilter = $state(initial.class);
	let kindFilter = $state(initial.kind);
	let healthFilter = $state(initial.health);
	let enabledFilter = $state(initial.state);
	const urlState = useUrlState(VIEW, (next) => {
		classFilter = next.class;
		kindFilter = next.kind;
		healthFilter = next.health;
		enabledFilter = next.state;
	});
	$effect(() => {
		urlState.commit({
			class: classFilter,
			kind: kindFilter,
			health: healthFilter,
			state: enabledFilter
		});
	});

	let registerOpen = $state(false);
	let registerProviderKind = $state('');
	let registerName = $state('');
	let registerValues = $state<Record<string, string>>({});
	let registerSecrets = $state<Record<string, string>>({});
	let registering = $state(false);
	let registerError = $state('');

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
	// The empty state carries its own call to action, so the header one would repeat it.
	const emptyList = $derived(!loading && !error && engines.length === 0);
	const canRegister = $derived(
		canGlobal(authStore.user, 'create_connection') && engineProviders.length > 0
	);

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
		registering = true;
		registerError = '';
		try {
			// An engine is not a data source: its backing connection takes the engine's name.
			const name = normalizeEngineName(registerName.trim());
			const engine = await createEngine({
				name,
				connection: {
					name,
					type: registerProvider.kind,
					config: registerValues,
					credentials: registerSecrets,
					credentials_read_only: false
				}
			});
			registerOpen = false;
			void goto(resolve(`/engines/${engine.id}`));
		} catch (e) {
			registerError = apiErrorMessage(e);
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
		<EmptyState
			title={m.engines_no_engines_yet()}
			description={m.engines_a_trino_engine_is_usually_registered_by_the_deployment()}
		>
			<!-- The next step (#476): register one, or first add a database connection. -->
			{#if canRegister}
				<Button variant="primary" onclick={openRegister}>{m.engines_register_engine()}</Button>
			{:else if canGlobal(authStore.user, 'create_connection')}
				<Button variant="primary" onclick={() => goto(resolve('/connections/new'))}>
					{m.connections_new_connection()}
				</Button>
			{/if}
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

		{#if filtered.length === 0}
			<div role="status">
				<EmptyState
					title={m.engines_no_engine_matches()}
					description={m.common_change_or_clear_the_filters()}
				>
					<Button onclick={clearFilters}>{m.common_clear_filters()}</Button>
				</EmptyState>
			</div>
		{:else}
			<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
				<table class="w-full text-left text-[11px]">
					<thead
						class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
					>
						<tr>
							<th class="px-3 py-2">{m.engines_engine()}</th>
							<th class="px-3 py-2">{m.engines_version()}</th>
							<th class="px-3 py-2">{m.engines_health()}</th>
							<th class="px-3 py-2">{m.engines_connection()}</th>
							<th class="px-3 py-2 text-right">{m.engines_catalogs()}</th>
							<th class="px-3 py-2">{m.engines_read_only()}</th>
							<th class="px-3 py-2">{m.engines_state()}</th>
						</tr>
					</thead>
					<tbody>
						{#each filtered as engine (engine.id)}
							{@const chip = readOnlyGuarantee(engine)}
							<tr class="border-b border-border/60 last:border-b-0 hover:bg-bg-toolbar">
								<td class="px-3 py-2">
									<button
										type="button"
										class="text-left hover:underline"
										onclick={() => goto(resolve(`/engines/${engine.id}`))}
									>
										<EngineBadge {engine} />
									</button>
								</td>
								<td class="px-3 py-2 font-mono">{engine.version ?? '—'}</td>
								<td class="px-3 py-2">
									<div class="flex flex-col gap-0.5">
										<StatusBadge kind="engine" status={engineHealth(engine)} />
										{#if engine.health?.checked_at}
											<span class="text-[10px] text-slate-600 dark:text-slate-300">
												{m.engines_checked()}
												<RelativeTime at={engine.health.checked_at} />
											</span>
										{/if}
									</div>
								</td>
								<td class="px-3 py-2">
									{#if engine.connection}
										{engine.connection.name}
									{:else}
										<span class="font-mono">{engine.connection_id}</span>
									{/if}
								</td>
								<td class="px-3 py-2 text-right">{engine.catalog_count ?? 0}</td>
								<td class="px-3 py-2">
									<span title={chip.detail}><Badge tone={chip.tone}>{chip.label}</Badge></span>
								</td>
								<td class="px-3 py-2">
									<Badge tone={engine.enabled ? 'success' : 'neutral'}>
										{engine.enabled ? m.engines_enabled() : m.engines_disabled()}
									</Badge>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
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
				label: provider.label,
				kind: provider.kind
			}))}
			onchange={() => {
				registerValues = registerProvider ? initialValues(registerProvider) : {};
				registerSecrets = {};
			}}
		/>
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
		{/if}
		{#if registerError}
			<p class="text-danger" role="alert">{registerError}</p>
		{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (registerOpen = false)} disabled={registering}
				>{m.common_cancel()}</Button
			>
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
