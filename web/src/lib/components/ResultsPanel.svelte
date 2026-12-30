<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { onDestroy, type Component } from 'svelte';
	import { apiErrorMessage, apiFetch, client } from '#lib/api/client.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import type { components } from '#lib/api/schema.js';
	import { responseError, ResultsStore } from '#lib/results/store.svelte.js';
	import { resultsRefusal } from '#lib/errors/catalog.js';
	import { cellText, UNLOADED } from '#lib/results/format.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import { canReadResults, type Resource } from '#lib/authz/can.js';
	import ResultsRefused from './ResultsRefused.svelte';
	import ResultGrid from './ResultGrid.svelte';

	type QueryStatement = components['schemas']['QueryStatement'];
	type ChartProps = { store: ResultsStore; truncated?: boolean; onback?: () => void };

	let {
		executionId,
		enabled,
		initialPosition,
		explain = false,
		execution,
		onopen,
		onrunagain
	}: {
		executionId: string;
		enabled: boolean;
		initialPosition?: number;
		/** The run is an EXPLAIN (#745): a 1×1 result is read as a document. */
		explain?: boolean;
		/** The run's `allowed_actions`, where the page has them. */
		execution?: Resource | null;
		/** Puts the run's SQL in the editor, for someone who may not read its rows. */
		onopen?: () => void;
		/** Runs the query again, for rows that cannot be served any more. */
		onrunagain?: () => void;
	} = $props();

	const readable = $derived(canReadResults(execution));

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const store = new ResultsStore();

	let statements = $state<QueryStatement[]>([]);
	let loading = $state(false);
	let loadError = $state('');
	let activePosition = $state<number | null>(null);
	let activeResultIndex = $state(0);
	let retryTick = $state(0);
	let resultRetry = $state(0);
	let lastResultKey = '';
	let lastResultRetry = -1;
	let exportFormat = $state<'csv' | 'tsv' | 'jsonl' | 'arrow'>('csv');
	let exporting = $state(false);
	// What an export covers once the rows are sorted, filtered or searched: the
	// view on screen or the result as stored (#1203).
	let exportScope = $state<'view' | 'original'>('view');
	const exportsView = $derived(store.viewActive && exportScope === 'view');

	// Table or Chart (#1211). The chart draws the rows the store already holds, so
	// switching never runs the query again, and its code is fetched the first time
	// the Chart view opens rather than with the page.
	let resultView = $state<'table' | 'chart'>('table');
	let ChartView = $state<Component<ChartProps> | null>(null);
	let chartLoadError = $state(false);
	let chartLoading = $state(false);

	async function showChart() {
		resultView = 'chart';
		if (ChartView || chartLoading) return;
		chartLoading = true;
		chartLoadError = false;
		try {
			ChartView = (await import('#lib/results/chart/ResultChart.svelte'))
				.default as Component<ChartProps>;
		} catch {
			chartLoadError = true;
		} finally {
			chartLoading = false;
		}
	}

	$effect(() => {
		const id = executionId;
		const on = enabled;
		const ws = workspaceId;
		void retryTick;
		if (!on || !id || !ws) {
			statements = [];
			loading = false;
			loadError = '';
			activePosition = null;
			return;
		}
		let cancelled = false;
		loading = true;
		loadError = '';
		client
			.GET('/workspaces/{id}/executions/{execution_id}/statements', {
				params: { path: { id: ws, execution_id: id } }
			})
			.then(({ data, error }) => {
				if (cancelled) return;
				if (error || !data)
					throw new Error(
						apiErrorMessage(error, m.components_resultspanel_failed_to_load_statements())
					);
				statements = data;
				const withResults = data.filter((statement) => (statement.result_sets?.length ?? 0) > 0);
				activePosition =
					withResults.find((statement) => statement.position === initialPosition)?.position ??
					withResults[0]?.position ??
					data[0]?.position ??
					null;
				activeResultIndex = 0;
			})
			.catch((e) => {
				if (!cancelled) loadError = apiErrorMessage(e);
			})
			.finally(() => {
				if (!cancelled) loading = false;
			});
		return () => {
			cancelled = true;
		};
	});

	const activeStatement = $derived(
		statements.find((statement) => statement.position === activePosition) ?? null
	);
	const resultSets = $derived(activeStatement?.result_sets ?? []);
	const activeSet = $derived(resultSets[activeResultIndex]);
	const resultUrl = $derived(
		readable && activePosition != null && workspaceId && executionId
			? `/workspaces/${workspaceId}/executions/${executionId}/statements/${activePosition}/results?result_index=${activeResultIndex}`
			: ''
	);

	// An EXPLAIN run whose result is one non-null cell is the plan text (#745).
	// The rule is `explain` AND this exact shape, so a multi-column plan (MySQL,
	// SQLite) and a plain 1×1 result both keep the grid untouched.
	const docCell = $derived(
		explain && store.columns.length === 1 && store.rowCount === 1 ? store.cell(0, 0) : null
	);
	const docMode = $derived(docCell !== null && docCell !== undefined && docCell !== UNLOADED);
	const planText = $derived(docMode ? cellText(docCell, store.columns[0]) : '');
	const refusal = $derived(readable ? store.refusal : 'results_runner_only');

	$effect(() => {
		const url = resultUrl;
		const retry = resultRetry;
		if (!url) {
			store.reset();
			lastResultKey = '';
			lastResultRetry = retry;
			return;
		}
		// A new URL or an explicit retry re-issues the stream.
		if (url === lastResultKey && retry === lastResultRetry) return;
		lastResultKey = url;
		lastResultRetry = retry;
		resultView = 'table';
		void store.load(url, activeSet?.rows ?? 0);
	});

	onDestroy(() => store.cancel());

	function statementTitle(statement: QueryStatement): string {
		return (
			statement.sql.trim().split('\n')[0]?.slice(0, 60) ||
			m.components_resultspanel_statement({ position: statement.position })
		);
	}

	async function download() {
		if (activePosition == null || !workspaceId) return;
		exporting = true;
		try {
			const view = exportsView ? `&view=${encodeURIComponent(store.viewParam)}` : '';
			const url = `/workspaces/${workspaceId}/executions/${executionId}/statements/${activePosition}/results?result_index=${activeResultIndex}&format=${exportFormat}${view}`;
			const response = await apiFetch(url);
			if (!response.ok) {
				const failure = await responseError(response);
				// Refused rows leave the screen too; the state there says why.
				if (resultsRefusal(failure.status, failure.apiCode)) return store.withhold(failure);
				throw failure;
			}
			const blob = await response.blob();
			const href = URL.createObjectURL(blob);
			const link = document.createElement('a');
			link.href = href;
			link.download = `${executionId}-${activePosition}.${exportFormat}`;
			document.body.appendChild(link);
			link.click();
			link.remove();
			URL.revokeObjectURL(href);
		} catch (e) {
			toasts.error(`${m.components_resultspanel_export_failed()} ${apiErrorMessage(e)}`);
		} finally {
			exporting = false;
		}
	}
