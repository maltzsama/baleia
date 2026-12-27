<script lang="ts">
	import { bindingModeLabel, engineClassLabel } from '#lib/i18n/enumLabel.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import { untrack } from 'svelte';
	import { withParams } from '#lib/util/urlParams.js';
	import { page } from '$app/state';
	import { can } from '#lib/authz/can.js';
	import ActivityPanel from '#lib/audit/ActivityPanel.svelte';
	import {
		deleteEngine,
		discoverEngineCatalogs,
		engineBindings,
		listEngines,
		engineImpact,
		engineObservations,
		getEngine,
		listReconcileRuns,
		reconcileEngine,
		testEngine,
		updateEngine,
		type CatalogBinding,
		type DiscoverResult,
		type Engine,
		type EngineImpact,
		type EngineObservation,
		type ReconcileAction,
		type ReconcileRun,
		type TestResult
	} from '#lib/engines/admin.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import EngineBadge from '#lib/ui/patterns/EngineBadge.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';
	import { describeGuarantees } from '#lib/engines/guarantees.js';
	import EngineSettings from '#lib/engines/EngineSettings.svelte';
	import EngineReadiness from '#lib/engines/EngineReadiness.svelte';
	import CatalogAvailability from '#lib/engines/CatalogAvailability.svelte';
	import { engineRisk, type EngineRisk } from '#lib/engines/risk.js';
	import { hasEngineSettings } from '#lib/ui/patterns/kindIcon.js';

	type Tab = 'overview' | 'catalogs' | 'observed' | 'reconcile' | 'settings' | 'activity';

	const engineId = $derived(page.params.engine_id ?? '');

	// The tab follows the URL, so a reload, Back and Forward show what it names;
	// a click sets it at once and the navigation then confirms it.
	const TABS: readonly string[] = [
		'overview',
		'catalogs',
		'observed',
		'reconcile',
		'settings',
		'activity'
	];
	let engine = $state<Engine | null>(null);
	// The Settings tab exists only for an engine kind that has settings to change (#1258).
	const hasSettings = $derived(hasEngineSettings(engine?.kind));
	let tab = $derived<Tab>(
		TABS.includes(page.url.searchParams.get('tab') ?? '') &&
			(page.url.searchParams.get('tab') !== 'settings' || hasSettings)
			? (page.url.searchParams.get('tab') as Tab)
			: 'overview'
	);
	// What the caller may do with this engine, from the API (#1230).
	const mayTest = $derived(can(engine, 'test'));
	const mayUpdate = $derived(can(engine, 'update'));
	const mayDelete = $derived(can(engine, 'delete'));
	const mayReconcile = $derived(can(engine, 'reconcile'));
	let impact = $state<EngineImpact | null>(null);
	let risk = $state<EngineRisk>({ experimental: false, plaintext: false });
	let bindings = $state<CatalogBinding[]>([]);
	// Read again whenever the bindings are, and only for a withheld catalog.
	const allEngines = $derived(
		bindings.some((b) => b.withheld_reason) ? listEngines() : Promise.resolve([])
	);
	let observations = $state<EngineObservation[]>([]);
	let runs = $state<ReconcileRun[]>([]);
	let loading = $state(true);
	let error = $state('');

	let testOpen = $state(false);
	let testing = $state(false);
	let testResult = $state<TestResult | null>(null);
	let testError = $state('');

	let confirmOpen = $state(false);
	let pending = $state<'enable' | 'disable' | 'delete'>('disable');

	let discovering = $state(false);
	let discoverResult = $state<DiscoverResult | null>(null);
	let discoverError = $state('');

	let driftLoading = $state(false);
	let driftError = $state('');
	let report = $state<ReconcileRun | null>(null);
	let applyOpen = $state(false);

	let runDrawer = $state(false);
	let selectedRun = $state<ReconcileRun | null>(null);

	/**
	 * Bumped when the page moves to another engine. Every request captures it and
	 * drops its answer when it changed: SPA navigation between two engines reuses
	 * this component, so a late response of the previous engine must not land on
	 * the new one (#1223).
	 */
	let generation = 0;

	function resetForEngine() {
		generation++;
		engine = null;
		impact = null;
		risk = { experimental: false, plaintext: false };
		bindings = [];
		observations = [];
		runs = [];
		error = '';
		testOpen = false;
		testing = false;
		testResult = null;
		testError = '';
		confirmOpen = false;
		discovering = false;
		discoverResult = null;
		discoverError = '';
		driftLoading = false;
		driftError = '';
		report = null;
		applyOpen = false;
		runDrawer = false;
		selectedRun = null;
	}

	const federated = $derived(engine?.class === 'federated');
	const guarantees = $derived(engine ? describeGuarantees(engine) : []);
	// Apply needs a report of the engine on screen, never another engine's.
	const reportOfThisEngine = $derived(report?.engine_id === engineId ? report : null);
	const mutating = $derived(
		(reportOfThisEngine?.actions ?? []).filter((a) => a.kind !== 'none' && a.result !== 'reported')
	);

	function healthStatus(e: Engine): string {
		if (!e.enabled) return 'disabled';
		return e.health?.status ?? 'unknown';
	}

	function openData(catalogId: string) {
		// The path is resolved then extended with the catalog query (#757).
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(`${resolve('data')}?catalog=${encodeURIComponent(catalogId)}`);
	}

	async function load() {
		const id = engineId;
		if (!id) return;
		const gen = generation;
		loading = true;
		error = '';
		try {
			const nextEngine = await getEngine(id);
			if (gen !== generation) return;
			const nextImpact = await engineImpact(id);
			if (gen !== generation) return;
			const nextBindings = await engineBindings(id);
			if (gen !== generation) return;
			let nextObservations: EngineObservation[] = [];
			let nextRuns: ReconcileRun[] = [];
			if (nextEngine.class === 'federated') {
				nextObservations = await engineObservations(id);
				if (gen !== generation) return;
				nextRuns = await listReconcileRuns(id);
				if (gen !== generation) return;
			}
			engine = nextEngine;
			// Not awaited: the warnings must not hold the page back. One that
			// cannot be read is not shown.
			engineRisk(nextEngine).then(
				(next) => {
					if (gen === generation) risk = next;
				},
				() => undefined
			);
			impact = nextImpact;
			bindings = nextBindings;
			observations = nextObservations;
			runs = nextRuns;
		} catch (e) {
			if (gen === generation) error = apiErrorMessage(e);
		} finally {
			if (gen === generation) loading = false;
		}
	}

	async function refresh() {
		const id = engineId;
		if (!id) return;
		const gen = generation;
		const nextEngine = await getEngine(id);
		const nextImpact = await engineImpact(id);
		const nextBindings = await engineBindings(id);
		if (gen !== generation) return;
		engine = nextEngine;
		impact = nextImpact;
		bindings = nextBindings;
	}

	function selectTab(next: Tab) {
		tab = next;
		// SvelteKit navigation keeps its history state and the other parameters (#1235).
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(withParams(page.url, { tab: next }), {
			replace: true,
			reset: false
		});
	}

	async function runTest() {
		const id = engineId;
		if (!id) return;
		const gen = generation;
		testing = true;
		testError = '';
		testResult = null;
		try {
			const result = await testEngine(id);
			if (gen !== generation) return;
			testResult = result;
			testOpen = true;
			await refresh();
		} catch (e) {
			if (gen !== generation) return;
			testError = apiErrorMessage(e);
			testOpen = true;
		} finally {
			if (gen === generation) testing = false;
		}
	}

	function ask(action: 'enable' | 'disable' | 'delete') {
		pending = action;
		confirmOpen = true;
	}

	async function confirmAction() {
		const id = engineId;
		if (!id || !engine) return;
		if (pending === 'delete') {
			const gen = generation;
			await deleteEngine(id);
			// Leave for the list only if the user is still on the deleted engine.
			if (gen === generation) void goto(resolve('engines'));
			return;
		}
		await updateEngine(id, { enabled: pending === 'enable' });
		await refresh();
	}

	async function discover() {
		const id = engineId;
		if (!id) return;
		const gen = generation;
		discovering = true;
		discoverError = '';
		discoverResult = null;
		try {
			const result = await discoverEngineCatalogs(id);
			if (gen !== generation) return;
			discoverResult = result;
			await refresh();
		} catch (e) {
			if (gen === generation) discoverError = apiErrorMessage(e);
		} finally {
			if (gen === generation) discovering = false;
		}
	}

	async function checkDrift() {
		const id = engineId;
		if (!id) return;
		const gen = generation;
		driftLoading = true;
		driftError = '';
		try {
			const next = await reconcileEngine(id, true);
			if (gen !== generation) return;
			report = next;
			const history = await listReconcileRuns(id);
			if (gen !== generation) return;
			runs = history;
		} catch (e) {
			if (gen === generation) driftError = apiErrorMessage(e);
		} finally {
			if (gen === generation) driftLoading = false;
		}
	}

	async function applyDrift() {
		const id = engineId;
		// Apply works only on a report of the engine on screen.
		if (!id || !reportOfThisEngine) {
			applyOpen = false;
			return;
		}
		const gen = generation;
		try {
			const next = await reconcileEngine(id, false);
			if (gen !== generation) return;
			report = next;
			const history = await listReconcileRuns(id);
			if (gen !== generation) return;
			runs = history;
			applyOpen = false;
		} catch (e) {
			if (gen !== generation) return;
			driftError = apiErrorMessage(e);
			applyOpen = false;
		}
	}

	function counts(run: ReconcileRun): string {
		const out: Record<string, number> = {};
		for (const action of run.actions) out[action.kind] = (out[action.kind] ?? 0) + 1;
		return Object.entries(out)
			.map(([kind, n]) => `${kind} ${n}`)
			.join(' · ');
	}

	function actionTone(action: ReconcileAction): 'neutral' | 'success' | 'warning' | 'danger' {
		if (action.result === 'failed') return 'danger';
		if (action.kind === 'none') return 'neutral';
		return action.result === 'applied' ? 'success' : 'warning';
	}

	function consequences(): string[] {
		if (!engine || !impact) return [];
		if (pending === 'delete') {
			return [
				m.engines_detail_native_catalog_s_and_their_bindings({
					native_catalogs: impact.native_catalogs
				}),
				m.engines_detail_managed_binding_s_block_deletion_while({
					managed_bindings: impact.managed_bindings
				}),
				m.engines_detail_running_execution_s_block_deletion({
					running_executions: impact.running_executions
				}),
				m.engines_detail_grant_s_metric_s_and_saved({
					grants: impact.grants,
					metrics: impact.metrics,
					saved_queries_targeting: impact.saved_queries_targeting
				})
			];
		}
		return [
			pending === 'disable'
				? m.engines_detail_new_queries_stop_using_this_engine()
				: m.engines_detail_the_engine_becomes_available_for_queries(),
			m.engines_detail_native_catalog_s_managed_binding_s({
				native_catalogs: impact.native_catalogs,
				managed_bindings: impact.managed_bindings
			}),
			m.engines_detail_execution_s_are_running_now({
				running_executions: impact.running_executions
			})
		];
	}

	// Reload when the URL id changes (#739): SPA navigation between two engines
	// of the same route reuses this component, so onMount alone would keep stale
	// data under the new URL.
	$effect(() => {
		const id = engineId;
		if (!id) return;
		untrack(() => {
			resetForEngine();
			void load();
		});
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	{#if loading && !engine}
		<div class="flex flex-col gap-2" role="status" aria-label={m.engines_loading_the_engine()}>
			{#each [0, 1, 2] as item (item)}
				<Skeleton class="h-14 w-full" />
			{/each}
		</div>
	{:else if error}
		<ErrorState
			title={m.engines_detail_could_not_load_the_engine()}
			message={error}
			onretry={load}
		/>
	{:else if engine}
		<div class="mb-4 flex flex-wrap items-start justify-between gap-3">
			<div>
				<div class="flex items-center gap-2">
					<EngineBadge {engine} />
					{#if risk.experimental}
						<Badge tone="warning">{m.connections_status_experimental()}</Badge>
					{/if}
					<StatusBadge kind="engine" status={healthStatus(engine)} />
					{#if !engine.enabled}
						<Badge tone="neutral">{m.engines_detail_disabled()}</Badge>
					{/if}
				</div>
				<p class="mt-1 text-[12px] text-slate-600 dark:text-slate-300">
					{engine.connection?.name ?? engine.connection_id} · {plural(
						engine.catalog_count ?? 0,
						m.engines_detail_catalog_count_one,
						m.engines_detail_catalog_count_other
					)}
					{#if engine.health?.checked_at}
						{m.engines_detail_checked()} <RelativeTime at={engine.health.checked_at} />
					{/if}
				</p>
			</div>
			<div class="flex flex-wrap gap-2">
				{#if mayTest}
					<Button loading={testing} disabled={testing} onclick={runTest}>
						{m.engines_detail_test()}
					</Button>
				{/if}
				{#if mayUpdate}
					<Button onclick={() => ask(engine?.enabled ? 'disable' : 'enable')}>
						{engine.enabled ? m.engines_detail_disable() : m.engines_detail_enable()}
					</Button>
				{/if}
				{#if mayDelete}
					<Button variant="danger" onclick={() => ask('delete')}>
						{m.engines_detail_delete()}
					</Button>
				{/if}
			</div>
		</div>

		{#if risk.plaintext}
			<p
				class="mb-4 rounded-lg border border-danger bg-bg-panel p-3 text-[12px] font-semibold text-danger"
				role="alert"
			>
				{m.engines_detail_without_tls()}
			</p>
		{/if}

		<div
			class="mb-4 flex gap-1 border-b border-border"
			role="tablist"
			aria-label={m.engines_detail_engine_tabs()}
		>
			{#each [['overview', m.engines_detail_overview()], ['catalogs', m.engines_detail_catalogs()], ...(federated ? [['observed', m.engines_observed()], ['reconcile', m.settings_system_reconcile()]] : []), ...(hasSettings ? [['settings', m.engine_settings_tab()]] : []), ['activity', m.engines_detail_activity()]] as [value, label] (value)}
				<button
					type="button"
					role="tab"
					aria-selected={tab === value}
					class="-mb-px border-b-2 px-3 py-1.5 text-[12px] font-semibold {tab === value
						? 'border-primary text-primary'
						: 'border-transparent text-slate-600 hover:text-text-main dark:text-slate-300'}"
					onclick={() => selectTab(value as Tab)}
				>
					{label}
				</button>
			{/each}
		</div>

		{#if tab === 'overview'}
			{#if engine.identity_mode === 'per_user'}
				<EngineReadiness {engineId} />
			{/if}
			<div class="grid gap-4 lg:grid-cols-2">
				<div class="rounded-lg border border-border bg-bg-panel p-4">
					<h2 class="text-[13px] font-semibold">{m.engines_detail_details()}</h2>
					<dl class="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-[11px]">
						<dt class="text-slate-600 dark:text-slate-300">{m.engines_detail_kind()}</dt>
						<dd class="font-mono">{engine.kind}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.engines_detail_class()}</dt>
						<dd>{engineClassLabel(engine.class)}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.engines_detail_version()}</dt>
						<dd class="font-mono">{engine.version ?? '—'}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.engines_detail_connection()}</dt>
						<dd>{engine.connection?.name ?? engine.connection_id}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.engines_detail_identity_mode()}</dt>
						<dd>{engine.identity_mode}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.engines_detail_created()}</dt>
						<dd><RelativeTime at={engine.created_at} /></dd>
						{#if engine.health?.error_code}
							<dt class="text-slate-600 dark:text-slate-300">{m.engines_detail_last_error()}</dt>
							<dd class="font-mono text-danger">{engine.health.error_code}</dd>
						{/if}
					</dl>
				</div>
				<div class="rounded-lg border border-border bg-bg-panel p-4">
					<h2 class="text-[13px] font-semibold">{m.engines_detail_guarantees()}</h2>
					<ul class="mt-2 flex flex-col gap-2">
						{#each guarantees as guarantee (guarantee.title)}
							<li
								class="border-l-2 pl-2 {guarantee.tone === 'success'
									? 'border-success'
									: guarantee.tone === 'warning'
										? 'border-amber-500'
										: guarantee.tone === 'danger'
											? 'border-danger'
											: guarantee.tone === 'info'
												? 'border-primary'
												: 'border-border'}"
							>
								<span class="block text-[11px] font-semibold">{guarantee.title}</span>
								<span class="block text-[11px] text-slate-600 dark:text-slate-300">
									{guarantee.body}
								</span>
							</li>
						{/each}
					</ul>
				</div>
			</div>
		{:else if tab === 'catalogs'}
			<div class="mb-3 flex flex-wrap items-center justify-between gap-2">
				<p class="text-[12px] text-slate-600 dark:text-slate-300">
					{engine.class === 'direct'
						? m.engines_native_catalogs_discovered_on_this_engine()
						: m.engines_catalogs_hosted_by_this_engine_managed_by()}
				</p>
				{#if engine.class === 'direct' && mayUpdate}
					<Button loading={discovering} disabled={discovering} onclick={discover}>
						{m.engines_detail_discover_catalogs()}
					</Button>
				{/if}
			</div>
			{#if discoverResult}
				<div class="mb-3 rounded-lg border border-border bg-bg-panel p-3 text-[11px]">
					<p class="font-semibold">{m.engines_detail_discovery_finished()}</p>
					<p class="mt-1">
						{m.engines_detail_added({
							value: discoverResult.added.join(', ') || m.engines_detail_none()
						})}
					</p>
					<p>
						{m.engines_detail_disabled_2({
							value: discoverResult.disabled.join(', ') || m.engines_detail_none()
						})}
					</p>
					<p>
						{m.engines_detail_unchanged({
							value: discoverResult.unchanged.join(', ') || m.engines_detail_none()
						})}
					</p>
				</div>
			{/if}
			{#if discoverError}
				<p class="mb-3 text-[11px] text-danger" role="alert">{discoverError}</p>
			{/if}
			{#if bindings.length === 0}
				<EmptyState
					title={m.engines_detail_no_catalogs()}
					description={m.engines_detail_this_engine_has_no_binding_yet()}
				/>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.engines_detail_catalog()}</th>
								<th class="px-3 py-2">{m.engines_detail_mode()}</th>
								<th class="px-3 py-2">{m.engines_detail_status()}</th>
								<th class="px-3 py-2">{m.engines_detail_enabled()}</th>
								{#if engine.catalog_connection_id}
									<th class="px-3 py-2">{m.engines_detail_availability()}</th>
								{/if}
								<th class="px-3 py-2 text-right">{m.engines_detail_data()}</th>
							</tr>
						</thead>
						<tbody>
							{#each bindings as binding (binding.id)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-3 py-1.5 font-mono">{binding.engine_catalog_name}</td>
									<td class="px-3 py-1.5"><Badge tone="neutral">{binding.mode}</Badge></td>
									<td class="px-3 py-1.5">
										<StatusBadge
											kind="binding"
											status={binding.lifecycle_state ?? (binding.enabled ? 'active' : 'disabled')}
										/>
									</td>
									<td class="px-3 py-1.5">
										{binding.enabled ? m.engines_detail_yes() : m.engines_detail_no()}
									</td>
									{#if engine.catalog_connection_id}
										<td class="px-3 py-1.5">
											<CatalogAvailability
												{engine}
												{binding}
												engines={allEngines}
												onchanged={refresh}
											/>
										</td>
									{/if}
									<td class="px-3 py-1.5 text-right">
										<button
											type="button"
											class="text-primary hover:underline"
											onclick={() => openData(binding.catalog_id)}
										>
											{m.engines_detail_open_data()}
										</button>
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{:else if tab === 'observed'}
			{#if observations.length === 0}
				<EmptyState
					title={m.engines_detail_no_observation_yet()}
					description={m.engines_detail_the_observation_pass_fills_this_tab()}
				/>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.engines_detail_catalog()}</th>
								<th class="px-3 py-2">{m.engines_detail_connector()}</th>
								<th class="px-3 py-2">{m.engines_detail_mode()}</th>
								<th class="px-3 py-2">{m.engines_detail_present()}</th>
								<th class="px-3 py-2">{m.engines_detail_first_seen()}</th>
								<th class="px-3 py-2">{m.engines_detail_last_observed()}</th>
							</tr>
						</thead>
						<tbody>
							{#each observations as observation (observation.catalog_name)}
								<tr
									class="border-b border-border/60 last:border-b-0 {!observation.present &&
									observation.mode === 'managed'
										? 'bg-amber-50/60 dark:bg-[#241a06]/40'
										: ''}"
								>
									<td class="px-3 py-1.5 font-mono">{observation.catalog_name}</td>
									<td class="px-3 py-1.5">{observation.connector ?? '—'}</td>
									<td class="px-3 py-1.5">
										<Badge tone={observation.mode === 'managed' ? 'info' : 'neutral'}>
											{bindingModeLabel(observation.mode)}
										</Badge>
									</td>
									<td class="px-3 py-1.5">
										{#if observation.present}
											<Badge tone="success">{m.engines_detail_present()}</Badge>
										{:else}
											<Badge tone="warning">{m.engines_detail_missing()}</Badge>
										{/if}
									</td>
									<td class="px-3 py-1.5"><RelativeTime at={observation.first_seen_at} /></td>
									<td class="px-3 py-1.5"><RelativeTime at={observation.observed_at} /></td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{:else if tab === 'reconcile'}
			{#if mayReconcile}
				<div class="mb-3 flex flex-wrap gap-2">
					<Button loading={driftLoading} disabled={driftLoading} onclick={checkDrift}>
						{m.engines_detail_check_drift()}
					</Button>
					<span
						title={mutating.length === 0
							? m.engines_run_a_drift_check_with_changes_first()
							: undefined}
					>
						<Button
							variant="primary"
							disabled={mutating.length === 0}
							onclick={() => (applyOpen = true)}
						>
							{m.engines_detail_apply({ value: mutating.length > 0 ? `(${mutating.length})` : '' })}
						</Button>
					</span>
				</div>
			{/if}
			{#if driftError}
				<p class="mb-3 text-[11px] text-danger" role="alert">{driftError}</p>
			{/if}
			{#if reportOfThisEngine}
				{@const shown = reportOfThisEngine}
				<div class="mb-4 rounded-lg border border-border bg-bg-panel p-3">
					<p class="text-[12px] font-semibold">
						{shown.dry_run ? m.engines_dry_run() : m.engines_applied()} · {counts(shown) ||
							m.engines_no_actions()}
						{#if shown.max_actions != null}
							{m.engines_detail_cap({ max_actions: shown.max_actions })}
						{/if}
					</p>
					{#if shown.error}
						<p class="mt-1 text-[11px] text-danger">{shown.error}</p>
					{/if}
					<table class="mt-2 w-full text-left text-[11px]">
						<thead class="text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300">
							<tr>
								<th class="py-1">{m.engines_detail_catalog()}</th>
								<th class="py-1">{m.engines_detail_action()}</th>
								<th class="py-1">{m.engines_detail_reason()}</th>
								<th class="py-1">{m.engines_detail_result()}</th>
							</tr>
						</thead>
						<tbody>
							{#each shown.actions as action, index (`${action.catalog}-${action.kind}-${index}`)}
								<tr class="border-t border-border/60">
									<td class="py-1 font-mono">{action.catalog}</td>
									<td class="py-1"><Badge tone={actionTone(action)}>{action.kind}</Badge></td>
									<td class="py-1">{action.reason}</td>
									<td class="py-1">
										{action.result}{action.error_code ? ` (${action.error_code})` : ''}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
					{#if shown.adopted.length > 0}
						<p class="mt-2 text-[11px] text-slate-600 dark:text-slate-300">
							{m.engines_detail_adopted_never_changed_by_baleia()}
							<span class="font-mono">{shown.adopted.join(', ')}</span>
						</p>
					{/if}
				</div>
			{/if}

			<h2 class="mb-2 text-[13px] font-semibold">{m.engines_detail_run_history()}</h2>
			{#if runs.length === 0}
				<EmptyState
					title={m.engines_detail_no_reconcile_run()}
					description={m.engines_detail_check_drift_to_record_the_first()}
				/>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.engines_detail_started()}</th>
								<th class="px-3 py-2">{m.engines_detail_mode()}</th>
								<th class="px-3 py-2">{m.engines_detail_actions()}</th>
								<th class="px-3 py-2">{m.engines_detail_error()}</th>
							</tr>
						</thead>
						<tbody>
							{#each runs as run (run.id)}
								<tr
									class="cursor-pointer border-b border-border/60 last:border-b-0 hover:bg-bg-toolbar"
									onclick={() => {
										selectedRun = run;
										runDrawer = true;
									}}
									onkeydown={(e) => {
										if (e.key === 'Enter') {
											selectedRun = run;
											runDrawer = true;
										}
									}}
									tabindex="0"
								>
									<td class="px-3 py-1.5"><RelativeTime at={run.started_at} /></td>
									<td class="px-3 py-1.5">
										{run.dry_run ? m.engines_dry_run() : m.common_apply()}
									</td>
									<td class="px-3 py-1.5">{counts(run) || '—'}</td>
									<td class="px-3 py-1.5">{run.error ?? '—'}</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{:else if tab === 'settings' && engine}
			<EngineSettings
				{engine}
				onupdated={(updated) => {
					// An answer for another engine than the one on screen is dropped.
					if (updated.id === engineId) engine = { ...engine!, ...updated };
				}}
			/>
		{:else if tab === 'activity'}
			<ActivityPanel
				resourceType="engine"
				resourceId={engineId}
				title={m.engines_detail_engine_activity()}
			/>
		{/if}
	{/if}
</div>

<Modal bind:open={testOpen} title={m.engines_engine_test()}>
	{#if testError}
		<p class="text-[12px] text-danger" role="alert">{testError}</p>
	{:else if testResult}
		<div class="flex flex-col gap-2 text-[12px]">
			<p class="font-semibold">
				{testResult.success ? m.connections_all_checks_passed() : m.connections_checks_failed()}
				<span class="ml-1 font-normal text-slate-600 dark:text-slate-300">
					{m.common_milliseconds({ value: testResult.latency_ms })}
				</span>
			</p>
			{#if testResult.error_message}
				<p class="text-danger">{testResult.error_message}</p>
			{/if}
			<ul class="flex flex-col gap-1">
				{#each testResult.checks ?? [] as check (check.name)}
					<li class="flex items-start gap-2">
						<Badge tone={check.skipped ? 'neutral' : check.ok ? 'success' : 'danger'}>
							{check.skipped
								? m.statusbadge_skipped()
								: check.ok
									? 'OK'
									: m.engines_detail_failed()}
						</Badge>
						<span class="font-mono">{check.name}</span>
						<span class="text-slate-600 dark:text-slate-300">
							{check.detail ?? check.error_code ?? ''}
						</span>
					</li>
				{/each}
			</ul>
		</div>
	{/if}
</Modal>

<ConfirmDialog
	bind:open={confirmOpen}
	title={pending === 'delete'
		? m.engines_delete_engine()
		: pending === 'disable'
			? m.engines_disable_engine()
			: m.engines_enable_engine()}
	resourceName={engine?.name ?? ''}
	confirmLabel={pending === 'delete'
		? m.engines_delete_engine()
		: pending === 'disable'
			? m.engines_detail_disable()
			: m.engines_detail_enable()}
	typeToConfirm={pending === 'delete'}
	danger={pending !== 'enable'}
	consequences={consequences()}
	onconfirm={confirmAction}
/>

<ConfirmDialog
	bind:open={applyOpen}
	title={m.engines_apply_reconcile()}
	resourceName={engine?.name ?? ''}
	confirmLabel={m.engines_detail_apply_changes()}
	consequences={[
		...mutating.map((a) => `${a.kind} ${a.catalog} (${a.reason})`),
		m.engines_detail_at_most_changes_run_the_rest({
			engines_the_configured_cap: reportOfThisEngine?.max_actions ?? m.engines_the_configured_cap()
		}),
		m.engines_detail_catalogs_baleia_does_not_manage_are()
	]}
	onconfirm={applyDrift}
/>

<Drawer size="lg" bind:open={runDrawer} title={m.engines_reconcile_run()}>
	{#if selectedRun}
		<p class="text-[11px] text-slate-600 dark:text-slate-300">
			{selectedRun.dry_run ? m.engines_dry_run() : m.common_apply()}
			{m.engines_started()}
			<RelativeTime at={selectedRun.started_at} /> · {counts(selectedRun)}
		</p>
		{#if selectedRun.error}
			<p class="mt-2 text-[11px] text-danger">{selectedRun.error}</p>
		{/if}
		<table class="mt-3 w-full text-left text-[11px]">
			<thead class="text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300">
				<tr>
					<th class="py-1">{m.common_catalog()}</th>
					<th class="py-1">{m.common_action()}</th>
					<th class="py-1">{m.common_reason()}</th>
					<th class="py-1">{m.engines_result()}</th>
				</tr>
			</thead>
			<tbody>
				{#each selectedRun.actions as action, index (`${action.catalog}-${index}`)}
					<tr class="border-t border-border/60">
						<td class="py-1 font-mono">{action.catalog}</td>
						<td class="py-1">{action.kind}</td>
						<td class="py-1">{action.reason}</td>
						<td class="py-1">
							{action.result}{action.error_code ? ` (${action.error_code})` : ''}
						</td>
					</tr>
				{/each}
			</tbody>
		</table>
		{#if selectedRun.adopted.length > 0}
			<p class="mt-2 text-[11px]">
				{m.engines_adopted()} <span class="font-mono">{selectedRun.adopted.join(', ')}</span>
			</p>
		{/if}
	{/if}
</Drawer>
