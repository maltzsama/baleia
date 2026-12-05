<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { createLatest } from '#lib/util/latest.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { savedQueries } from '#lib/stores/savedQueries.svelte.js';
	import { listCatalogBindings } from '#lib/connections/api.js';
	import {
		aggregationsFor,
		createMetric,
		getTable,
		isTimeColumn,
		renderMetric,
		searchTables,
		updateMetric,
		validateMetric,
		type MetricDefinition,
		type MetadataColumn,
		type SearchResult,
		type SemanticMetric,
		type TableDetail
	} from '#lib/metrics/client.js';
	import { describeDefinition, describeFilters, slugify } from '#lib/metrics/definition.js';
	import MetricPreview from '#lib/metrics/MetricPreview.svelte';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Textarea from '#lib/ui/Textarea.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import UnsavedChanges from '#lib/ui/patterns/UnsavedChanges.svelte';
	import { trackChanges } from '#lib/util/changes.svelte.js';

	let { metric = null }: { metric?: SemanticMetric | null } = $props();

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const spaces = $derived(savedQueries.spaces);
	// A new metric goes to a space the user can edit (#461); an existing one
	// shows the space it lives in (moving it is done from the content views,
	// so the picker is read-only while editing).
	const editableSpaces = $derived(
		spaces.filter((space) => space.allowed_actions?.includes('edit_content'))
	);
	const spaceOptions = $derived(
		(metric
			? spaces.filter(
					(space) => space.id === spaceId || space.allowed_actions?.includes('edit_content')
				)
			: editableSpaces
		).map((space) => ({ value: space.id, label: space.name }))
	);

	let label = $state('');
	let slug = $state('');
	let slugEdited = $state(false);
	let description = $state('');
	let spaceId = $state('');

	let tableQuery = $state('');
	let results = $state<SearchResult[]>([]);
	let searching = $state(false);
	let table = $state<TableDetail | null>(null);
	let tableLoading = $state(false);
	// A failed search or table read is said next to the table field.
	let tableError = $state('');

	let aggregation = $state('sum');
	let column = $state('');
	let filters = $state<{ column: string; op: string; value: string }[]>([]);
	let timeColumn = $state('');
	let grains = $state<string[]>(['month']);
	let customSql = $state('');
	let useCustom = $state(false);

	let bindings = $state<{ id: string; label: string }[]>([]);
	let bindingId = $state('');
	let preview = $state('');
	let previewError = $state('');
	let rendering = $state(false);
	let validating = $state(false);
	let validateOk = $state(false);
	let validateError = $state('');
	// The definition a validation ran on (#462): its result is only shown
	// while the table, binding and definition are still the same.
	let validatedKey = $state('');
	let saving = $state(false);
	let saveError = $state('');

	const columns = $derived<MetadataColumn[]>(table?.columns ?? []);
	const measureColumns = $derived(columns.filter((c) => aggregationsFor(c).includes(aggregation)));
	const timeColumns = $derived(columns.filter(isTimeColumn));
	const definition = $derived<MetricDefinition>({
		type: 'simple',
		aggregation: useCustom ? undefined : aggregation,
		column: useCustom || aggregation === 'count' ? column || null : column || null,
		filters: filters
			.filter((f) => f.column && f.op)
			.map((f) => ({
				column: f.column,
				op: f.op,
				values:
					f.op === 'is_null' || f.op === 'is_not_null'
						? []
						: f.op === 'in' || f.op === 'not_in'
							? f.value
									.split(',')
									.map((v) => v.trim())
									.filter(Boolean)
							: [f.value]
			})),
		time_column: timeColumn || null,
		time_grains: timeColumn ? grains : [],
		custom_sql: useCustom && customSql.trim() ? customSql.trim() : null
	});
	// What the user can lose by leaving: the fields they filled in (#1236).
	const changes = trackChanges(() => ({
		label,
		slug,
		description,
		spaceId,
		table: table?.id ?? '',
		aggregation,
		column,
		filters,
		timeColumn,
		grains,
		useCustom,
		customSql,
		bindingId
	}));
	const validationKey = $derived(JSON.stringify([table?.id ?? '', bindingId, definition]));
	const validationCurrent = $derived(validatedKey === validationKey);

	// The preview runs the metric as it is on screen, on the engine picked here.
	let previewGrain = $state('');
	const previewTarget = $derived(
		bindingId ? { binding_id: bindingId } : table ? { catalog_id: table.catalog_id } : null
	);
	const previewGrains = $derived(timeColumn ? grains : []);
	// A grain the definition no longer offers cannot stay selected.
	$effect(() => {
		if (previewGrain && !previewGrains.includes(previewGrain)) previewGrain = '';
	});

	let renderTimer: ReturnType<typeof setTimeout> | undefined;

	$effect(() => {
		// Re-render on any definition or binding change, debounced (#115).
		void definition;
		void bindingId;
		if (!workspaceId || !table) return;
		clearTimeout(renderTimer);
		renderTimer = setTimeout(() => void doRender(), 400);
		return () => clearTimeout(renderTimer);
	});

	$effect(() => {
		if (!slugEdited) slug = slugify(label);
	});

	async function init() {
		await workspaceStore.load();
		if (!workspaceId) return;
		await savedQueries.reload(workspaceId);
		if (metric) {
			label = metric.label;
			slug = metric.slug;
			slugEdited = true;
			description = metric.description ?? '';
			spaceId = metric.space_id ?? '';
			const d = metric.definition as unknown as MetricDefinition;
			aggregation = d.aggregation ?? 'count';
			column = d.column ?? '';
			timeColumn = d.time_column ?? '';
			grains = d.time_grains ?? ['month'];
			useCustom = !!d.custom_sql;
			customSql = d.custom_sql ?? '';
			filters = (d.filters ?? []).map((f) => ({
				column: f.column,
				op: f.op,
				value: (f.values ?? []).map(String).join(', ')
			}));
			bindingId = metric.binding_id ?? '';
			if (bindingId) await loadBindings(metric.catalog_id);
			results = await searchTables(workspaceId, metric.table);
			const match = results.find(
				(r) =>
					r.catalog_id === metric.catalog_id &&
					r.table === metric.table &&
					r.namespace.join('.') === metric.namespace.join('.')
			);
			if (match) await selectTable(match.table_id);
		} else {
			// Empty lets the API use its default space.
			spaceId = editableSpaces[0]?.id ?? '';
		}
	}

	async function fetchBindings(catalogId: string) {
		const rows = await listCatalogBindings(catalogId);
		return rows
			.filter((b) => b.enabled)
			.map((b) => ({ id: b.id, label: `${b.engine_catalog_name} (${b.connector ?? 'default'})` }));
	}

	async function loadBindings(catalogId: string) {
		bindings = await fetchBindings(catalogId);
		if (!bindingId) bindingId = bindings[0]?.id ?? '';
	}

	// Each keystroke may start a search; only the latest one may answer (#1250).
	const searches = createLatest();

	async function search() {
		const current = searches.begin();
		if (!workspaceId || tableQuery.trim().length < 2) {
			results = [];
			searching = false;
			return;
		}
		searching = true;
		tableError = '';
		try {
			const found = await searchTables(workspaceId, tableQuery.trim());
			if (current()) results = found;
		} catch (e) {
			if (!current()) return;
			results = [];
			tableError = apiErrorMessage(e);
		} finally {
			if (current()) searching = false;
		}
	}

	async function selectTable(tableId: string) {
		if (!workspaceId) return;
		tableLoading = true;
		tableError = '';
		try {
			const loaded = await getTable(workspaceId, tableId);
			// Everything the selection needs is read before any of it is applied, so a
			// failed binding read leaves the results to pick the table again.
			const available = await fetchBindings(loaded.catalog_id);
			table = loaded;
			results = [];
			tableQuery = `${loaded.namespace.join('.')}.${loaded.name}`;
			bindings = available;
			if (!bindingId) bindingId = bindings[0]?.id ?? '';
			if (!measureColumns.some((c) => c.name === column)) column = measureColumns[0]?.name ?? '';
		} catch (e) {
			// The list of results stays, so another table (or the same) can be tried.
			tableError = apiErrorMessage(e);
		} finally {
			tableLoading = false;
		}
	}

	async function doRender() {
		if (!workspaceId || !table) return;
		rendering = true;
		previewError = '';
		try {
			preview = await renderMetric(workspaceId, {
				catalog_id: table.catalog_id,
				namespace: table.namespace,
				table: table.name,
				definition,
				binding_id: bindingId || null
			});
		} catch (e) {
			preview = '';
			previewError = apiErrorMessage(e);
		} finally {
			rendering = false;
		}
	}

	async function doValidate() {
		if (!workspaceId || !table) return;
		validating = true;
		validateOk = false;
		validateError = '';
		validatedKey = validationKey;
		try {
			await validateMetric(workspaceId, {
				catalog_id: table.catalog_id,
				namespace: table.namespace,
				table: table.name,
				definition,
				binding_id: bindingId || null
			});
			validateOk = true;
		} catch (e) {
			validateError = apiErrorMessage(e);
		} finally {
			validating = false;
		}
	}

	async function save() {
		if (!workspaceId || !table) {
			saveError = m.metrics_metricbuilder_choose_a_table_first();
			return;
		}
		saving = true;
		saveError = '';
		try {
			if (metric) {
				const updated = await updateMetric(workspaceId, metric.id, {
					slug,
					label,
					description,
					catalog_id: table.catalog_id,
					namespace: table.namespace,
					table: table.name,
					binding_id: bindingId || null,
					definition: definition as unknown as Record<string, unknown>,
					expected_version: metric.version
				});
				changes.markClean();
				void goto(resolve(`metrics/${updated.id}`));
			} else {
				const created = await createMetric(workspaceId, {
					slug,
					label,
					description,
					catalog_id: table.catalog_id,
					namespace: table.namespace,
					table: table.name,
					binding_id: bindingId || null,
					space_id: spaceId || undefined,
					definition: definition as unknown as Record<string, unknown>
				});
				changes.markClean();
				void goto(resolve(`metrics/${created.id}`));
			}
		} catch (e) {
			saveError = apiErrorMessage(e);
		} finally {
			saving = false;
		}
	}

	function addFilter() {
		filters = [...filters, { column: '', op: '=', value: '' }];
	}

	function removeFilter(index: number) {
		filters = filters.filter((_, i) => i !== index);
	}

	function opOptions(col: string): { value: string; label: string }[] {
		const c = columns.find((item) => item.name === col);
		const logical = c?.logical_type ?? 'other';
		const base = [
			{ value: '=', label: '=' },
			{ value: '!=', label: '!=' },
			{ value: 'in', label: 'in' },
			{ value: 'not_in', label: m.metrics_metricbuilder_not_in() },
			{ value: 'is_null', label: m.metrics_metricbuilder_is_null() },
			{ value: 'is_not_null', label: m.metrics_metricbuilder_is_not_null() }
		];
		if (['int64', 'decimal', 'float64', 'date', 'timestamp', 'timestamptz'].includes(logical)) {
			return [
				...base,
				{ value: '>', label: '>' },
				{ value: '>=', label: '>=' },
				{ value: '<', label: '<' },
				{ value: '<=', label: '<=' }
			];
		}
		return base;
	}

	onMount(async () => {
		try {
			await init();
		} catch (e) {
			tableError = apiErrorMessage(e);
		}
		changes.markClean();
	});
