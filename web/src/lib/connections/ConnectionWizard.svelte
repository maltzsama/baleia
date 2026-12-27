<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { can } from '#lib/authz/can.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import CheckIcon from '@lucide/svelte/icons/check';
	import XIcon from '@lucide/svelte/icons/x';
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import { onMount } from 'svelte';
	import { eachLimited } from '#lib/util/limit.js';
	import { providerDocs } from '#lib/links/docs.js';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import ExternalLink from '#lib/ui/patterns/ExternalLink.svelte';
	import UnsavedChanges from '#lib/ui/patterns/UnsavedChanges.svelte';
	import { trackChanges } from '#lib/util/changes.svelte.js';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import KindIcon from '#lib/ui/patterns/KindIcon.svelte';
	import {
		bindingSupport,
		ConnectionRequestError,
		createConnection,
		grantCatalogAccess,
		listEngines,
		listWorkspaces,
		listWorkspaceCatalogIds,
		loadCategories,
		loadProviders,
		testDraft,
		type BindingSupport,
		type Catalog,
		type CatalogConnection,
		type ConnectionCategory,
		type ConnectionDraft,
		type Engine,
		type TestResult,
		type Workspace
	} from './api';
	import ProviderForm from './ProviderForm.svelte';
	import { DIRECT, FEDERATED, type AccessMode } from './accessModes';
	import {
		canDirect,
		canFederated,
		databaseName,
		catalogDefaults,
		catalogOutputs as buildCatalogOutputs,
		catalogOutputsValid,
		catalogValuesMissing,
		initialValues,
		intentsFor,
		missingFields,
		needsCatalogs,
		normalizeEngineName,
		readsMetadata,
		isUsable,
		matchesProvider,
		roleLabel,
		statusLabel,
		type ConnectionProvider,
		type Usage
	} from './providers';

	let {
		ondone,
		nextActions = true
	}: {
		ondone?: (result: {
			connection: CatalogConnection;
			engine?: Engine;
			catalogs: Catalog[];
		}) => void;
		/** Offer Explore data and Write a query once the connection exists. */
		nextActions?: boolean;
	} = $props();

	// The steps, by name; the labels follow the language.
	const stepNames = $derived([
		m.connections_wizard_step_provider(),
		m.connections_wizard_step_settings(),
		m.connections_wizard_step_usage(),
		m.connections_wizard_step_test(),
		m.connections_wizard_step_done()
	]);

	let providers = $state<ConnectionProvider[]>([]);
	let categories = $state<ConnectionCategory[]>([]);
	let engines = $state<Engine[]>([]);
	let support = $state<Record<string, Record<string, BindingSupport>>>({});
	let loading = $state(true);
	let loadError = $state('');

	let step = $state(1);
	let provider = $state<ConnectionProvider | null>(null);
	let name = $state('');
	let values = $state<Record<string, string>>({});
	let secrets = $state<Record<string, string>>({});
	let credentialsReadOnly = $state(false);
	let accessMode = $state<AccessMode | null>(null);
	let bindEngineIds = $state<string[]>([]);
	let catalogName = $state('');
	let catalogValues = $state<Record<string, string>>({});

	// Credentials count as a change without being copied into the baseline
	// (#1236); once the connection exists there is nothing left to lose.
	const changes = trackChanges(() => ({
		provider: provider?.kind ?? '',
		name,
		values,
		hasSecrets: Object.values(secrets).some((value) => value !== ''),
		credentialsReadOnly,
		accessMode,
		bindEngineIds,
		catalogName,
		catalogValues
	}));

	let testing = $state(false);
	let testResult = $state<TestResult | null>(null);
	let testError = $state<ConnectionRequestError | null>(null);
	let testedSnapshot = $state('');
	let testRun = 0;

	let creating = $state(false);
	let createError = $state('');
	let created = $state<{
		connection: CatalogConnection;
		engine?: Engine;
		catalogs: Catalog[];
	} | null>(null);

	// The workspaces that can see the new catalogs, read after the connection is
	// created and after each grant: what to offer next depends on them (#1260).
	let access = $state<Record<string, string[]>>({});
	let engineCount = $state(0);
	let accessRun = 0;
	// Every workspace the person can open: the next actions look at all of them,
	// and the grant form only at those they may grant from.
	let workspaces = $state<Workspace[]>([]);
	let workspacesFailed = $state(false);
	let accessLoading = $state(false);
	let workspacesLoading = $state(false);
	let accessFailures = $state(0);
	const grantable = $derived(workspaces.filter((w) => w.allowed_actions.includes('manage_grants')));
	let grantCatalog = $state('');
	// Catalogs the engine has not applied yet: the connection is committed, but
	// they are not usable until the reconciler or a retry applies them.
	const unapplied = $derived(
		(created?.catalogs ?? []).filter(
			(c) => c.sync_status === 'error' || c.sync_status === 'pending'
		)
	);
	let grantWorkspace = $state('');
	let granting = $state(false);
	let grantError = $state<ConnectionRequestError | null>(null);
	// Anything that is not an API answer (the network, a bug) is still said.
	let grantMessage = $state('');
	let grants = $state<string[]>([]);

	async function load() {
		loading = true;
		loadError = '';
		try {
			const [providerResult, categoryResult, engineResult] = await Promise.allSettled([
				loadProviders(),
				loadCategories(),
				listEngines()
			]);
			if (providerResult.status === 'rejected') throw providerResult.reason;
			providers = providerResult.value;
			categories = categoryResult.status === 'fulfilled' ? categoryResult.value : [];
			engines = engineResult.status === 'fulfilled' ? engineResult.value : [];
			const loaded = await Promise.all(
				engines.map(async (engine) => {
					try {
						return [engine.id, await bindingSupport(engine.id)] as const;
					} catch {
						return [engine.id, {}] as const;
					}
				})
			);
			support = Object.fromEntries(loaded);
		} catch (e) {
			loadError = apiErrorMessage(e);
		} finally {
			loading = false;
		}
	}

	onMount(load);

	// Categories come from the registry, ordered for display (ADR 0021 D.10 /
	// CR-13). A provider with an unknown or empty category is grouped last.
	let search = $state('');
	const categoryLabel = (category: string | undefined) =>
		categories.find((c) => c.category === category)?.label;
	// An engine that needs a catalog connection is registered on the Engines page.
	const visibleProviders = $derived(
		providers.filter(
			(p) => !p.catalog_connection_types && matchesProvider(p, search, categoryLabel(p.category))
		)
	);

	const groups = $derived.by(() => {
		const out: {
			category: string;
			label: string;
			description: string;
			order: number;
			providers: ConnectionProvider[];
		}[] = [];
		for (const [index, category] of categories.entries()) {
			const inCategory = visibleProviders.filter((p) => p.category === category.category);
			if (inCategory.length === 0) continue;
			out.push({
				category: category.category,
				label: category.label,
				description: category.description ?? '',
				order: category.order ?? index,
				providers: inCategory
			});
		}
		const uncategorized = visibleProviders.filter(
			(p) => !categories.some((c) => c.category === p.category)
		);
		if (uncategorized.length > 0) {
			out.push({
				category: '',
				label: '',
				description: '',
				order: categories.length,
				providers: uncategorized
			});
		}
		out.sort((a, b) => a.order - b.order);
		return out;
	});

	const compatibleEngines = $derived(
		provider ? engines.filter((engine) => Boolean(support[engine.id]?.[provider!.kind])) : []
	);

	/** The data access modes the type declares, in registry order (D.2). */
	const modes = $derived(provider?.access_modes ?? []);

	const selectedSupport = $derived(
		provider && accessMode === FEDERATED && bindEngineIds.length > 0
			? support[bindEngineIds[0]]?.[provider.kind]
			: undefined
	);

	const connectors = $derived(selectedSupport?.connectors ?? []);
	/** The values each catalog of the type takes (its registration options). */
	const catalogSchema = $derived(provider?.catalog_schema ?? []);
	const catalogConfigMissing = $derived(catalogValuesMissing(catalogSchema, catalogValues));
	const reservedNames = $derived(selectedSupport?.reserved_names ?? []);
	const isDatabase = $derived(
		provider ? provider.config_schema.some((f) => f.key === 'database') : false
	);
	const catalogOutputs = $derived(
		buildCatalogOutputs(catalogName.trim() || name, connectors).map((output, index) => ({
			...output,
			connector: connectors[index]
		}))
	);
	const missing = $derived(provider ? missingFields(provider, values, secrets) : []);
	const snapshot = $derived(
		JSON.stringify({
			name,
			values,
			secrets,
			credentialsReadOnly,
			accessMode,
			bindEngineIds,
			catalogName,
			catalogValues
		})
	);
	const tested = $derived(testedSnapshot !== '' && testedSnapshot === snapshot);

	$effect(() => {
		if (testedSnapshot && testedSnapshot !== snapshot) testResult = null;
	});

	/** What the form holds right after a provider is chosen. */
	function blank(next: ConnectionProvider) {
		const declared = next.access_modes ?? [];
		return {
			name: '',
			values: initialValues(next),
			secrets: {} as Record<string, string>,
			credentialsReadOnly: false,
			accessMode: declared.length === 1 ? declared[0] : null,
			bindEngineIds: [] as string[],
			catalogName: '',
			catalogValues: catalogDefaults(next.catalog_schema ?? [])
		};
	}

	// Something the person typed or chose, apart from what the provider fills in.
	const edited = $derived.by(() => {
		if (!provider) return false;
		const filled = (record: Record<string, string>) =>
			Object.fromEntries(Object.entries(record).filter(([, value]) => value !== ''));
		return (
			JSON.stringify({
				name,
				values: filled(values),
				secrets: filled(secrets),
				credentialsReadOnly,
				accessMode,
				bindEngineIds,
				catalogName,
				catalogValues: filled(catalogValues)
			}) !==
			JSON.stringify({
				...blank(provider),
				values: filled(blank(provider).values),
				catalogValues: filled(blank(provider).catalogValues)
			})
		);
	});

	// The provider a person asked for while the form holds changes: it replaces
	// the current one only after they confirm.
	let switchTo = $state<ConnectionProvider | null>(null);
	let switchOpen = $state(false);

	function choose(next: ConnectionProvider) {
		if (!isUsable(next)) return;
		// The same provider again: nothing is cleared, the form is as it was left.
		if (provider?.kind === next.kind) {
			step = 2;
			return;
		}
		if (provider && edited) {
			switchTo = next;
			switchOpen = true;
			return;
		}
		apply(next);
	}

	async function confirmSwitch() {
		if (switchTo) apply(switchTo);
		switchTo = null;
	}

	function apply(next: ConnectionProvider) {
		provider = next;
		name = '';
		values = initialValues(next);
		secrets = {};
		credentialsReadOnly = false;
		// One declared mode is auto-selected; two are an explicit choice.
		const nextModes = next.access_modes ?? [];
		accessMode = nextModes.length === 1 ? nextModes[0] : null;
		bindEngineIds = [];
		catalogName = '';
		// An API older than catalog_schema omits it (a rolling upgrade).
		catalogValues = catalogDefaults(next.catalog_schema ?? []);
		testResult = null;
		testError = null;
		testedSnapshot = '';
		createError = '';
		created = null;
		step = 2;
	}

	function toUsage() {
		if (isDatabase) {
			const db = databaseName(values);
			if (db) {
				if (!catalogName) catalogName = db;
				name = name || db;
			}
		}
		step = 3;
	}

	function toggleEngine(engineId: string, checked: boolean) {
		if (checked) {
			bindEngineIds = [...bindEngineIds, engineId];
		} else {
			bindEngineIds = bindEngineIds.filter((id) => id !== engineId);
		}
	}

	function usage(): Usage {
		return { accessMode, bindEngineIds };
	}

	async function runTest() {
		if (!provider) return;
		const run = ++testRun;
		testing = true;
		testError = null;
		testResult = null;
		const snap = snapshot;
		try {
			const result = await testDraft({
				name,
				type: provider.kind,
				config: values,
				credentials: secrets,
				credentials_read_only: credentialsReadOnly,
				intents: intentsFor(provider, usage()),
				// The warehouse create() registers the catalog with, so the bind
				// check binds the same one.
				warehouse: needsCatalogs(usage()) ? catalogName.trim() || name : undefined,
				// The bind check binds the catalog configuration the catalogs will
				// be created with (a Kafka catalog's topics).
				catalog_config:
					accessMode === FEDERATED && catalogSchema.length > 0 ? catalogValues : undefined
			});
			if (run !== testRun || snap !== snapshot) return;
			testResult = result;
			if (result.success) testedSnapshot = snap;
		} catch (e) {
			if (run !== testRun || snap !== snapshot) return;
			testError =
				e instanceof ConnectionRequestError ? e : new ConnectionRequestError(apiErrorMessage(e));
		} finally {
			if (run === testRun) testing = false;
		}
	}

	async function create() {
		if (!provider || !tested) return;
		creating = true;
		createError = '';
		// A direct connection owns an engine named after it, so the name must
		// be usable as one; the user corrects it here instead of after the API
		// refused the request.
		if (accessMode === DIRECT && !normalizeEngineName(name)) {
			createError = m.connections_connectionwizard_connection_name_not_usable_as_engine();
			creating = false;
			return;
		}
		try {
			const draft: ConnectionDraft = {
				name,
				type: provider.kind,
				access_mode: accessMode ?? undefined,
				config: values,
				credentials: secrets,
				credentials_read_only: credentialsReadOnly
			};
			if (accessMode === FEDERATED) {
				const base = catalogName.trim() || name;
				const outputs = buildCatalogOutputs(base, connectors);
				if (!catalogOutputsValid(outputs)) {
					throw new Error(m.connections_connectionwizard_catalog_name_invalid());
				}
				if (outputs.some((o) => reservedNames.includes(o.trino_catalog_name))) {
					throw new Error(m.catalogs_that_name_is_reserved_by_the_engine());
				}
				draft.engine_ids = bindEngineIds;
				draft.catalog_registration = {
					catalogs: outputs,
					warehouse: base,
					description: '',
					config: catalogSchema.length > 0 ? catalogValues : undefined
				};
			}
			// One request registers everything: the backend creates the engine
			// (direct) or the catalogs and bindings (federated) with the
			// connection, in one transaction.
			const result = await createConnection(draft);
			const catalogs: Catalog[] = result.catalogs;
			created = { connection: result, engine: result.engine ?? undefined, catalogs };
			grantCatalog = catalogs[0]?.id ?? '';
			engineCount = result.engine ? 1 : accessMode === FEDERATED ? bindEngineIds.length : 0;
			access = {};
			step = 5;
			await loadWorkspaces();
		} catch (e) {
			createError = apiErrorMessage(e);
		} finally {
			creating = false;
		}
	}

	// Reads the workspaces, then who can see the new catalogs; either can fail
	// and be tried again without creating or granting anything twice.
	async function loadWorkspaces() {
		workspacesFailed = false;
		workspacesLoading = true;
		try {
			workspaces = await listWorkspaces();
		} catch {
			workspaces = [];
			workspacesFailed = true;
			return;
		} finally {
			workspacesLoading = false;
		}
		grantWorkspace = grantable[0]?.id ?? '';
		await refreshAccess();
	}

	async function refreshAccess() {
		if (!nextActions || !created) return;
		const run = ++accessRun;
		accessLoading = true;
		const ids = new Set(created.catalogs.map((catalog) => catalog.id));
		const seen: Record<string, string[]> = {};
		let failures = 0;
		await eachLimited(workspaces, 4, async (workspace) => {
			try {
				const visible = await listWorkspaceCatalogIds(workspace.id);
				seen[workspace.id] = visible.filter((id) => ids.has(id));
			} catch {
				failures += 1;
			}
		});
		if (run !== accessRun) return;
		access = seen;
		accessFailures = failures;
		accessLoading = false;
	}

	// What the next actions can open: the workspaces that see the catalogs.
	const seeing = $derived(workspaces.filter((w) => (access[w.id]?.length ?? 0) > 0));

	/**
	 * The workspace one action opens: one that sees the catalogs and lets the
	 * person do it, the current one first.
	 */
	function targetFor(action: 'view' | 'run') {
		// Nothing opens before the engine has applied the catalogs, and SQL needs an engine.
		if (unapplied.length > 0 || (action === 'run' && engineCount === 0)) return null;
		const allowed = seeing.filter((w) => can(w, action));
		return allowed.find((w) => w.id === workspaceStore.current?.id) ?? allowed[0] ?? null;
	}
	const exploreTarget = $derived(targetFor('view'));
	const queryTarget = $derived(targetFor('run'));

	/** Why the next action is not offered yet, in words; empty when it is. */
	function whyNot(action: 'view' | 'run'): string {
		if (unapplied.length > 0) return m.connections_wizard_next_not_applied();
		if (action === 'run' && engineCount === 0) return m.connections_wizard_next_no_engine();
		if (seeing.length === 0) {
			// A failed check is not "no access": the person is told to try again.
			if (accessFailures > 0) return m.connections_wizard_next_check_failed();
			return grantable.length > 0
				? m.connections_wizard_next_no_access()
				: m.connections_wizard_next_ask_admin();
		}
		const first = seeing[0];
		return action === 'run'
			? m.connections_wizard_next_cannot_run({ workspace: first.name })
			: m.connections_wizard_next_cannot_view({ workspace: first.name });
	}
	const exploreWhyNot = $derived(exploreTarget ? '' : whyNot('view'));
	const queryWhyNot = $derived(queryTarget ? '' : whyNot('run'));

	async function grant() {
		if (!grantCatalog || !grantWorkspace) return;
		granting = true;
		grantError = null;
		grantMessage = '';
		try {
			await grantCatalogAccess({
				catalogId: grantCatalog,
				workspaceId: grantWorkspace
			});
			const catalog = created?.catalogs.find((item) => item.id === grantCatalog);
			const workspace = grantable.find((item) => item.id === grantWorkspace);
			grants = [
				...grants,
				`${workspace?.name ?? grantWorkspace} → ${catalog?.name ?? m.connections_connectionwizard_the_catalog()}`
			];
			void refreshAccess();
		} catch (e) {
			grantError = e instanceof ConnectionRequestError ? e : null;
			if (!grantError) grantMessage = apiErrorMessage(e);
		} finally {
			granting = false;
		}
	}

	function finish() {
		if (created && ondone) ondone(created);
		else void goto(resolve('connections'));
	}

	function providerBadge(p: ConnectionProvider) {
		return statusLabel(p);
	}

	function providerBadgeTone(state: ConnectionProvider['status']['state']) {
		switch (state) {
			case 'experimental':
				return 'warning';
			case 'planned':
				return 'info';
			case 'unsupported':
			case 'not_applicable':
				return 'neutral';
			default:
				return 'neutral';
		}
	}
