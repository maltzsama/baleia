<script lang="ts">
	import { bindingModeLabel, originLabel } from '#lib/i18n/enumLabel.js';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { SvelteMap } from 'svelte/reactivity';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { applySelection } from '#lib/stores/selectionUrl.js';
	import { can } from '#lib/authz/can.js';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import type { components } from '#lib/api/schema.js';
	import ActivityPanel from '#lib/audit/ActivityPanel.svelte';
	import CatalogMaintenancePlan from '#lib/maintenance/CatalogMaintenancePlan.svelte';
	import {
		bindingProjection,
		bindingRemediation,
		bindingSupport,
		catalogGrants,
		catalogImpact,
		createBinding,
		deleteBinding,
		deleteCatalog,
		getBinding,
		getCatalog,
		grantCatalog,
		listSyncRuns,
		revokeCatalog,
		syncBinding,
		syncMetadata,
		updateBinding,
		updateCatalogMeta,
		type BindingProjection,
		type BindingSupport,
		type CatalogBinding,
		type CatalogGrant,
		type CatalogImpact,
		type CatalogSummary,
		type MetadataSyncRun
	} from '#lib/catalogs/admin.js';
	import { listCatalogBindings, listGrantableWorkspaces } from '#lib/connections/api.js';
	import { focusFirstInvalid } from '#lib/util/focusInvalid.js';
	import { listEngines, type Engine } from '#lib/engines/admin.js';
	import { poll, type PollController } from '#lib/util/poll.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import EngineBadge from '#lib/ui/patterns/EngineBadge.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import KeyValueEditor from '#lib/ui/patterns/KeyValueEditor.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';

	type Tab = 'overview' | 'bindings' | 'metadata' | 'maintenance' | 'access' | 'activity';
	const tabLabels: Record<Tab, () => string> = {
		overview: m.catalogs_detail_overview,
		bindings: m.catalogs_detail_bindings,
		metadata: m.catalogs_detail_metadata,
		maintenance: m.maintenance_title,
		access: m.catalogs_access,
		activity: m.catalogs_detail_activity
	};

	let { catalogId }: { catalogId: string } = $props();
	const engineNameRe = /^[a-z][a-z0-9_]{0,62}$/;

	let tab = $state<Tab>('overview');
	let catalog = $state<CatalogSummary | null>(null);
	let bindings = $state<CatalogBinding[]>([]);
	let engines = $state<Engine[]>([]);
	let runs = $state<MetadataSyncRun[]>([]);
	let grants = $state<CatalogGrant[]>([]);
	let workspaces = $state<{ id: string; name: string }[]>([]);
	let loading = $state(true);
	let error = $state('');

	let editOpen = $state(false);
	let editName = $state('');
	let editDescription = $state('');
	let saving = $state(false);
	let editError = $state('');

	let deleteOpen = $state(false);

	// Disabling or deleting a binding takes it off its engine: both ask first
	// (#1219). Enabling puts it back and needs no question.
	let bindingAction = $state<{ kind: 'disable' | 'delete'; binding: CatalogBinding } | null>(null);
	let bindingActionOpen = $state(false);

	let addOpen = $state(false);
	let supports = $state<Record<string, Record<string, BindingSupport>>>({});
	let addEngineId = $state('');
	let addConnector = $state('');
	let addName = $state('');
	let addProps = $state<Record<string, string>>({});
	let addError = $state('');
	let adding = $state(false);
	let addSupportLoading = $state(false);
	let addSupportError = $state('');

	let editBinding = $state<CatalogBinding | null>(null);
	let editBindingOpen = $state(false);
	let bindingName = $state('');
	let bindingEnabled = $state(true);
	let bindingProps = $state<Record<string, string>>({});
	let bindingError = $state('');
	let bindingSaving = $state(false);
	let editSupportLoading = $state(false);
	let editSupportError = $state('');
	let editSupportRequest = 0;

	let projection = $state<BindingProjection | null>(null);
	let projectionOpen = $state(false);
	let projectionLoading = $state(false);

	let syncing = $state(false);
	let syncError = $state('');

	let grantOpen = $state(false);
	let grantWorkspaceId = $state('');
	let grantWorkspaceError = $state('');
	let granting = $state(false);
	let grantError = $state('');
	let revokeOpen = $state(false);
	let revokeWorkspace = $state<CatalogGrant['workspace'] | null>(null);
	let revoking = $state(false);

	// Two-party flow: pending requests for this catalog and the discoverable flag.
	let pending = $state<components['schemas']['CatalogGrantItem'][]>([]);
	let pendingError = $state('');
	let refreshingPending = $state(false);
	let discoverable = $state(false);
	let discoverableSaving = $state(false);
	let acting = $state(false);

	const bindingPolls = new SvelteMap<string, PollController<CatalogBinding>>();
	/** The last action error of each binding row, cleared on the next attempt. */
	const bindingErrors = new SvelteMap<string, string>();
	let syncPoll: PollController<MetadataSyncRun[]> | undefined;
	let active = true;

	const canManageGrants = $derived(can(catalog, 'grant'));
	const grantBusy = $derived(acting || refreshingPending || granting || revoking);
	const providerKind = $derived(catalog?.provider_kind ?? '');
	const federated = $derived(engines.filter((engine) => engine.class === 'federated'));
	const support = $derived(supports[addEngineId] ?? {});
	const bindableEngines = $derived(
		federated.filter((engine) => (providerKind ? !!supports[engine.id]?.[providerKind] : false))
	);
	const connectors = $derived(providerKind ? (support[providerKind]?.connectors ?? []) : []);
	const reservedNames = $derived(providerKind ? (support[providerKind]?.reserved_names ?? []) : []);
	const editSupport = $derived(supports[editBinding?.engine_id ?? '']?.[providerKind]);

	function availableTabs(tableHealth: boolean) {
		return (Object.keys(tabLabels) as Tab[]).filter(
			(item) => item !== 'maintenance' || tableHealth
		);
	}

	function stopPolls() {
		for (const controller of bindingPolls.values()) controller.stop();
		bindingPolls.clear();
		syncPoll?.stop();
	}

	function engineFor(binding: CatalogBinding): Engine | undefined {
		return engines.find((engine) => engine.id === binding.engine_id);
	}

	async function load() {
		const id = catalogId;
		loading = true;
		error = '';
		try {
			const nextCatalog = await getCatalog(id);
			if (!active) return;
			const [nextEngines, nextBindings, nextRuns, nextGrants, nextWorkspaces] = await Promise.all([
				listEngines(),
				listCatalogBindings(id),
				listSyncRuns(id),
				catalogGrants(id),
				listGrantableWorkspaces()
			]);
			if (!active) return;
			catalog = nextCatalog;
			engines = nextEngines;
			bindings = nextBindings;
			runs = nextRuns;
			grants = nextGrants;
			discoverable = nextCatalog.discoverable ?? false;
			workspaces = nextWorkspaces.map((workspace) => ({
				id: workspace.id,
				name: workspace.name
			}));
			const requested = page.url.searchParams.get('tab');
			tab =
				availableTabs(nextCatalog.table_health).find((item) => item === requested) ?? 'overview';
			if (requested === 'maintenance' && tab !== requested) selectTab(tab);
			if (canManageGrants) void refreshPending(false);
		} catch (e) {
			if (active) error = apiErrorMessage(e);
		} finally {
			if (active) loading = false;
		}
	}

	function selectTab(next: Tab) {
		tab = next;
		// Preserve the other query params (e.g. ws) instead of rebuilding the
		// URL from scratch (#731). The pathname is dynamic, so resolve() cannot
		// type it (#29).
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(applySelection(new URL(page.url.href), { tab: next }), {
			replace: true,
			reset: false
		});
	}

	function normalizeName(name: string): string {
		let out = name
			.toLowerCase()
			.replace(/[^a-z0-9_]+/g, '_')
			.replace(/^_+|_+$/g, '');
		if (!/^[a-z]/.test(out)) out = `c_${out}`;
		return out.slice(0, 63);
	}

	function openAdd() {
		if (!catalog) return;
		addError = '';
		addOpen = true;
		addEngineId = '';
		addConnector = '';
		addProps = {};
		addName = normalizeName(catalog.name ?? '');
		void loadAddSupport();
	}

	async function loadEngineSupport(id: string) {
		if (supports[id]) return;
		const result = await bindingSupport(id);
		if (active) supports[id] = result;
	}

	async function loadAddSupport() {
		if (addSupportLoading) return;
		addSupportLoading = true;
		addSupportError = '';
		const results = await Promise.allSettled(
			federated.map((engine) => loadEngineSupport(engine.id))
		);
		if (!active) return;
		addSupportLoading = false;
		if (!addOpen) return;
		const failed = results.find((result) => result.status === 'rejected');
		if (failed) addSupportError = apiErrorMessage(failed.reason);
		if (!addEngineId) {
			addEngineId = bindableEngines[0]?.id ?? '';
			addConnector = support[providerKind]?.connectors[0] ?? '';
		}
	}

	function protectedKeyError(key: string, patterns: string[] = []) {
		// The binder publishes literal keys and '*' patterns and compares them case-insensitively.
		const match = patterns.some((pattern) => {
			const parts = pattern.split('*').map((part) => part.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
			return new RegExp(`^${parts.join('[^/]*')}$`, 'i').test(key);
		});
		return match ? m.keyvalueeditor_set_by_baleia_cannot_be_overridden() : undefined;
	}

	async function submitAdd() {
		if (!support[providerKind]) return;
		if (!catalog || !addEngineId || !addName || !addConnector) {
			addError = m.catalogs_choose_an_engine_connector_and_name();
			return;
		}
		if (!engineNameRe.test(addName)) {
			addError = m.catalogs_detail_name_must_match({ pattern: '^[a-z][a-z0-9_]{0,62}$' });
			return;
		}
		if (reservedNames.includes(addName)) {
			addError = m.catalogs_that_name_is_reserved_by_the_engine();
			return;
		}
		const protectedError = Object.keys(addProps)
			.map((key) => protectedKeyError(key, support[providerKind]?.protected_key_patterns))
			.find(Boolean);
		if (protectedError) {
			addError = protectedError;
			return;
		}
		adding = true;
		addError = '';
		try {
			const created = await createBinding(catalog.id ?? catalogId, {
				engine_id: addEngineId,
				engine_catalog_name: addName,
				connector: addConnector,
				extra_props: Object.keys(addProps).length > 0 ? addProps : undefined
			});
			bindings = [...bindings, created];
			addOpen = false;
			void pollBinding(created.id);
		} catch (e) {
			addError = apiErrorMessage(e);
		} finally {
			adding = false;
		}
	}

	async function pollBinding(id: string) {
		if (!active) return;
		bindingPolls.get(id)?.stop();
		const controller = poll(() => getBinding(id), {
			onValue: (current) => {
				if (bindingPolls.get(id) === controller) {
					bindings = bindings.map((binding) => (binding.id === id ? current : binding));
				}
			},
			until: (binding) =>
				['active', 'error', 'disabled'].includes(binding.lifecycle_state ?? 'pending'),
			intervals: [1000, 2000, 5000]
		});
		bindingPolls.set(id, controller);
		try {
			await controller.done;
		} finally {
			if (bindingPolls.get(id) === controller) bindingPolls.delete(id);
		}
	}

	function openEdit(binding: CatalogBinding) {
		editBinding = binding;
		bindingName = binding.engine_catalog_name;
		bindingEnabled = binding.enabled;
		bindingProps = { ...(binding.extra_props ?? {}) };
		bindingError = '';
		editBindingOpen = true;
		void loadEditSupport();
	}

	async function loadEditSupport() {
		const binding = editBinding;
		if (!binding) return;
		const request = ++editSupportRequest;
		editSupportLoading = true;
		editSupportError = '';
		try {
			await loadEngineSupport(binding.engine_id);
		} catch (e) {
			if (active && request === editSupportRequest) editSupportError = apiErrorMessage(e);
		} finally {
			if (active && request === editSupportRequest) editSupportLoading = false;
		}
	}

	async function submitEdit() {
		if (!editBinding || editSupportLoading || editSupportError || !editSupport) return;
		if (!engineNameRe.test(bindingName)) {
			bindingError = m.catalogs_detail_name_must_match({ pattern: '^[a-z][a-z0-9_]{0,62}$' });
			return;
		}
		const protectedError = Object.keys(bindingProps)
			.map((key) => protectedKeyError(key, editSupport?.protected_key_patterns))
			.find(Boolean);
		if (protectedError) {
			bindingError = protectedError;
			return;
		}
		bindingSaving = true;
		bindingError = '';
		try {
			const updated = await updateBinding(editBinding.id, {
				engine_catalog_name: bindingName,
				extra_props: bindingProps,
				enabled: bindingEnabled
			});
			bindings = bindings.map((binding) => (binding.id === updated.id ? updated : binding));
			editBinding = null;
			editBindingOpen = false;
			void pollBinding(updated.id);
		} catch (e) {
			bindingError = apiErrorMessage(e);
		} finally {
			bindingSaving = false;
		}
	}

	async function setBindingEnabled(binding: CatalogBinding, enabled: boolean) {
		const updated = await updateBinding(binding.id, { enabled });
		bindings = bindings.map((item) => (item.id === updated.id ? updated : item));
		void pollBinding(updated.id);
	}

	async function enableBinding(binding: CatalogBinding) {
		bindingErrors.delete(binding.id);
		try {
			await setBindingEnabled(binding, true);
		} catch (e) {
			if (active) bindingErrors.set(binding.id, apiErrorMessage(e));
		}
	}

	function askBinding(kind: 'disable' | 'delete', binding: CatalogBinding) {
		bindingErrors.delete(binding.id);
		bindingAction = { kind, binding };
		bindingActionOpen = true;
	}

	async function retry(binding: CatalogBinding) {
		bindingErrors.delete(binding.id);
		try {
			const updated = await syncBinding(binding.id);
			bindings = bindings.map((item) => (item.id === updated.id ? updated : item));
			void pollBinding(updated.id);
		} catch (e) {
			if (active) bindingErrors.set(binding.id, apiErrorMessage(e));
		}
	}

	async function removeBinding(binding: CatalogBinding) {
		await deleteBinding(binding.id);
		bindingPolls.get(binding.id)?.stop();
		bindingPolls.delete(binding.id);
		bindings = bindings.filter((item) => item.id !== binding.id);
	}

	// A failure throws: the dialog stays open and shows it.
	async function confirmBindingAction() {
		const action = bindingAction;
		if (!action) return;
		if (action.kind === 'disable') await setBindingEnabled(action.binding, false);
		else await removeBinding(action.binding);
	}

	const bindingActionEngine = $derived(
		bindingAction ? (engineFor(bindingAction.binding)?.name ?? bindingAction.binding.engine_id) : ''
	);
	const bindingActionConsequences = $derived.by(() => {
		if (!bindingAction) return [];
		const values = {
			engine: bindingActionEngine,
			name: bindingAction.binding.engine_catalog_name
		};
		return bindingAction.kind === 'disable'
			? [
					m.catalogs_detail_disable_binding_engine_stops(values),
					m.catalogs_detail_disable_binding_kept()
				]
			: [
					m.catalogs_detail_delete_binding_engine_stops(values),
					m.catalogs_detail_delete_binding_gone()
				];
	});

	async function openProjection(binding: CatalogBinding) {
		bindingErrors.delete(binding.id);
		projection = null;
		projectionOpen = true;
		projectionLoading = true;
		try {
			projection = await bindingProjection(binding.id);
		} catch (e) {
			// The drawer says nothing; the row that opened it carries the error.
			if (active) bindingErrors.set(binding.id, apiErrorMessage(e));
			projectionOpen = false;
		} finally {
			projectionLoading = false;
		}
	}

	async function syncNow() {
		const id = catalogId;
		syncing = true;
		syncError = '';
		try {
			await syncMetadata(id);
			if (!active) return;
			const nextRuns = await listSyncRuns(id);
			if (!active) return;
			runs = nextRuns;
			const controller = poll(() => listSyncRuns(id), {
				onValue: (current) => {
					if (active) runs = current;
				},
				until: ([run]) => !run || run.status !== 'running',
				intervals: [1000, 2000, 5000]
			});
			syncPoll = controller;
			try {
				await controller.done;
			} finally {
				syncPoll = undefined;
			}
			if (active) catalog = await getCatalog(id);
		} catch (e) {
			syncError = apiErrorMessage(e);
		} finally {
			syncing = false;
		}
	}

	function openEditCatalog() {
		if (!catalog || !can(catalog, 'update')) return;
		editName = catalog.name ?? '';
		editDescription = catalog.description ?? '';
		editError = '';
		editOpen = true;
	}

	async function submitEditCatalog() {
		if (!can(catalog, 'update')) return;
		const id = catalogId;
		saving = true;
		editError = '';
		try {
			await updateCatalogMeta(id, {
				name: editName.trim(),
				description: editDescription.trim() || null
			});
			if (!active) return;
			catalog = await getCatalog(id);
			editOpen = false;
		} catch (e) {
			editError = apiErrorMessage(e);
		} finally {
			saving = false;
		}
	}

	async function confirmDelete() {
		if (!can(catalog, 'delete')) return;
		await deleteCatalog(catalogId);
		if (active) void goto(resolve('catalogs'));
	}

	function openInExplorer() {
		// The path is resolved then extended with the catalog query (#730).
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(`${resolve('data')}?catalog=${encodeURIComponent(catalogId)}`);
	}

	async function submitGrant() {
		if (!canManageGrants || grantBusy) return;
		if (!grantWorkspaceId) {
			// Say what is missing instead of doing nothing (#1229).
			grantWorkspaceError = m.field_choose_one();
			void focusFirstInvalid();
			return;
		}
		const id = catalogId;
		granting = true;
		grantError = '';
		try {
			await grantCatalog(grantWorkspaceId, id);
			if (!active) return;
			grants = await catalogGrants(id);
			grantOpen = false;
		} catch (e) {
			grantError = apiErrorMessage(e);
		} finally {
			granting = false;
		}
	}

	async function revoke(workspaceId: string) {
		if (!canManageGrants || grantBusy) return;
		const id = catalogId;
		revoking = true;
		try {
			await revokeCatalog(workspaceId, id);
			if (active) grants = await catalogGrants(id);
		} finally {
			revoking = false;
		}
	}

	async function toggleDiscoverable() {
		if (discoverableSaving) return;
		const previous = discoverable;
		const next = !discoverable;
		// The checkbox follows the state, so the state moves first: a failed
		// save puts both back where the server has them (#1166).
		discoverable = next;
		discoverableSaving = true;
		try {
			const { error: err } = await client.PATCH('/catalogs/{catalog_id}/discoverable', {
				params: { path: { catalog_id: catalogId } },
				body: { discoverable: next }
			});
			if (err) {
				if (active) {
					discoverable = previous;
					toasts.error(apiErrorMessage(err));
				}
			}
		} catch (e) {
			if (active) {
				discoverable = previous;
				toasts.error(apiErrorMessage(e));
			}
		} finally {
			if (active) discoverableSaving = false;
		}
	}

	async function refreshPending(includeGrants: boolean) {
		if (!canManageGrants || refreshingPending || granting || revoking) return;
		const id = catalogId;
		refreshingPending = true;
		pendingError = '';
		try {
			const [pendingResult, grantsResult] = await Promise.allSettled([
				client.GET('/catalog-grants', { params: { query: { catalog_id: id } } }),
				includeGrants ? catalogGrants(id) : undefined
			]);
			if (!active) return;
			if (grantsResult.status === 'fulfilled' && grantsResult.value) grants = grantsResult.value;
			if (pendingResult.status === 'rejected') throw pendingResult.reason;
			if (pendingResult.value.error) throw pendingResult.value.error;
			pending = (pendingResult.value.data ?? []).filter((item) => item.state === 'pending');
			if (grantsResult.status === 'rejected') throw grantsResult.reason;
		} catch (e) {
			if (active) pendingError = apiErrorMessage(e);
		} finally {
			if (active) refreshingPending = false;
		}
	}

	async function actOnPending(item: components['schemas']['CatalogGrantItem'], approve: boolean) {
		if (!canManageGrants || grantBusy) return;
		acting = true;
		try {
			const { error: err } = approve
				? await client.POST('/catalog-grants/{workspace_id}/{catalog_id}/approve', {
						params: { path: { workspace_id: item.workspace_id, catalog_id: item.catalog_id } }
					})
				: await client.DELETE('/catalog-grants/{workspace_id}/{catalog_id}', {
						params: { path: { workspace_id: item.workspace_id, catalog_id: item.catalog_id } }
					});
			if (!active) return;
			if (err) {
				toasts.error(apiErrorMessage(err));
				return;
			}
			pending = pending.filter((request) => request.workspace_id !== item.workspace_id);
			await refreshPending(true);
		} catch (e) {
			if (active) toasts.error(apiErrorMessage(e));
		} finally {
			acting = false;
		}
	}

	function consequences(impact: CatalogImpact): string[] {
		return [
			m.catalogs_detail_binding_s_will_be_deprovisioned({ bindings: impact.bindings }),
			m.catalogs_detail_workspace_grant_s_and_saved_quer({
				grants: impact.grants,
				saved_queries_targeting: impact.saved_queries_targeting
			}),
			m.catalogs_detail_execution_s_are_running_now({
				running_executions: impact.running_executions
			})
		];
	}

	/**
	 * The delete dialog shows the impact as it is now, not as the page found
	 * it: adding a binding or changing a grant changes the counts (#1164).
	 */
	async function loadDeleteConsequences(): Promise<string[]> {
		return consequences(await catalogImpact(catalogId));
	}

	onMount(() => {
		void load();
		return () => {
			active = false;
			stopPolls();
		};
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	{#if loading && !catalog}
		<div class="flex flex-col gap-2" role="status" aria-label={m.catalogs_loading_the_catalog()}>
			{#each [0, 1, 2] as item (item)}
				<Skeleton class="h-14 w-full" />
			{/each}
		</div>
	{:else if error && !catalog}
		<ErrorState
			title={m.catalogs_detail_could_not_load_the_catalog()}
			message={error}
			onretry={load}
		/>
	{:else if catalog}
		<div class="mb-4 flex flex-wrap items-start justify-between gap-3">
			<div>
				<h1 class="text-xl font-semibold tracking-[-0.3px]">{catalog.name ?? catalogId}</h1>
				<p class="mt-1 text-[12px] text-slate-600 dark:text-slate-300">
					{originLabel(catalog.origin)} · {catalog.provider_kind ?? '—'} · {catalog.connection
						?.name ?? m.catalogs_connection_hidden()}
					{#if catalog.needs_attention}
						· <Badge tone="warning">{m.catalogs_detail_needs_attention()}</Badge>
					{/if}
				</p>
			</div>
			<div class="flex flex-wrap gap-2">
				{#if can(catalog, 'update')}
					<Button onclick={openEditCatalog}>{m.catalogs_detail_edit()}</Button>
				{/if}
				{#if can(catalog, 'delete')}
					<Button variant="danger" onclick={() => (deleteOpen = true)}>
						{m.catalogs_detail_delete()}
					</Button>
				{/if}
			</div>
		</div>

		<div
			class="mb-4 flex gap-1 border-b border-border"
			role="tablist"
			aria-label={m.catalogs_detail_catalog_tabs()}
		>
			{#each availableTabs(catalog.table_health) as value (value)}
				<button
					type="button"
					role="tab"
					aria-selected={tab === value}
					class="-mb-px border-b-2 px-3 py-1.5 text-[12px] font-semibold {tab === value
						? 'border-primary text-primary'
						: 'border-transparent text-slate-600 hover:text-text-main dark:text-slate-300'}"
					onclick={() => selectTab(value)}
				>
					{tabLabels[value]()}
				</button>
			{/each}
		</div>

		{#if tab === 'overview'}
			<div class="grid gap-4 lg:grid-cols-2">
				<div class="rounded-lg border border-border bg-bg-panel p-4">
					<h2 class="text-[13px] font-semibold">{m.catalogs_detail_catalog()}</h2>
					<dl class="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-[11px]">
						<dt class="text-slate-600 dark:text-slate-300">{m.catalogs_detail_description()}</dt>
						<dd>{catalog.description ?? '—'}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.catalogs_detail_origin()}</dt>
						<dd>{originLabel(catalog.origin)}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.catalogs_detail_source_ref()}</dt>
						<dd class="font-mono">{catalog.source_ref ?? '—'}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.catalogs_detail_namespaces()}</dt>
						<dd>{catalog.namespace_count ?? 0}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.catalogs_detail_tables()}</dt>
						<dd>{catalog.table_count ?? 0}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.catalogs_detail_enabled()}</dt>
						<dd>{catalog.enabled ? m.catalogs_detail_yes() : m.catalogs_detail_no()}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.catalogs_detail_created()}</dt>
						<dd>{catalog.created_at ? new Date(catalog.created_at).toLocaleString() : '—'}</dd>
					</dl>
					<div class="mt-3">
						<button
							type="button"
							class="text-[12px] text-primary hover:underline"
							onclick={openInExplorer}
						>
							{m.catalogs_detail_open_in_explorer()}
						</button>
					</div>
				</div>
				<div class="rounded-lg border border-border bg-bg-panel p-4">
					<h2 class="text-[13px] font-semibold">{m.catalogs_detail_metadata_freshness()}</h2>
					<p class="mt-2 text-[11px]">
						{#if catalog.metadata_synced_at}
							{m.catalogs_detail_last_pass()} <RelativeTime at={catalog.metadata_synced_at} />
						{:else}
							{m.catalogs_detail_no_metadata_pass_yet()}
						{/if}
					</p>
					{#if catalog.metadata_sync_status}
						<StatusBadge kind="metadataSync" status={catalog.metadata_sync_status} />
					{/if}
					{#if catalog.metadata_sync_error_code}
						<p class="mt-2 font-mono text-[11px] text-danger">{catalog.metadata_sync_error_code}</p>
					{/if}
					<div class="mt-3">
						{#if can(catalog, 'sync_metadata')}
							<Button loading={syncing} disabled={syncing} onclick={syncNow}>
								{m.catalogs_detail_sync_now()}
							</Button>
						{/if}
						{#if syncError}
							<p class="mt-2 text-[11px] text-danger" role="alert">{syncError}</p>
						{/if}
					</div>
				</div>
			</div>
		{:else if tab === 'bindings'}
			<div class="mb-3 flex items-center justify-between">
				<p class="text-[12px] text-slate-600 dark:text-slate-300">
					{m.catalogs_detail_adopted_and_native_bindings_are_read()}
				</p>
				{#if can(catalog, 'create_binding')}
					<Button variant="primary" onclick={openAdd}>{m.catalogs_detail_add_binding()}</Button>
				{/if}
			</div>
			{#if bindings.length === 0}
				<EmptyState
					title={m.catalogs_detail_no_bindings()}
					description={m.catalogs_detail_bind_this_catalog_into_a_federated()}
				/>
			{:else}
				<div class="flex flex-col gap-3">
					{#each bindings as binding (binding.id)}
						{@const engine = engineFor(binding)}
						<div class="rounded-lg border border-border bg-bg-panel p-4">
							<div class="flex flex-wrap items-start justify-between gap-2">
								<div>
									<div class="flex flex-wrap items-center gap-2">
										{#if engine}
											<EngineBadge {engine} />
										{/if}
										<span class="flex items-center gap-1 font-mono text-[12px]">
											{binding.engine_catalog_name}<CopyButton
												value={binding.engine_catalog_name}
												label={m.catalogs_detail_catalog_name()}
											/>
										</span>
										<span
											title={binding.mode === 'managed'
												? m.catalogs_created_and_maintained_by_baleia()
												: binding.mode === 'adopted'
													? m.catalogs_exists_in_the_engine_not_created_by_baleia()
													: m.catalogs_a_catalog_of_a_direct_engine()}
										>
											<Badge tone={binding.mode === 'managed' ? 'info' : 'neutral'}>
												{bindingModeLabel(binding.mode)}
											</Badge>
										</span>
									</div>
									<div class="mt-1 flex flex-wrap items-center gap-1.5">
										<StatusBadge
											kind="binding"
											status={binding.lifecycle_state ?? (binding.enabled ? 'active' : 'disabled')}
										/>
										{#if binding.sync_status}
											<Badge
												tone={binding.sync_status === 'synced'
													? 'success'
													: binding.sync_status === 'error'
														? 'danger'
														: 'neutral'}
											>
												{binding.sync_status}
											</Badge>
										{/if}
										{#if binding.connector}
											<span class="text-[10px] text-slate-600 dark:text-slate-300">
												{m.catalogs_detail_connector_named({ connector: binding.connector })}
											</span>
										{/if}
									</div>
								</div>
								{#if binding.mode === 'managed'}
									<div class="flex flex-wrap gap-1.5">
										{#if can(binding, 'sync')}
											<Button size="sm" onclick={() => retry(binding)}>
												{m.catalogs_detail_re_apply()}
											</Button>
										{/if}
										{#if can(binding, 'update')}
											<Button size="sm" onclick={() => openEdit(binding)}>
												{m.catalogs_detail_edit()}
											</Button>
											<Button
												size="sm"
												onclick={() =>
													binding.enabled ? askBinding('disable', binding) : enableBinding(binding)}
											>
												{binding.enabled ? m.catalogs_detail_disable() : m.catalogs_detail_enable()}
											</Button>
										{/if}
										{#if can(binding, 'delete')}
											<Button
												size="sm"
												variant="danger"
												onclick={() => askBinding('delete', binding)}
											>
												{m.catalogs_detail_delete()}
											</Button>
										{/if}
									</div>
								{/if}
							</div>
							{#if binding.last_error_code || binding.last_error_message}
								<div class="mt-3">
									<ErrorPanel
										error={{
											code: binding.last_error_code ?? 'engine_error',
											message:
												binding.last_error_message ?? bindingRemediation(binding.last_error_code)
										}}
									/>
									<p class="mt-1 text-[11px] text-slate-600 dark:text-slate-300">
										{bindingRemediation(binding.last_error_code)}
									</p>
								</div>
							{/if}
							{#if bindingErrors.get(binding.id)}
								<p class="mt-2 text-[11px] text-danger" role="alert">
									{bindingErrors.get(binding.id)}
								</p>
							{/if}
							<button
								type="button"
								class="mt-2 text-[11px] text-primary hover:underline"
								onclick={() => openProjection(binding)}
							>
								{m.catalogs_detail_show_projection()}
							</button>
						</div>
					{/each}
				</div>
			{/if}
		{:else if tab === 'metadata'}
			<div class="mb-3 flex items-center justify-between">
				<p class="text-[12px] text-slate-600 dark:text-slate-300">
					{m.catalogs_detail_every_pass_reads_namespaces_tables_and()}
				</p>
				{#if can(catalog, 'sync_metadata')}
					<Button loading={syncing} disabled={syncing} onclick={syncNow}>
						{m.catalogs_detail_sync_now()}
					</Button>
				{/if}
			</div>
			{#if syncError}
				<p class="mb-2 text-[11px] text-danger" role="alert">{syncError}</p>
			{/if}
			{#if runs.length === 0}
				<EmptyState
					title={m.catalogs_detail_no_metadata_run()}
					description={m.catalogs_detail_start_a_sync_to_build_the()}
				/>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.catalogs_detail_status()}</th>
								<th class="px-3 py-2">{m.catalogs_detail_started()}</th>
								<th class="px-3 py-2">{m.catalogs_detail_finished()}</th>
								<th class="px-3 py-2">{m.catalogs_detail_seen_changed_removed()}</th>
								<th class="px-3 py-2">{m.catalogs_detail_source()}</th>
								<th class="px-3 py-2">{m.catalogs_detail_error()}</th>
							</tr>
						</thead>
						<tbody>
							{#each runs as run (run.id)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-3 py-1.5"><StatusBadge kind="execution" status={run.status} /></td>
									<td class="px-3 py-1.5"><RelativeTime at={run.started_at} /></td>
									<td class="px-3 py-1.5">
										{#if run.finished_at}<RelativeTime at={run.finished_at} />{:else}—{/if}
									</td>
									<td class="px-3 py-1.5">
										{run.tables_seen ?? '—'} / {run.tables_changed ?? '—'} / {run.tables_removed ??
											'—'}
									</td>
									<td
										class="px-3 py-1.5"
										title={run.source_path === 'provider'
											? m.catalogs_read_from_the_catalog_source()
											: m.catalogs_introspected_through_a_binding()}
									>
										{run.source_path}
									</td>
									<td class="px-3 py-1.5 font-mono">{run.error_code ?? '—'}</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{:else if tab === 'access'}
			<div class="mb-3 flex items-center justify-between">
				<p class="text-[12px] text-slate-600 dark:text-slate-300">
					{m.catalogs_detail_workspaces_granted_this_catalog_owners_and()}
				</p>
				{#if canManageGrants}
					<Button
						variant="primary"
						disabled={grantBusy}
						onclick={() => {
							grantWorkspaceId = '';
							grantWorkspaceError = '';
							grantError = '';
							grantOpen = true;
						}}
					>
						{m.catalogs_detail_grant_access()}
					</Button>
				{/if}
			</div>
			{#if canManageGrants}
				<div class="mb-3 flex items-center gap-2 text-[12px]">
					<input
						id="discoverable"
						type="checkbox"
						checked={discoverable}
						disabled={discoverableSaving}
						onchange={toggleDiscoverable}
						class="h-4 w-4"
					/>
					<label for="discoverable">{m.catalogs_detail_discoverable()}</label>
				</div>
			{/if}
			{#if refreshingPending}
				<p role="status" class="mb-2 text-[12px]">{m.common_loading_2()}</p>
			{:else if pendingError}
				<ErrorState
					message={pendingError}
					onretry={grantBusy ? undefined : () => void refreshPending(true)}
				/>
			{/if}
			{#if pending.length > 0}
				<h2 class="mb-2 text-[12px] font-semibold">{m.settings_workspaces_detail_pending()}</h2>
				<div class="mb-3 overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<tbody>
							{#each pending as item (item.workspace_id)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-3 py-1.5">{item.workspace_name ?? item.workspace_id}</td>
									<td class="px-3 py-1.5 text-right">
										<button
											type="button"
											class="mr-3 hover:underline disabled:opacity-50"
											disabled={grantBusy}
											onclick={() => actOnPending(item, true)}
										>
											{m.settings_workspaces_detail_approve()}
										</button>
										<button
											type="button"
											class="text-danger hover:underline disabled:opacity-50"
											disabled={grantBusy}
											onclick={() => actOnPending(item, false)}
										>
											{m.settings_workspaces_detail_decline()}
										</button>
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
			{#if grants.length === 0 && pending.length === 0 && !pendingError && !refreshingPending}
				<EmptyState
					title={m.catalogs_detail_no_grants()}
					description={m.catalogs_detail_no_workspace_has_access_to_this()}
				/>
			{:else if grants.length > 0}
				<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.catalogs_detail_workspace()}</th>
								<th class="px-3 py-2">{m.catalogs_detail_granted()}</th>
								{#if canManageGrants}
									<th class="px-3 py-2 text-right">{m.catalogs_detail_actions()}</th>
								{/if}
							</tr>
						</thead>
						<tbody>
							{#each grants as grant (grant.workspace.id)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-3 py-1.5">{grant.workspace.name}</td>
									<td class="px-3 py-1.5"><RelativeTime at={grant.granted_at} /></td>
									{#if canManageGrants}
										<td class="px-3 py-1.5 text-right">
											<button
												type="button"
												class="text-danger hover:underline disabled:opacity-50"
												disabled={grantBusy}
												onclick={() => {
													revokeWorkspace = grant.workspace;
													revokeOpen = true;
												}}
											>
												{m.catalogs_detail_revoke()}
											</button>
										</td>
									{/if}
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{:else if tab === 'maintenance'}
			<CatalogMaintenancePlan {catalogId} readOnly={catalog.read_only} />
		{:else if tab === 'activity'}
			<ActivityPanel
				resourceType="catalog"
				resourceId={catalogId}
				title={m.catalogs_detail_catalog_activity()}
			/>
		{/if}
	{/if}
</div>

<Modal bind:open={editOpen} title={m.catalogs_edit_catalog()}>
	<div class="flex flex-col gap-3 text-[12px]">
		<Input label={m.common_name()} bind:value={editName} />
		<Input label={m.common_description()} bind:value={editDescription} />
		<p class="text-[11px] text-amber-700 dark:text-amber-300">
			{m.catalogs_bundles_and_metrics_reference_catalogs_by()}
		</p>
		{#if editError}<p class="text-danger" role="alert">{editError}</p>{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (editOpen = false)} disabled={saving}>{m.common_cancel()}</Button>
			<Button variant="primary" loading={saving} disabled={saving} onclick={submitEditCatalog}>
				{m.common_save()}
			</Button>
		</div>
	{/snippet}
</Modal>

<Modal bind:open={addOpen} title={m.catalogs_add_binding()}>
	<div class="flex flex-col gap-3 text-[12px]">
		{#if addSupportLoading}
			<p role="status">{m.catalogs_loading_binding_support()}</p>
		{:else if addSupportError}
			<ErrorState message={addSupportError} onretry={loadAddSupport} />
		{:else if bindableEngines.length === 0}
			<EmptyState title={m.catalogs_no_compatible_binding_engines()} />
		{/if}
		{#if bindableEngines.length > 0}
			<Select
				label={m.common_engine()}
				bind:value={addEngineId}
				options={bindableEngines.map((engine) => ({ value: engine.id, label: engine.name }))}
				onchange={() => (addConnector = support[providerKind]?.connectors[0] ?? '')}
			/>
			<Select
				label={m.common_connector()}
				bind:value={addConnector}
				options={connectors.map((connector) => ({ value: connector, label: connector }))}
			/>
			<Input label={m.catalogs_name_in_the_engine()} bind:value={addName} class="font-mono" />
			<div>
				<p class="mb-1 text-[11px] font-semibold">{m.catalogs_extra_properties()}</p>
				<KeyValueEditor
					bind:value={addProps}
					validateKey={(key) =>
						protectedKeyError(key, support[providerKind]?.protected_key_patterns)}
				/>
			</div>
		{/if}
		{#if addError}<p class="text-danger" role="alert">{addError}</p>{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (addOpen = false)} disabled={adding}>{m.common_cancel()}</Button>
			<Button
				variant="primary"
				loading={adding}
				disabled={adding || !addEngineId}
				onclick={submitAdd}
			>
				{m.catalogs_bind()}
			</Button>
		</div>
	{/snippet}
</Modal>

<Modal
	bind:open={editBindingOpen}
	title={m.catalogs_edit_binding()}
	onclose={() => (editBinding = null)}
>
	<div class="flex flex-col gap-3 text-[12px]">
		{#if editSupportLoading}
			<p role="status">{m.catalogs_loading_binding_support()}</p>
		{:else if editSupportError}
			<ErrorState message={editSupportError} onretry={loadEditSupport} />
		{:else if !editSupport}
			<EmptyState title={m.catalogs_no_compatible_binding_engines()} />
		{:else}
			<Input label={m.catalogs_name_in_the_engine()} bind:value={bindingName} class="font-mono" />
			<label class="flex items-center gap-2">
				<input type="checkbox" bind:checked={bindingEnabled} />
				{m.common_enabled()}
			</label>
			<div>
				<p class="mb-1 text-[11px] font-semibold">{m.catalogs_extra_properties()}</p>
				<KeyValueEditor
					bind:value={bindingProps}
					validateKey={(key) => protectedKeyError(key, editSupport?.protected_key_patterns)}
				/>
			</div>
		{/if}
		{#if bindingError}<p class="text-danger" role="alert">{bindingError}</p>{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button
				onclick={() => {
					editBinding = null;
					editBindingOpen = false;
				}}
				disabled={bindingSaving}
			>
				{m.common_cancel()}
			</Button>
			<Button
				variant="primary"
				loading={bindingSaving}
				disabled={bindingSaving || editSupportLoading || !!editSupportError || !editSupport}
				onclick={submitEdit}
			>
				{m.common_save()}
			</Button>
		</div>
	{/snippet}
</Modal>

<Modal bind:open={grantOpen} title={m.common_grant_catalog_access()}>
	<div class="flex flex-col gap-3 text-[12px]">
		<Select
			label={m.common_workspace()}
			bind:value={grantWorkspaceId}
			placeholder={m.catalogs_grant_choose_workspace()}
			error={grantWorkspaceError}
			onchange={() => (grantWorkspaceError = '')}
			options={workspaces.map((workspace) => ({ value: workspace.id, label: workspace.name }))}
		/>
		{#if grantError}<p class="text-danger" role="alert">{grantError}</p>{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (grantOpen = false)} disabled={granting}>{m.common_cancel()}</Button>
			<Button variant="primary" loading={granting} disabled={grantBusy} onclick={submitGrant}>
				{m.common_grant()}
			</Button>
		</div>
	{/snippet}
</Modal>

<Drawer size="lg" bind:open={projectionOpen} title={m.catalogs_binding_projection()}>
	{#if projectionLoading}
		<Skeleton class="h-24 w-full" />
	{:else if projection}
		<p class="text-[11px] text-slate-600 dark:text-slate-300">
			{m.catalogs_detail_connector()} <span class="font-mono">{projection.connector}</span>
			{#if projection.version}{m.catalogs_detail_version()}
				<span class="font-mono">{projection.version}</span>{/if}
		</p>
		<table class="mt-3 w-full text-left text-[11px]">
			<thead class="text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300">
				<tr>
					<th class="py-1">{m.catalogs_detail_property()}</th><th class="py-1">
						{m.catalogs_detail_value()}
					</th>
				</tr>
			</thead>
			<tbody>
				{#each Object.entries(projection.properties) as [key, value] (key)}
					<tr class="border-t border-border/60">
						<td class="py-1 font-mono">{key}</td>
						<td class="py-1 font-mono">{value}</td>
					</tr>
				{/each}
			</tbody>
		</table>
	{/if}
</Drawer>

<ConfirmDialog
	bind:open={revokeOpen}
	title={m.common_revoke_catalog_access()}
	resourceName={revokeWorkspace?.name ?? ''}
	confirmLabel={m.catalogs_detail_revoke()}
	consequences={[m.catalogs_detail_members_of_this_workspace_lose_access()]}
	onconfirm={async () => {
		if (revokeWorkspace) await revoke(revokeWorkspace.id);
	}}
/>

<ConfirmDialog
	bind:open={bindingActionOpen}
	title={bindingAction?.kind === 'disable'
		? m.catalogs_detail_disable_binding()
		: m.catalogs_detail_delete_binding()}
	resourceName={bindingAction
		? m.catalogs_detail_binding_on_engine({
				name: bindingAction.binding.engine_catalog_name,
				engine: bindingActionEngine
			})
		: ''}
	confirmLabel={bindingAction?.kind === 'disable'
		? m.catalogs_detail_disable()
		: m.catalogs_detail_delete()}
	consequences={bindingActionConsequences}
	onconfirm={confirmBindingAction}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title={m.catalogs_delete_catalog()}
	resourceName={catalog?.name ?? ''}
	confirmLabel={m.catalogs_detail_delete_catalog()}
	typeToConfirm
	loadConsequences={loadDeleteConsequences}
	onconfirm={confirmDelete}
/>