</script>

<div class="grid gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
	<div class="flex flex-col gap-3 rounded-lg border border-border bg-bg-panel p-4 text-[12px]">
		<h2 class="text-[13px] font-semibold">{m.metrics_metricbuilder_identity()}</h2>
		<Input label={m.metrics_metricbuilder_label()} bind:value={label} />
		<Input
			label={m.metrics_metricbuilder_slug()}
			bind:value={slug}
			class="font-mono"
			oninput={() => (slugEdited = true)}
		/>
		<Input label={m.common_description()} bind:value={description} />
		<Select
			label={m.common_space()}
			bind:value={spaceId}
			options={spaceOptions}
			disabled={!!metric}
		/>

		<h2 class="mt-2 text-[13px] font-semibold">{m.metrics_metricbuilder_table()}</h2>
		<Input
			label={m.metrics_metricbuilder_search_a_table()}
			bind:value={tableQuery}
			placeholder={m.common_orders()}
			oninput={search}
		/>
		{#if tableError}
			<p class="text-[11px] text-danger" role="alert">{tableError}</p>
		{/if}
		{#if searching}<p class="text-[11px] text-slate-600 dark:text-slate-300">
				{m.common_searching()}
			</p>{/if}
		{#if results.length > 0}
			<ul class="flex max-h-40 flex-col gap-1 overflow-y-auto rounded border border-border p-1">
				{#each results as result (result.table_id)}
					<li>
						<button
							type="button"
							class="w-full rounded px-1 py-1 text-left text-[11px] hover:bg-bg-toolbar"
							onclick={() => selectTable(result.table_id)}
						>
							{result.namespace.join('.')}.{result.table}
						</button>
					</li>
				{/each}
			</ul>
		{/if}
		{#if table}
			<p class="font-mono text-[11px]">{table.namespace.join('.')}.{table.name}</p>
			{#if tableLoading}<p class="text-[11px]">{m.metrics_metricbuilder_loading_columns()}</p>{/if}
		{/if}

		<h2 class="mt-2 text-[13px] font-semibold">{m.metrics_metricbuilder_measure()}</h2>
		<div class="flex flex-wrap gap-2">
			<label class="flex items-center gap-1 text-[11px]">
				<input type="checkbox" bind:checked={useCustom} />
				{m.metrics_metricbuilder_custom_sql_expression()}
			</label>
		</div>
		{#if useCustom}
			<Textarea
				label={m.metrics_metricbuilder_custom_aggregate_dialect_only()}
				bind:value={customSql}
				class="font-mono"
			/>
			<p class="text-[11px] text-amber-700 dark:text-amber-300">
				{m.metrics_metricbuilder_non_portable_renders_only_on_engines_with()}
			</p>
		{:else}
			<Select
				label={m.metrics_metricbuilder_aggregation()}
				bind:value={aggregation}
				options={[
					{ value: 'sum', label: m.metrics_metricbuilder_sum() },
					{ value: 'count', label: m.metrics_metricbuilder_count() },
					{ value: 'count_distinct', label: m.metrics_metricbuilder_distinct_count() },
					{ value: 'avg', label: m.metrics_metricbuilder_average() },
					{ value: 'min', label: m.metrics_metricbuilder_minimum() },
					{ value: 'max', label: m.metrics_metricbuilder_maximum() }
				]}
			/>
			<Select
				label={m.metrics_metricbuilder_column()}
				bind:value={column}
				options={[
					...(aggregation === 'count'
						? [{ value: '', label: m.metrics_metricbuilder_all_rows() }]
						: []),
					...measureColumns.map((c) => ({
						value: c.name,
						label: `${c.name} (${c.logical_type ?? c.native_type})`
					}))
				]}
			/>
		{/if}

		<h2 class="mt-2 text-[13px] font-semibold">{m.metrics_metricbuilder_filters()}</h2>
		{#each filters as filter, index (index)}
			<div class="flex flex-wrap items-end gap-1">
				<Select
					label={m.common_column()}
					bind:value={filter.column}
					options={columns.map((c) => ({ value: c.name, label: c.name }))}
				/>
				<Select
					label={m.metrics_metricbuilder_operator()}
					bind:value={filter.op}
					options={opOptions(filter.column)}
				/>
				{#if filter.op !== 'is_null' && filter.op !== 'is_not_null'}
					<Input
						label={m.metrics_metricbuilder_value_s()}
						bind:value={filter.value}
						placeholder={m.metrics_metricbuilder_paid_shipped()}
					/>
				{/if}
				<Button size="sm" variant="danger" onclick={() => removeFilter(index)}>
					{m.metrics_metricbuilder_remove()}
				</Button>
			</div>
		{/each}
		<div>
			<Button size="sm" onclick={addFilter}>{m.metrics_metricbuilder_add_filter()}</Button>
		</div>

		<h2 class="mt-2 text-[13px] font-semibold">{m.common_time()}</h2>
		<Select
			label={m.metrics_metricbuilder_time_column()}
			bind:value={timeColumn}
			options={[
				{ value: '', label: m.metrics_metricbuilder_no_time_grouping() },
				...timeColumns.map((c) => ({ value: c.name, label: c.name }))
			]}
		/>
		{#if timeColumn}
			<div class="flex flex-wrap gap-2 text-[11px]">
				{#each ['day', 'week', 'month', 'quarter', 'year'] as grain (grain)}
					<label class="flex items-center gap-1">
						<input
							type="checkbox"
							checked={grains.includes(grain)}
							onchange={(e) => {
								const checked = (e.target as HTMLInputElement).checked;
								grains = checked ? [...grains, grain] : grains.filter((g) => g !== grain);
							}}
						/>
						{grain}
					</label>
				{/each}
			</div>
		{/if}

		{#if bindings.length > 0}
			<Select
				label={m.metrics_metricbuilder_validation_binding()}
				bind:value={bindingId}
				options={bindings.map((binding) => ({ value: binding.id, label: binding.label }))}
			/>
		{/if}

		{#if saveError}
			<p class="text-danger" role="alert">{saveError}</p>
		{/if}
		{#if metric?.certified}
			<p class="text-[11px] text-amber-700 dark:text-amber-300">
				{m.metrics_metricbuilder_this_metric_is_certified_changing_the_defi()}
			</p>
		{/if}
		<div class="flex justify-end gap-2">
			<Button loading={validating} disabled={validating || !table} onclick={doValidate}>
				{m.metrics_metricbuilder_validate()}
			</Button>
			<Button variant="primary" loading={saving} disabled={saving || !table} onclick={save}>
				{m.common_save()}
			</Button>
		</div>
	</div>

	<div class="flex flex-col gap-2">
		<div class="rounded-lg border border-border bg-bg-panel p-4">
			<p class="text-[12px] font-semibold">{m.metrics_metricbuilder_definition()}</p>
			<p class="mt-1 text-[11px] text-slate-600 dark:text-slate-300">
				{#if table}
					{describeDefinition(definition, {
						catalog: table.catalog_id,
						namespace: table.namespace,
						table: table.name
					})}
				{:else}
					{m.metrics_metricbuilder_choose_a_table()}
				{/if}
			</p>
		</div>
		<div class="rounded-lg border border-border bg-bg-panel p-4">
			<div class="flex items-center justify-between">
				<p class="text-[12px] font-semibold">{m.metrics_metricbuilder_sql_preview()}</p>
				{#if rendering}<span class="text-[10px] text-slate-600 dark:text-slate-300">
						{m.metrics_metricbuilder_rendering()}
					</span>{/if}
			</div>
			{#if previewError}
				<div class="mt-2">
					<ErrorPanel error={{ code: 'invalid_definition', message: previewError }} />
				</div>
			{:else}
				<pre
					class="mt-2 overflow-x-auto rounded bg-bg-toolbar p-2 font-mono text-[11px]">{preview ||
						'—'}</pre>
			{/if}
			{#if validateOk && validationCurrent}<Badge tone="success">
					{m.metrics_metricbuilder_valid_on_this_engine()}
				</Badge>{/if}
			{#if validateError && validationCurrent}
				<div class="mt-2">
					<ErrorPanel error={{ code: 'engine_error', message: validateError }} />
				</div>
			{/if}
		</div>
		<MetricPreview
			target={previewTarget}
			engine={bindings.find((binding) => binding.id === bindingId)?.label ?? ''}
			definitionKey={validationKey}
			filters={describeFilters(definition)}
			grains={previewGrains}
			bind:grain={previewGrain}
			disabled={!table}
			render={async (options) => {
				if (!table) throw new Error(m.metrics_preview_choose_table());
				return renderMetric(workspaceId, {
					catalog_id: table.catalog_id,
					namespace: table.namespace,
					table: table.name,
					definition,
					binding_id: bindingId || null,
					grain: options.grain || null,
					from: options.from ?? null,
					to: options.to ?? null,
					limit: options.limit
				});
			}}
		/>
	</div>
</div>

<UnsavedChanges dirty={changes.dirty} />
