<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { page } from '$app/state';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import { savedQueries } from '#lib/stores/savedQueries.svelte.js';
	import { editor } from '#lib/stores/editor.svelte.js';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import {
		bindingOptions,
		listModels,
		migratedModelOf,
		type BindingOption
	} from '#lib/semantic/explore.js';
	import HistoryDrawer from '#lib/content/HistoryDrawer.svelte';
	import {
		deleteMetric,
		getMetric,
		metricSQL,
		updateMetric,
		type MetricDefinition,
		type SemanticMetric
	} from '#lib/metrics/client.js';
	import { describeDefinition, describeFilters } from '#lib/metrics/definition.js';
	import MetricPreview from '#lib/metrics/MetricPreview.svelte';
	import { noNames, resolveNames, type Names } from '#lib/audit/names.js';
	import { loadCatalogs } from '#lib/metadata/client.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import NamedResource from '#lib/ui/patterns/NamedResource.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const metricId = $derived(page.params.metric_id ?? '');

	let metric = $state<SemanticMetric | null>(null);
	let loading = $state(true);
	let error = $state('');
	let bindings = $state<BindingOption[]>([]);
	let bindingId = $state('');
	let grain = $state('');
	let sql = $state('');
	let portable = $state(true);
	let sqlError = $state<unknown>(null);
	let sqlLoading = $state(false);
	let historyOpen = $state(false);
	let deleteOpen = $state(false);
	let certifyOpen = $state(false);
	// Who and where, by name; an id that is missing here is not visible to the caller.
	let names = $state<Names>(noNames());
	let certifying = $state(false);
	let certifyError = $state('');

	const definition = $derived((metric?.definition ?? {}) as unknown as MetricDefinition);
	const canCertify = $derived(!!metric?.allowed_actions?.includes('certify'));
	const canEdit = $derived(!!metric?.allowed_actions?.includes('update'));

	// Only the latest load may set the metric, so a slow answer for the metric the
	// user already left cannot lend its permissions to the one on screen.
	const loads = createLatest();

	async function load() {
		if (!workspaceId || !metricId) return;
		const current = loads.begin();
		loading = true;
		error = '';
		try {
			await savedQueries.reload(workspaceId);
			const loaded = await getMetric(workspaceId, metricId);
			if (!current()) return;
			metric = loaded;
			names = noNames();
			void loadNames(loaded, current);
			// A migrated v1 metric lives on in its model (#91): keep old links working.
			const models = await listModels(workspaceId).catch(() => []);
			if (!current()) return;
			const migrated = migratedModelOf(models, loaded);
			if (migrated) {
				await goto(resolve(`models/${migrated.id}`), {
					replace: true
				});
				return;
			}
			const options = await bindingOptions(loaded.catalog_id);
			if (!current()) return;
			bindings = options;
			bindingId = loaded.binding_id ?? bindings[0]?.id ?? '';
			grain = ((loaded.definition as unknown as MetricDefinition).time_grains ?? [])[0] ?? '';
			await loadSQL();
		} catch (e) {
			if (current()) error = apiErrorMessage(e);
		} finally {
			if (current()) loading = false;
		}
	}

	// Names are a convenience: where they cannot be read the page still works, and
	// says the resource is unavailable instead of showing a bare id (#1251).
	// Only the newest lookup may set the names: certifying starts one that must
	// not be overwritten by the older one from the first load.
	let namesRun = 0;

	async function loadNames(loaded: SemanticMetric, current: () => boolean) {
		const run = ++namesRun;
		const [people, catalogs] = await Promise.all([
			resolveNames({ users: [loaded.owner_user_id, loaded.certified_by] }).catch(noNames),
			loadCatalogs(workspaceId).catch(() => [])
		]);
		if (!current() || run !== namesRun) return;
		names = {
			...people,
			catalogs: Object.fromEntries(catalogs.map((catalog) => [catalog.id, catalog.name]))
		};
	}

	async function loadSQL() {
		if (!workspaceId || !metricId) return;
		sqlLoading = true;
		sqlError = null;
		try {
			const out = await metricSQL(workspaceId, metricId, {
				binding_id: bindingId || undefined,
				grain: (grain || undefined) as
					'day' | 'hour' | 'minute' | 'month' | 'second' | 'year' | 'quarter' | 'week' | undefined
			});
			sql = out.sql;
			portable = out.portable;
		} catch (e) {
			sql = '';
			// Keep the thrown error so ErrorPanel can use its stable code and
			// request id instead of a generic render error.
			sqlError = e;
		} finally {
			sqlLoading = false;
		}
	}

	function openInEditor() {
		if (!sql || !metric) return;
		editor.addTab({ name: metric.label, sql, bindingId });
		void goto(resolve('sql'));
	}

	async function setCertified(certified: boolean) {
		if (!metric) return;
		const id = metric.id;
		const updated = await updateMetric(workspaceId, id, { certified });
		// The page may have moved to another metric while the request ran.
		if (metric?.id !== id) return;
		metric = updated;
		// Whoever certified it now is a new person to name.
		void loadNames(updated, () => metric?.id === id);
	}

	// Certifying is a plain click, so its failure is said next to the buttons;
	// removing the certification fails inside its confirmation dialog.
	async function certify() {
		certifying = true;
		certifyError = '';
		try {
			await setCertified(true);
		} catch (e) {
			certifyError = apiErrorMessage(e);
		} finally {
			certifying = false;
		}
	}

	async function remove() {
		if (!metric) return;
		await deleteMetric(workspaceId, metric.id);
		void goto(resolve('metrics'));
	}

	// Reload when the URL id (or workspace) changes (#739): SPA navigation
	// between two metrics of the same route reuses this component, so onMount
	// alone would keep stale data under the new URL.
	$effect(() => {
		const id = metricId;
		if (!workspaceId || !id) return;
		metric = null;
		void load();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	{#if loading && !metric}
		<Skeleton class="h-32 w-full" />
	{:else if error && !metric}
		<ErrorState
			title={m.metrics_detail_could_not_load_the_metric()}
			message={error}
			onretry={load}
		/>
	{:else if metric}
		<div class="mb-4 flex flex-wrap items-start justify-between gap-3">
			<div>
				<div class="flex flex-wrap items-center gap-2">
					<h1 class="text-xl font-semibold tracking-[-0.3px]">{metric.label}</h1>
					{#if metric.certified}
						<Badge tone="success">{m.metrics_detail_certified()}</Badge>
					{/if}
					{#if !portable}
						<Badge tone="warning">{m.metrics_detail_non_portable()}</Badge>
					{/if}
				</div>
				<p
					class="mt-1 flex items-center gap-1 font-mono text-[11px] text-slate-600 dark:text-slate-300"
				>
					{metric.slug}<CopyButton value={metric.slug} label={m.common_slug()} />
					{m.metrics_detail_updated({
						value: savedQueries.spaces.find((space) => space.id === metric?.space_id)?.name ?? '—'
					})}
					<RelativeTime at={metric.updated_at} />
				</p>
			</div>
			<div class="flex flex-wrap gap-2">
				{#if canCertify}
					<Button
						loading={certifying}
						disabled={certifying}
						onclick={() => (metric?.certified ? (certifyOpen = true) : certify())}
					>
						{metric.certified ? m.metrics_remove_certification() : m.metrics_certify()}
					</Button>
				{/if}
				{#if canEdit}
					<Button onclick={() => goto(resolve(`metrics/${metric?.id}/edit`))}>
						{m.metrics_detail_edit()}
					</Button>
					<Button variant="danger" onclick={() => (deleteOpen = true)}>
						{m.metrics_detail_delete()}
					</Button>
				{/if}
				<Button onclick={() => (historyOpen = true)}>{m.metrics_detail_history()}</Button>
			</div>
		</div>

		{#if certifyError}
			<p class="mb-3 text-[12px] text-danger" role="alert">{certifyError}</p>
		{/if}

		<div class="grid gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
			<div class="flex flex-col gap-3">
				<div class="rounded-lg border border-border bg-bg-panel p-4">
					<h2 class="text-[13px] font-semibold">{m.metrics_detail_definition()}</h2>
					<p class="mt-1 text-[12px]">
						{describeDefinition(definition, {
							catalog: names.catalogs[metric.catalog_id] ?? '',
							namespace: metric.namespace,
							table: metric.table
						})}
					</p>
					{#if metric.description}
						<p class="mt-2 text-[12px] text-slate-600 dark:text-slate-300">{metric.description}</p>
					{/if}
					<dl class="mt-3 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-[11px]">
						<dt class="text-slate-600 dark:text-slate-300">{m.metrics_detail_table()}</dt>
						<dd class="font-mono">{metric.namespace.join('.')}.{metric.table}</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.metrics_detail_owner()}</dt>
						<dd>
							{#if metric.owner_user_id}
								<NamedResource id={metric.owner_user_id} name={names.users[metric.owner_user_id]} />
							{:else}
								—
							{/if}
						</dd>
						<dt class="text-slate-600 dark:text-slate-300">{m.common_catalog()}</dt>
						<dd>
							<NamedResource
								id={metric.catalog_id}
								name={names.catalogs[metric.catalog_id]}
								href={names.catalogs[metric.catalog_id]
									? resolve(`catalogs/${metric.catalog_id}`)
									: undefined}
							/>
						</dd>
						{#if metric.certified_by}
							<dt class="text-slate-600 dark:text-slate-300">{m.metrics_detail_certified_by()}</dt>
							<dd>
								<NamedResource id={metric.certified_by} name={names.users[metric.certified_by]} />
							</dd>
						{/if}
					</dl>
				</div>
			</div>

			<div class="flex flex-col gap-4">
				<div class="rounded-lg border border-border bg-bg-panel p-4">
					<div class="flex flex-wrap items-end gap-2">
						<div class="min-w-40 flex-1">
							<Select
								label={m.metrics_detail_binding()}
								bind:value={bindingId}
								options={bindings.map((binding) => ({ value: binding.id, label: binding.label }))}
								onchange={loadSQL}
							/>
						</div>
						{#if (definition.time_grains ?? []).length > 0}
							<div class="w-32">
								<Select
									label={m.metrics_detail_grain()}
									bind:value={grain}
									options={[
										{ value: '', label: m.metrics_no_grouping() },
										...(definition.time_grains ?? []).map((g) => ({ value: g, label: g }))
									]}
									onchange={loadSQL}
								/>
							</div>
						{/if}
					</div>
					{#if sqlLoading}
						<Skeleton class="mt-2 h-20 w-full" />
					{:else if sqlError}
						<div class="mt-2">
							<ErrorPanel error={sqlError} />
						</div>
					{:else}
						<div class="mt-2">
							<CodeBlock
								code={sql}
								language="sql"
								label={m.metrics_detail_sql_label()}
								dialect={bindings.find((binding) => binding.id === bindingId)?.codemirrorBase}
								maxHeight="240px"
							/>
						</div>
						<div class="mt-2 flex justify-end gap-2">
							<CopyButton value={sql} label="SQL" />
							<Button size="sm" onclick={openInEditor}>{m.metrics_detail_open_in_editor()}</Button>
						</div>
					{/if}
				</div>
				<MetricPreview
					target={bindingId ? { binding_id: bindingId } : { catalog_id: metric.catalog_id }}
					engine={bindings.find((binding) => binding.id === bindingId)?.label ?? ''}
					definitionKey={`${metric.id}:${metric.version}`}
					filters={describeFilters(definition)}
					grains={definition.time_grains ?? []}
					bind:grain
					showGrain={false}
					render={async (options) =>
						(
							await metricSQL(workspaceId, metric?.id ?? metricId, {
								binding_id: bindingId || undefined,
								grain: (options.grain || undefined) as
									| 'day'
									| 'hour'
									| 'minute'
									| 'month'
									| 'second'
									| 'year'
									| 'quarter'
									| 'week'
									| undefined,
								from: options.from,
								to: options.to,
								limit: options.limit
							})
						).sql}
				/>
			</div>
		</div>
	{/if}
</div>

<HistoryDrawer
	bind:open={historyOpen}
	kind="semantic_metric"
	entityId={metricId}
	{workspaceId}
	canRestore={canEdit && metric?.id === metricId}
	onrestored={load}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title={m.metrics_delete_metric()}
	resourceName={metric?.label ?? ''}
	confirmLabel={m.metrics_detail_delete_metric()}
	consequences={[
		m.metrics_detail_queries_and_links_that_reference_this(),
		m.metrics_the_metric_can_be_restored_from_trash()
	]}
	onconfirm={remove}
/>

<ConfirmDialog
	bind:open={certifyOpen}
	title={m.metrics_remove_certification()}
	resourceName={metric?.label ?? ''}
	confirmLabel={m.metrics_detail_remove_certification()}
	danger={false}
	consequences={[m.metrics_detail_the_certified_badge_disappears_the_metric()]}
	onconfirm={() => setCertified(false)}
/>