</script>

{#snippet stepper(current: number)}
	<nav aria-label={m.connections_wizard_progress()}>
		<ol class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px]">
			{#each stepNames as label, index (index)}
				{@const number = index + 1}
				{@const done = number < current}
				<li class="flex items-center gap-2">
					{#if done && !created && !creating}
						<button
							type="button"
							class="inline-flex items-center gap-1 rounded text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
							onclick={() => (step = number)}
						>
							<CheckIcon class="h-3 w-3" aria-hidden="true" />
							{label}
							<span class="sr-only">({m.connections_wizard_step_completed()})</span>
						</button>
					{:else}
						<span
							class="inline-flex items-center gap-1 {number === current
								? 'font-semibold text-text-main'
								: 'text-slate-600 dark:text-slate-300'}"
							aria-current={number === current ? 'step' : undefined}
						>
							{#if done}<CheckIcon class="h-3 w-3" aria-hidden="true" />{/if}
							{number}. {label}
							{#if done}<span class="sr-only">({m.connections_wizard_step_completed()})</span>{/if}
						</span>
					{/if}
					{#if number < stepNames.length}<span aria-hidden="true" class="text-slate-400">
							›
						</span>{/if}
				</li>
			{/each}
		</ol>
	</nav>
{/snippet}

<div class="mx-auto flex w-full max-w-[880px] flex-col gap-5">
	{#if loading}
		<div
			class="flex flex-col gap-3"
			aria-label={m.connections_connectionwizard_loading_providers()}
		>
			<Skeleton class="h-8 w-1/3" />
			<Skeleton class="h-24 w-full" />
			<Skeleton class="h-24 w-full" />
		</div>
	{:else if loadError}
		<div class="flex flex-col items-start gap-2">
			<ErrorPanel error={{ code: 'service_unavailable', message: loadError }} />
			<Button onclick={load}>{m.common_retry()}</Button>
		</div>
	{:else if step === 1}
		{@render stepper(1)}
		<header>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">
				{m.connections_connectionwizard_new_connection()}
			</h1>
			<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
				{m.connections_connectionwizard_choose_what_you_are_connecting_baleia()}
			</p>
		</header>

		<div class="flex flex-wrap items-end gap-3">
			<div class="w-full max-w-sm">
				<Input
					label={m.connections_wizard_search_providers()}
					type="search"
					bind:value={search}
					placeholder={m.connections_wizard_search_placeholder()}
				/>
			</div>
			<p class="pb-2 font-mono text-xs text-slate-600 dark:text-slate-300" role="status">
				{plural(
					visibleProviders.length,
					m.connections_wizard_providers_count_one,
					m.connections_wizard_providers_count_other
				)}
			</p>
		</div>

		{#if visibleProviders.length === 0}
			<div class="rounded-lg border border-border bg-bg-panel p-4 text-[12px]" role="status">
				<p>{m.connections_wizard_no_provider_matches({ query: search.trim() })}</p>
				<Button size="sm" class="mt-2" onclick={() => (search = '')}>
					{m.common_clear_search()}
				</Button>
			</div>
		{/if}

		{#each groups as group (group.category)}
			<section class="flex flex-col gap-2">
				<div>
					<h2
						class="text-[11px] font-bold uppercase tracking-[0.7px] text-slate-600 dark:text-slate-300"
					>
						{group.label}
					</h2>
					<p class="text-[11px] text-slate-600 dark:text-slate-300">{group.description}</p>
				</div>
				<div class="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
					{#each group.providers as p (p.kind)}
						{@const disabled = !isUsable(p)}
						{@const docs = providerDocs(p)}
						<div
							class="flex flex-col gap-2 rounded-lg border bg-bg-panel p-3 transition-colors duration-150 {provider?.kind ===
							p.kind
								? 'border-primary'
								: 'border-border'} {disabled ? '' : 'hover:border-primary'}"
						>
							<button
								type="button"
								data-testid="provider-card"
								class="flex flex-col gap-2 rounded text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary disabled:cursor-not-allowed disabled:opacity-50"
								{disabled}
								aria-pressed={provider?.kind === p.kind}
								onclick={() => choose(p)}
							>
								<span class="flex items-center gap-2">
									<KindIcon kind={p.kind} family={p.family} size={32} />
									<span class="flex-1 text-[13px] font-semibold">{p.label}</span>
									{#if providerBadge(p)}
										<Badge tone={providerBadgeTone(p.status.state)}>
											{providerBadge(p)}
										</Badge>
									{/if}
								</span>
								<span class="flex flex-wrap gap-1">
									{#each p.roles as role (role)}
										<Badge tone="info">{roleLabel(role)}</Badge>
									{/each}
								</span>
								{#if p.status.reason}
									<span class="text-[10px] text-slate-600 dark:text-slate-300">
										{p.status.reason}
									</span>
								{/if}
							</button>
							<div class="text-[11px]">
								<ExternalLink
									href={docs.href}
									label={docs.fallback
										? m.connections_wizard_docs_all()
										: m.connections_wizard_docs_for({ provider: p.label })}
								>
									{docs.fallback ? m.connections_wizard_docs_all() : m.connections_wizard_docs()}
								</ExternalLink>
							</div>
						</div>
					{/each}
				</div>
			</section>
		{/each}
	{:else if step === 2 && provider}
		{@render stepper(2)}
		<header class="flex items-center gap-3">
			<KindIcon kind={provider.kind} family={provider.family} size={22} />
			<div>
				<h1 class="text-xl font-semibold tracking-[-0.3px]">{provider.label}</h1>
				<p class="text-[12px] text-slate-600 dark:text-slate-300">
					{m.connections_connectionwizard_step_2_of_4_connection_settings()}
				</p>
			</div>
		</header>

		<div class="rounded-lg border border-border bg-bg-panel p-4">
			<Input
				label={m.connections_connectionwizard_connection_name()}
				bind:value={name}
				placeholder="e.g. analytics-prod"
			/>
			<div class="mt-3">
				<ProviderForm
					{provider}
					bind:values
					bind:secrets
					errors={testError?.fields ?? {}}
					allowReferences={compatibleEngines.length > 0}
				/>
			</div>
			<div class="mt-3 rounded-md border border-border bg-bg-toolbar px-3 py-2.5">
				<Checkbox
					label={m.connections_connectionwizard_these_credentials_cannot_modify_data()}
					bind:checked={credentialsReadOnly}
				/>
				<p class="mt-1 text-[10px] leading-relaxed text-slate-600 dark:text-slate-300">
					{m.connections_connectionwizard_assert_this_when_the_account_is()}
				</p>
			</div>
		</div>

		{#if missing.length > 0}
			<p class="text-[11px] text-slate-600 dark:text-slate-300">
				{m.connections_connectionwizard_fill_the_required_fields_to_continue()}
			</p>
		{/if}

		<div class="flex justify-between">
			<Button onclick={() => (step = 1)}>{m.connections_connectionwizard_back()}</Button>
			<Button variant="primary" disabled={!name.trim() || missing.length > 0} onclick={toUsage}>
				{m.connections_connectionwizard_continue()}
			</Button>
		</div>
	{:else if step === 3 && provider}
		{@render stepper(3)}
		<header>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">
				{m.connections_connectionwizard_how_will_you_use_it()}
			</h1>
			<p class="text-[13px] text-slate-600 dark:text-slate-300">
				{m.connections_connectionwizard_step_3_of_4_baleia_can()}
			</p>
		</header>

		<div class="flex flex-col gap-3">
			{#if readsMetadata(provider)}
				<div class="flex items-start gap-2 rounded-lg border border-border bg-bg-panel p-3">
					<Badge tone="success">{m.connections_connectionwizard_always_on()}</Badge>
					<p class="text-[12px] text-slate-600 dark:text-slate-300">
						{m.connections_connectionwizard_baleia_lists_the_catalogs_schemas_and()}
					</p>
				</div>
			{/if}

			{#if modes.length === 2}
				<fieldset class="flex flex-col gap-2">
					<legend class="sr-only">{m.connections_connectionwizard_how_will_you_use_it()}</legend>
					{#if canDirect(provider)}
						<label
							class="flex items-start gap-2 rounded-lg border bg-bg-panel p-3 {accessMode === DIRECT
								? 'border-primary'
								: 'border-border'}"
						>
							<input
								type="radio"
								name="access_mode"
								value="direct"
								class="mt-0.5 h-4 w-4 accent-primary"
								checked={accessMode === DIRECT}
								onchange={() => (accessMode = DIRECT)}
							/>
							<span>
								<span class="block text-[13px] font-semibold">
									{m.connections_connectionwizard_query_it_directly()}
								</span>
								<span class="block text-[11px] text-slate-600 dark:text-slate-300">
									{m.connections_connectionwizard_register_it_as_a_query_engine()}
								</span>
							</span>
						</label>
					{/if}
					{#if canFederated(provider)}
						<label
							class="flex items-start gap-2 rounded-lg border bg-bg-panel p-3 {accessMode ===
							FEDERATED
								? 'border-primary'
								: 'border-border'}"
						>
							<input
								type="radio"
								name="access_mode"
								value="federated"
								class="mt-0.5 h-4 w-4 accent-primary"
								checked={accessMode === FEDERATED}
								onchange={() => (accessMode = FEDERATED)}
							/>
							<span>
								<span class="block text-[13px] font-semibold">
									{m.connections_connectionwizard_expose_through_a_federated_engine()}
								</span>
								<span class="block text-[11px] text-slate-600 dark:text-slate-300">
									{m.connections_connectionwizard_bind_this_source_into_an_engine()}
								</span>
							</span>
						</label>
					{/if}
				</fieldset>
			{/if}

			{#if accessMode === FEDERATED}
				{#if compatibleEngines.length > 0}
					<div class="rounded-lg border border-border bg-bg-panel p-3">
						<p class="text-[13px] font-semibold">
							{m.connections_connectionwizard_expose_through_a_federated_engine()}
						</p>
						<p class="mb-2 text-[11px] text-slate-600 dark:text-slate-300">
							{m.connections_connectionwizard_bind_this_source_into_an_engine()}
						</p>
						{#each compatibleEngines as engine (engine.id)}
							<label class="flex items-center gap-2 py-1">
								<input
									type="checkbox"
									class="h-4 w-4 accent-primary"
									checked={bindEngineIds.includes(engine.id)}
									onchange={(e) => toggleEngine(engine.id, e.currentTarget.checked)}
								/>
								<KindIcon kind={engine.kind} family="engine" size={15} />
								<span class="text-[12px]">{engine.name}</span>
							</label>
						{/each}
					</div>
				{:else}
					<p class="text-[11px] text-slate-600 dark:text-slate-300">
						{m.connections_connectionwizard_no_federated_engine_can_bind_this()}
					</p>
				{/if}

				{#if bindEngineIds.length > 0}
					<div class="rounded-lg border border-border bg-bg-panel p-3">
						<p class="text-[13px] font-semibold">
							{m.connections_connectionwizard_catalogs_to_create()}
						</p>
						<p class="mb-2 text-[11px] text-slate-600 dark:text-slate-300">
							{isDatabase
								? m.connections_connectionwizard_each_database_becomes_one_catalog()
								: m.connections_connectionwizard_each_warehouse_or_catalog_name_from_the_so()}
						</p>
						<Input
							label={isDatabase
								? m.connections_connectionwizard_database_name()
								: m.connections_connectionwizard_warehouse_or_catalog_name()}
							bind:value={catalogName}
							placeholder={isDatabase ? 'postgres' : 'warehouse'}
						/>
						{#if catalogSchema.length > 0}
							<div class="mt-3" data-testid="catalog-config">
								<ProviderForm
									provider={provider!}
									schema={catalogSchema}
									bind:values={catalogValues}
								/>
							</div>
						{/if}
						{#if catalogOutputs.length > 0}
							<ul class="mt-2 flex flex-col gap-1 text-[11px] text-slate-600 dark:text-slate-300">
								{#each catalogOutputs as output (output.trino_catalog_name)}
									<li class="font-mono">
										{output.trino_catalog_name || output.name}
										<span class="text-slate-400 dark:text-slate-500"> · {output.connector}</span>
									</li>
								{/each}
							</ul>
						{/if}
					</div>
				{/if}
			{/if}
		</div>

		<div class="flex justify-between">
			<Button onclick={() => (step = 2)}>{m.connections_connectionwizard_back()}</Button>
			<Button
				variant="primary"
				disabled={(modes.length === 2 && accessMode === null) ||
					(accessMode === FEDERATED && bindEngineIds.length === 0) ||
					(accessMode === FEDERATED && catalogConfigMissing)}
				onclick={() => (step = 4)}
			>
				{m.connections_connectionwizard_continue()}
			</Button>
		</div>
	{:else if step === 4 && provider}
		{@render stepper(4)}
		<header>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">
				{m.connections_connectionwizard_test_and_create()}
			</h1>
			<p class="text-[13px] text-slate-600 dark:text-slate-300">
				{m.connections_connectionwizard_step_4_of_4_the_connection()}
			</p>
		</header>

		<div class="rounded-lg border border-border bg-bg-panel p-4">
			<div class="flex items-center gap-2">
				<Button variant="primary" loading={testing} disabled={testing} onclick={runTest}>
					{testing
						? m.connections_connectionwizard_testing()
						: m.connections_connectionwizard_test_connection()}
				</Button>
				{#if tested}
					<Badge tone="success">{m.connections_connectionwizard_tested()}</Badge>
				{:else if testResult && !testResult.success}
					<Badge tone="danger">{m.connections_connectionwizard_failed()}</Badge>
				{:else}
					<span class="text-[11px] text-slate-600 dark:text-slate-300">
						{m.connections_connectionwizard_editing_a_field_invalidates_the_test()}
					</span>
				{/if}
			</div>

			{#if testError}
				<div class="mt-3">
					<ErrorPanel error={{ code: 'internal', message: testError.message }} />
				</div>
			{/if}

			{#if testResult}
				<ul class="mt-3 flex flex-col gap-1.5">
					{#each testResult.checks ?? [] as check (check.name)}
						<li class="flex items-start gap-2 text-[12px]">
							<span
								class="mt-0.5 inline-flex h-4 w-4 items-center justify-center rounded-full text-[9px] font-bold {check.ok
									? 'bg-green-100 text-green-700'
									: 'bg-red-100 text-red-700'}"
							>
								{#if check.ok}
									<CheckIcon
										class="h-2.5 w-2.5"
										strokeWidth={3}
										aria-label={m.connections_connectionwizard_passed()}
									/>
								{:else}
									<XIcon
										class="h-2.5 w-2.5"
										strokeWidth={3}
										aria-label={m.connections_connectionwizard_failed()}
									/>
								{/if}
							</span>
							<span class="flex-1">
								{check.name}
								{#if check.skipped}<span class="text-slate-600 dark:text-slate-300">
										{m.connections_connectionwizard_skipped()}
									</span>{/if}
								{#if check.detail}
									<span class="block text-[10px] text-slate-600 dark:text-slate-300">
										{check.detail}
									</span>
								{/if}
								{#if check.error_code}
									<span class="block font-mono text-[10px] text-danger">{check.error_code}</span>
								{/if}
							</span>
						</li>
					{/each}
				</ul>
				{#if !testResult.success && testResult.error_message}
					<p class="mt-2 text-[11px] text-danger">{testResult.error_message}</p>
				{/if}
			{/if}
		</div>

		{#if createError}
			<div class="rounded-lg border border-danger/30 bg-red-50 p-3">
				<p class="text-[12px] text-danger">{createError}</p>
				{#if created}
					<p class="mt-1 text-[11px] text-slate-600 dark:text-slate-300">
						{m.connections_connectionwizard_the_connection_was_created_finish_the({
							name: created.connection.name
						})}
					</p>
					<Button class="mt-2" size="sm" onclick={finish}>
						{m.connections_connectionwizard_open_connections()}
					</Button>
				{/if}
			</div>
		{/if}

		<div class="flex justify-between">
			<Button onclick={() => (step = 3)} disabled={creating}>
				{m.connections_connectionwizard_back()}
			</Button>
			<div class="flex items-center gap-2">
				{#if !tested && !created}
					<span class="text-[11px] text-slate-600 dark:text-slate-300">
						{m.connections_connectionwizard_run_the_test_first()}
					</span>
				{/if}
				<Button
					variant="primary"
					loading={creating}
					disabled={!tested || creating || created !== null}
					onclick={create}
				>
					{m.connections_connectionwizard_create()}
				</Button>
			</div>
		</div>
	{:else if step === 5}
		{@render stepper(5)}
		<header>
			<div class="flex items-center gap-2">
				<Badge tone="success">{m.connections_connectionwizard_created()}</Badge>
				<h1 class="text-xl font-semibold tracking-[-0.3px]">{created?.connection.name}</h1>
			</div>
			{#if unapplied.length > 0}
				<p class="text-[13px] text-amber-700 dark:text-amber-300" role="status">
					{m.connections_connectionwizard_saved_but_not_applied({
						catalogs: unapplied.map((c) => c.name).join(', ')
					})}
				</p>
				{#if created}
					<a class="text-[13px] underline" href={resolve(`connections/${created.connection.id}`)}>
						{m.connections_connectionwizard_review_the_connection()}
					</a>
				{/if}
			{:else}
				<p class="text-[13px] text-slate-600 dark:text-slate-300">
					{m.connections_connectionwizard_the_connection_is_ready()}
				</p>
			{/if}
		</header>

		<div class="rounded-lg border border-border bg-bg-panel p-4 text-[13px]">
			<p>
				<KindIcon kind={created?.connection.type ?? ''} size={15} />
				<span class="ml-1 font-mono">{created?.connection.type}</span>
			</p>
			{#if created?.engine}
				<p class="mt-2">
					{m.connections_connectionwizard_engine()}
					<span class="font-semibold">{created.engine.name}</span>
					{m.connections_connectionwizard_registered_with_its_native_catalogs()}
				</p>
			{/if}
			{#if created?.catalogs.length}
				<p class="mt-2">
					{m.connections_connectionwizard_catalogs()}
					<span class="font-mono">{created.catalogs.map((c) => c.name).join(', ')}</span>
				</p>
			{/if}
		</div>

		{#if workspacesFailed}
			<div class="rounded-lg border border-danger/30 bg-red-50 p-3" role="alert">
				<p class="text-[12px] text-danger">{m.connections_wizard_workspaces_failed()}</p>
				<Button class="mt-2" size="sm" onclick={loadWorkspaces}>{m.common_retry()}</Button>
			</div>
		{/if}

		{#if created?.catalogs.length && grantable.length > 0}
			<section class="rounded-lg border border-border bg-bg-panel p-4">
				<h2 class="text-[13px] font-semibold">{m.connections_connectionwizard_grant_access()}</h2>
				<p class="mb-3 text-[11px] text-slate-600 dark:text-slate-300">
					{m.connections_connectionwizard_give_a_workspace_permission_to_query()}
				</p>
				<div class="grid gap-2 sm:grid-cols-2">
					<Select
						label={m.connections_connectionwizard_catalog()}
						bind:value={grantCatalog}
						options={created.catalogs.map((c) => ({ value: c.id ?? '', label: c.name ?? '' }))}
					/>
					<Select
						label={m.connections_connectionwizard_workspace()}
						bind:value={grantWorkspace}
						options={grantable.map((w) => ({ value: w.id, label: w.name }))}
					/>
				</div>
				<div class="mt-3 flex items-center gap-2">
					<Button variant="primary" loading={granting} disabled={granting} onclick={() => grant()}>
						{m.connections_connectionwizard_grant()}
					</Button>
					{#if grants.length > 0}
						<span class="text-[11px] text-slate-600 dark:text-slate-300">
							{plural(
								grants.length,
								m.connections_connectionwizard_grants_added_one,
								m.connections_connectionwizard_grants_added_other
							)}
						</span>
					{/if}
				</div>
				{#if grantError}
					<div class="mt-3">
						<ErrorPanel error={grantError} />
					</div>
				{:else if grantMessage}
					<p class="mt-3 text-[12px] text-danger" role="alert">{grantMessage}</p>
				{/if}
				{#if grants.length > 0}
					<ul class="mt-3 flex flex-col gap-1 text-[11px] text-slate-600 dark:text-slate-300">
						{#each grants as item (item)}
							<li>{item}</li>
						{/each}
					</ul>
				{/if}
			</section>
		{/if}

		{#if nextActions && created?.catalogs.length}
			<section
				class="rounded-lg border border-border bg-bg-panel p-4"
				aria-labelledby="wizard-next-heading"
			>
				<h2 id="wizard-next-heading" class="mb-3 text-[13px] font-semibold">
					{m.connections_wizard_next_title()}
				</h2>
				{#if workspacesLoading || accessLoading}
					<p class="text-[11px] text-slate-600 dark:text-slate-300" role="status">
						{m.connections_wizard_next_checking()}
					</p>
				{:else if !workspacesFailed}
					<ul class="flex flex-col gap-3 text-[12px]">
						<li>
							{#if exploreTarget}
								<a
									class="font-semibold text-primary hover:underline"
									href={resolve(
										`data?ws=${encodeURIComponent(exploreTarget.id)}&catalog=${encodeURIComponent(access[exploreTarget.id][0])}`
									)}
								>
									{m.connections_wizard_explore()}
								</a>
								<p class="text-[11px] text-slate-600 dark:text-slate-300">
									{m.connections_wizard_next_in_workspace({ workspace: exploreTarget.name })}
								</p>
							{:else}
								<span class="font-semibold text-slate-600 dark:text-slate-300">
									{m.connections_wizard_explore()}
								</span>
								<p class="text-[11px] text-slate-600 dark:text-slate-300">{exploreWhyNot}</p>
							{/if}
						</li>
						<li>
							{#if queryTarget}
								<a
									class="font-semibold text-primary hover:underline"
									href={resolve(`sql?ws=${encodeURIComponent(queryTarget.id)}`)}
								>
									{m.connections_wizard_query()}
								</a>
								<p class="text-[11px] text-slate-600 dark:text-slate-300">
									{m.connections_wizard_next_in_workspace({ workspace: queryTarget.name })}
								</p>
							{:else}
								<span class="font-semibold text-slate-600 dark:text-slate-300">
									{m.connections_wizard_query()}
								</span>
								<p class="text-[11px] text-slate-600 dark:text-slate-300">{queryWhyNot}</p>
							{/if}
						</li>
					</ul>
					{#if accessFailures > 0 && seeing.length === 0}
						<Button size="sm" class="mt-3" onclick={refreshAccess}>{m.common_retry()}</Button>
					{/if}
				{/if}
			</section>
		{/if}

		<div class="flex justify-end">
			<Button variant="primary" onclick={finish}>{m.connections_connectionwizard_done()}</Button>
		</div>
	{/if}
</div>

<ConfirmDialog
	bind:open={switchOpen}
	title={m.connections_wizard_switch_title()}
	resourceName={provider?.label ?? ''}
	consequences={[m.connections_wizard_switch_consequence()]}
	confirmLabel={m.connections_wizard_switch_confirm()}
	danger={false}
	onconfirm={confirmSwitch}
/>

<UnsavedChanges dirty={!created && changes.dirty} />