</script>

<div class="flex min-h-0 flex-1 flex-col" data-testid="results-panel">
	{#if !enabled}
		<div class="space-y-2 p-4" aria-label={m.components_resultspanel_waiting_for_results()}>
			<Skeleton class="h-4 w-1/3" />
			<Skeleton class="h-4 w-2/3" />
		</div>
	{:else if loading}
		<div class="space-y-2 p-4" aria-label={m.components_resultspanel_loading_statements()}>
			<Skeleton class="h-4 w-1/3" />
			<Skeleton class="h-4 w-2/3" />
		</div>
	{:else if loadError}
		<ErrorState
			title={m.components_resultspanel_could_not_load_the_results()}
			message={loadError}
			onretry={() => retryTick++}
		/>
	{:else if statements.length === 0}
		<EmptyState
			title={m.components_resultspanel_no_statements()}
			description={m.components_resultspanel_this_execution_did_not_record_any()}
		/>
	{:else}
		<!-- One tab per statement only for a script; the run panel above already
		     shows each statement's status (#393). -->
		{#if statements.length > 1}
			<div
				class="flex shrink-0 items-stretch overflow-x-auto border-b border-border bg-bg-toolbar px-2"
				role="tablist"
				aria-label={m.components_resultspanel_statements()}
			>
				{#each statements as statement (statement.id)}
					{@const hasResults = (statement.result_sets?.length ?? 0) > 0}
					<button
						type="button"
						role="tab"
						aria-selected={statement.position === activePosition}
						class="whitespace-nowrap border-b-2 px-3 py-1.5 text-[11px] font-semibold {statement.position ===
						activePosition
							? 'border-b-primary text-primary'
							: 'border-b-transparent text-text-muted hover:text-text-main'} {hasResults
							? ''
							: 'opacity-60'}"
						title={statementTitle(statement)}
						onclick={() => {
							activePosition = statement.position;
							activeResultIndex = 0;
						}}
					>
						{m.components_resultspanel_statement({ position: statement.position })}
					</button>
				{/each}
			</div>
		{/if}

		{#if resultSets.length > 1}
			<div class="flex shrink-0 items-center gap-1 border-b border-border px-3 py-1">
				{#each resultSets as set (set.result_index)}
					<button
						type="button"
						class="rounded px-2 py-0.5 text-[11px] font-medium {set.result_index ===
						activeResultIndex
							? 'bg-bg-panel text-primary'
							: 'text-text-muted hover:text-text-main'}"
						onclick={() => (activeResultIndex = set.result_index)}
					>
						{m.components_resultspanel_result({ value: set.result_index + 1 })}
					</button>
				{/each}
			</div>
		{/if}

		{#if !refusal && activeSet?.truncated}
			<div
				class="border-b border-amber-200 bg-amber-50 px-3 py-1.5 text-[11px] text-amber-700 dark:border-[#4d3600] dark:bg-[#241a06] dark:text-amber-300"
				role="status"
			>
				{m.components_resultspanel_showing_the_first_rows_the_limit({
					value: activeSet.rows.toLocaleString()
				})}
			</div>
		{/if}

		{#if resultSets.length === 0}
			<EmptyState
				title={m.components_resultspanel_no_rows()}
				description={m.components_resultspanel_this_statement_returned_no_result_set()}
			/>
		{:else if refusal}
			<!-- Each refusal offers one way on: your own run of someone else's
			     query, or your own query run again. -->
			<ResultsRefused
				code={refusal}
				onopen={refusal === 'results_runner_only' ? onopen : undefined}
				onrunagain={refusal === 'results_runner_only' ? undefined : onrunagain}
			/>
		{:else if store.error}
			<ErrorState
				title={m.components_resultspanel_could_not_load_the_result()}
				message={store.error}
				onretry={() => resultRetry++}
			/>
		{:else if store.done && store.rowCount === 0 && store.columns.length === 0}
			<EmptyState
				title={m.components_resultspanel_no_rows()}
				description={m.components_resultspanel_the_statement_returned_an_empty_result()}
			/>
		{:else if store.columns.length === 0}
			<div class="space-y-2 p-4" aria-label={m.components_resultspanel_loading_results()}>
				<Skeleton class="h-4 w-1/3" />
				<Skeleton class="h-4 w-2/3" />
			</div>
		{:else if docMode}
			<!-- The plan is a document, not a table: no grid, no export bar —
			     CodeBlock already copies and scrolls (#745). -->
			<div class="flex min-h-0 flex-1 flex-col p-3">
				<div class="mb-2 flex shrink-0 items-baseline gap-2">
					<span class="truncate text-[11px] font-semibold text-text-main">
						{store.columns[0].name}
					</span>
					<span class="font-mono text-[10px] text-text-muted">
						{store.columns[0].nativeType || store.columns[0].type}
					</span>
				</div>
				<CodeBlock
					code={planText}
					language="text"
					label={m.components_resultspanel_explain_plan()}
					maxHeight="100%"
					class="flex min-h-0 flex-1 flex-col"
				/>
			</div>
		{:else}
			<div
				class="flex shrink-0 items-center gap-1 border-b border-border bg-bg-toolbar px-3 py-1"
				role="group"
				aria-label={m.chart_view_label()}
			>
				<button
					type="button"
					aria-pressed={resultView === 'table'}
					class="rounded px-2 py-0.5 text-[11px] font-semibold {resultView === 'table'
						? 'bg-bg-panel text-primary'
						: 'text-text-muted hover:text-text-main'}"
					onclick={() => (resultView = 'table')}
				>
					{m.chart_view_table()}
				</button>
				<button
					type="button"
					aria-pressed={resultView === 'chart'}
					class="rounded px-2 py-0.5 text-[11px] font-semibold {resultView === 'chart'
						? 'bg-bg-panel text-primary'
						: 'text-text-muted hover:text-text-main'}"
					onclick={showChart}
				>
					{m.chart_view_chart()}
				</button>
			</div>
			{#if resultView === 'chart'}
				{#if ChartView}
					<ChartView
						{store}
						truncated={Boolean(activeSet?.truncated)}
						onback={() => (resultView = 'table')}
					/>
				{:else if chartLoadError}
					<ErrorState
						title={m.chart_load_failed()}
						message={m.chart_load_failed_hint()}
						onretry={showChart}
					/>
				{:else}
					<div class="space-y-2 p-4" aria-label={m.chart_loading()}>
						<Skeleton class="h-4 w-1/3" />
						<Skeleton class="h-4 w-2/3" />
					</div>
				{/if}
			{:else}
				<ResultGrid {store} truncated={Boolean(activeSet?.truncated)}>
					{#snippet actions()}
						<span class="mx-1 h-4 w-px bg-border" aria-hidden="true"></span>
						{#if store.viewActive}
							<select
								bind:value={exportScope}
								aria-label={m.results_view_export_scope()}
								class="rounded border border-border bg-bg-panel px-1.5 py-0.5 text-[11px]"
							>
								<option value="view">{m.results_view_export_current()}</option>
								<option value="original">{m.results_view_export_original()}</option>
							</select>
						{:else}
							<span class="text-[11px] text-text-muted">{m.results_view_export_original()}</span>
						{/if}
						<select
							bind:value={exportFormat}
							aria-label={m.components_resultspanel_export_format()}
							class="rounded border border-border bg-bg-panel px-1.5 py-0.5 text-[11px]"
						>
							<option value="csv">CSV</option>
							<option value="tsv">TSV</option>
							<option value="jsonl">{m.components_resultspanel_json_lines()}</option>
							<option value="arrow">{m.components_resultspanel_arrow()}</option>
						</select>
						<button
							type="button"
							class="rounded border border-border px-2 py-0.5 font-medium text-text-muted hover:border-border-hover hover:text-text-main disabled:opacity-50"
							disabled={activePosition == null || exporting}
							onclick={download}
						>
							{exporting
								? m.components_resultspanel_exporting()
								: m.components_resultspanel_export()}
						</button>
					{/snippet}
				</ResultGrid>
			{/if}
		{/if}
	{/if}
</div>
