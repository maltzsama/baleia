<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { can } from '#lib/authz/can.js';
	import { resolve } from '$app/paths';
	import ActivityPanel from '#lib/audit/ActivityPanel.svelte';
	import {
		createCatalog,
		deleteConnection,
		getConnection,
		bindingSupport,
		getConnectionImpact,
		listConnectionCatalogs,
		listEngines,
		loadProviders,
		testStored,
		type BindingSupport,
		type Catalog,
		type CatalogConnection,
		type Engine,
		type TestResult
	} from '#lib/connections/api.js';
	import ConnectionTestResult from '#lib/connections/ConnectionTestResult.svelte';
	import EditConnectionDialog from '#lib/connections/EditConnectionDialog.svelte';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import { connectionDeleteImpact } from '#lib/connections/deleteImpact.js';
	import ProviderForm from '#lib/connections/ProviderForm.svelte';
	import {
		catalogDefaults,
		catalogOutputs,
		catalogOutputsValid,
		catalogValuesMissing,
		type ConnectionProvider
	} from '#lib/connections/providers.js';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import EngineBadge from '#lib/ui/patterns/EngineBadge.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	let { connectionId }: { connectionId: string } = $props();
	let active = true;

	let conn = $state<CatalogConnection | null>(null);
	let catalogs = $state<Catalog[]>([]);
	let engines = $state<Engine[]>([]);
	let loading = $state(true);
	let error = $state('');

	let testOpen = $state(false);
	let testResult = $state<TestResult | null>(null);
	let testError = $state('');
	let testing = $state(false);
	/** Advances on each save; a stored-test answer from the earlier configuration is dropped. */
	let configVersion = 0;

	let editOpen = $state(false);

	let catalogOpen = $state(false);
	let catalogName = $state('');
	let catalogWarehouse = $state('');
	let support = $state<BindingSupport | null>(null);
	let catalogSaving = $state(false);
	let catalogError = $state('');
	let catalogConfig = $state<Record<string, string>>({});
	let providers = $state<ConnectionProvider[]>([]);
	const provider = $derived(providers.find((p) => p.kind === conn?.type));
	/** The values each catalog of this connection's type takes. */
	const catalogSchema = $derived(provider?.catalog_schema ?? []);

	let deleteOpen = $state(false);
	// A connection that backs an engine cannot be deleted until the engine is (#1231).
	let deleteBlocked = $state(false);
	let deleteEngine = $state<{ id: string; name: string } | null>(null);
	/** The latest impact read; the answer to an older one is dropped. */
	let deleteLoad = 0;

	const engine = $derived(engines.find((item) => item.connection_id === connectionId));
	const readOnly = $derived(conn?.credentials_read_only ?? false);
	/** What the edit dialog reads to tell whether a federated engine can bind this type. */
	const editSupport = $derived.by(() => {
		const federated = engines.find((item) => item.class === 'federated');
		return federated && conn && support ? { [federated.id]: { [conn.type]: support } } : {};
	});

	async function load() {
		const id = connectionId;
		loading = true;
		error = '';
		try {
			const nextConnection = await getConnection(id);
			if (!active) return;
			const [nextCatalogs, nextEngines] = await Promise.all([
				listConnectionCatalogs(id),
				listEngines()
			]);
			if (!active) return;
			conn = nextConnection;
			catalogs = nextCatalogs;
			engines = nextEngines;
			const federated = nextEngines.find((item) => item.class === 'federated');
			if (federated) {
				const supports = await bindingSupport(federated.id);
				if (active) support = supports[nextConnection.type] ?? null;
			}
		} catch (e) {
			if (active) error = apiErrorMessage(e);
		} finally {
			if (active) loading = false;
		}
	}

	async function runTest() {
		if (!connectionId) return;
		const version = configVersion;
		testing = true;
		testError = '';
		testResult = null;
		try {
			const result = await testStored(connectionId);
			if (version !== configVersion) return;
			testResult = result;
			testOpen = true;
		} catch (e) {
			if (version !== configVersion) return;
			testError = apiErrorMessage(e);
			testOpen = true;
		} finally {
			if (version === configVersion) testing = false;
		}
	}

	async function openEdit() {
		catalogError = '';
		await ensureProviders();
		if (providers.length === 0) {
			toasts.error(catalogError);
			return;
		}
		editOpen = true;
	}

	/**
	 * Loads the provider metadata the Add catalog dialog needs (its
	 * catalog_schema). A failure is shown in the dialog, which can be reopened
	 * to retry, and never hides the connection's other data.
	 */
	async function ensureProviders() {
		if (providers.length > 0) return;
		try {
			providers = await loadProviders();
		} catch (e) {
			catalogError = apiErrorMessage(e);
		}
	}

	async function openCatalog() {
		catalogError = '';
		await ensureProviders();
		if (!active) return;
		catalogName = (conn?.name ?? '').replace(/[^a-zA-Z0-9_]+/g, '_');
		catalogWarehouse = '';
		catalogConfig = catalogDefaults(catalogSchema);
		catalogOpen = true;
	}

	async function submitCatalog() {
		if (!catalogName.trim()) {
			catalogError = m.field_required();
			return;
		}
		const id = connectionId;
		// One output per connector, each with room for its suffix (#1170).
		const outputs = catalogOutputs(catalogName, support?.connectors ?? []);
		if (!catalogOutputsValid(outputs)) {
			catalogError = m.connections_connectionwizard_catalog_name_invalid();
			return;
		}
		catalogSaving = true;
		catalogError = '';
		try {
			await createCatalog(id, {
				catalogs: outputs,
				warehouse: catalogWarehouse.trim() || undefined,
				config: catalogSchema.length > 0 ? catalogConfig : undefined
			});
			if (!active) return;
			catalogs = await listConnectionCatalogs(id);
			catalogOpen = false;
		} catch (e) {
			catalogError = apiErrorMessage(e);
		} finally {
			catalogSaving = false;
		}
	}

	async function confirmDelete() {
		await deleteConnection(connectionId);
		if (active) void goto(resolve('connections'));
	}

	/**
	 * The delete dialog shows the impact as it is now, not as the page found
	 * it (#1164).
	 */
	async function loadDeleteConsequences(): Promise<string[]> {
		const token = ++deleteLoad;
		deleteBlocked = false;
		deleteEngine = null;
		const result = connectionDeleteImpact(await getConnectionImpact(connectionId));
		if (token === deleteLoad) {
			deleteBlocked = result.blocked;
			deleteEngine = result.engine;
		}
		return result.items;
	}

	onMount(() => {
		void load();
		return () => {
			active = false;
		};
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	{#if loading && !conn}
		<Skeleton class="h-24 w-full" />
	{:else if error && !conn}
		<ErrorState
			title={m.connections_detail_could_not_load_the_connection()}
			message={error}
			onretry={load}
		/>
	{:else if conn}
		<div class="mb-4 flex flex-wrap items-start justify-between gap-3">
			<div>
				<div class="flex items-center gap-2">
					<h1 class="text-xl font-semibold tracking-[-0.3px]">{conn.name}</h1>
					<Badge tone="neutral">{conn.type}</Badge>
					{#if readOnly}<Badge tone="warning">
							{m.connections_detail_read_only_credentials()}
						</Badge>{/if}
				</div>
				<p class="mt-1 text-[12px] text-slate-600 dark:text-slate-300">
					{m.connections_detail_created()}
					<RelativeTime at={conn.created_at} />
				</p>
			</div>
			<div class="flex flex-wrap gap-2">
				{#if can(conn, 'test')}
					<Button loading={testing} disabled={testing} onclick={runTest}>
						{m.connections_detail_test()}
					</Button>
				{/if}
				{#if can(conn, 'update')}
					<Button onclick={openEdit}>{m.connections_edit()}</Button>
				{/if}
				{#if can(conn, 'delete')}
					<Button variant="danger" onclick={() => (deleteOpen = true)}>
						{m.connections_detail_delete()}
					</Button>
				{/if}
			</div>
		</div>

		<div class="grid gap-4 lg:grid-cols-2">
			<div class="rounded-lg border border-border bg-bg-panel p-4">
				<h2 class="text-[13px] font-semibold">{m.connections_detail_configuration()}</h2>
				<dl class="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-[11px]">
					{#each Object.entries(conn.config) as [key, value] (key)}
						<dt class="font-mono text-slate-600 dark:text-slate-300">{key}</dt>
						<dd class="break-all font-mono">{value}</dd>
					{:else}
						<dt class="text-slate-600 dark:text-slate-300">{m.connections_detail_config()}</dt>
						<dd>—</dd>
					{/each}
					<dt class="text-slate-600 dark:text-slate-300">{m.connections_detail_credentials()}</dt>
					<dd>{conn.has_credentials ? m.connections_stored() : m.connections_detail_none()}</dd>
				</dl>
				<p class="mt-3 text-[11px] text-slate-600 dark:text-slate-300">
					{readOnly
						? m.connections_an_administrator_asserts_these_credentials()
						: m.connections_read_only_grants_and_agents_need_an_admini()}
				</p>
			</div>

			<div class="rounded-lg border border-border bg-bg-panel p-4">
				<h2 class="text-[13px] font-semibold">{m.connections_detail_used_as()}</h2>
				<div class="mt-2 text-[11px]">
					<p class="font-semibold">{m.connections_detail_direct_engine()}</p>
					{#if engine}
						<EngineBadge {engine} />
					{:else}
						<p class="text-slate-600 dark:text-slate-300">
							{m.connections_detail_not_registered_as_an_engine()}
						</p>
					{/if}
				</div>
				<div class="mt-4 flex items-center justify-between">
					<p class="text-[11px] font-semibold">{m.connections_detail_catalog_source()}</p>
					{#if support && support.connectors.length > 0 && can(conn, 'create_catalog')}
						<Button size="sm" onclick={openCatalog}>{m.connections_detail_add_catalog()}</Button>
					{/if}
				</div>
				{#if catalogs.length === 0}
					<p class="mt-1 text-[11px] text-slate-600 dark:text-slate-300">
						{m.connections_detail_no_catalogs_from_this_connection()}
					</p>
				{:else}
					<ul class="mt-1 flex flex-col gap-1 text-[11px]">
						{#each catalogs as catalog (catalog.id)}
							<li class="flex items-center justify-between gap-2">
								<button
									type="button"
									class="text-primary hover:underline"
									onclick={() => goto(resolve(`catalogs/${catalog.id}`))}
								>
									{catalog.name}
								</button>
								{#if catalog.trino_catalog_name}
									<Badge tone="neutral">{catalog.trino_catalog_name}</Badge>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
			</div>
		</div>

		<div class="mt-6">
			<ActivityPanel
				resourceType="connection"
				resourceId={connectionId}
				title={m.connections_detail_connection_activity()}
			/>
		</div>
	{/if}
</div>

<Modal bind:open={testOpen} title={m.connections_connection_test()}>
	{#if testError}
		<p class="text-[12px] text-danger" role="alert">{testError}</p>
	{:else if testResult}
		<ConnectionTestResult result={testResult} />
	{/if}
</Modal>

{#if conn}
	<EditConnectionDialog
		bind:open={editOpen}
		connection={conn}
		{providers}
		{engines}
		support={editSupport}
		onsaved={(updated) => {
			configVersion += 1;
			testing = false;
			testResult = null;
			testOpen = false;
			conn = updated;
			toasts.success(m.connections_connection_saved());
		}}
	/>
{/if}

<Modal bind:open={catalogOpen} title={m.common_add_catalog()}>
	<div class="flex flex-col gap-3 text-[12px]">
		<Input label={m.common_name()} bind:value={catalogName} />
		<Input
			label={m.connections_warehouse_database()}
			bind:value={catalogWarehouse}
			class="font-mono"
		/>
		{#if provider && catalogSchema.length > 0}
			<ProviderForm {provider} schema={catalogSchema} bind:values={catalogConfig} />
		{/if}
		{#if catalogError}<p class="text-danger" role="alert">{catalogError}</p>{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (catalogOpen = false)} disabled={catalogSaving}>
				{m.common_cancel()}
			</Button>
			<Button
				variant="primary"
				loading={catalogSaving}
				disabled={catalogSaving || catalogValuesMissing(catalogSchema, catalogConfig)}
				onclick={submitCatalog}
			>
				{m.common_add()}
			</Button>
		</div>
	{/snippet}
</Modal>

<ConfirmDialog
	bind:open={deleteOpen}
	title={m.connections_delete_connection()}
	resourceName={conn?.name ?? ''}
	confirmLabel={m.connections_detail_delete_connection()}
	typeToConfirm
	loadConsequences={loadDeleteConsequences}
	blocked={deleteBlocked}
	onconfirm={confirmDelete}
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
