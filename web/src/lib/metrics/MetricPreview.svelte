<script lang="ts">
	// Run preview for a metric (#1270): one value, or the first periods of a
	// series when a grain is picked. It runs only when asked, as an ordinary
	// execution (the user's own access, the workload rules, History), and a
	// result is kept as it ran: when the definition, engine, grain or range
	// changes afterwards it is marked out of date, never re-run.
	import { onDestroy } from 'svelte';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { poll, type PollController } from '#lib/util/poll.js';
	import { createLatest } from '#lib/util/latest.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { ResultsStore } from '#lib/results/store.svelte.js';
	import { formatCell } from '#lib/results/format.js';
	import ResultsPanel from '#lib/components/ResultsPanel.svelte';
	import ResultsRefused from '#lib/components/ResultsRefused.svelte';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import {
		cancelRun,
		dayStart,
		PREVIEW_ROWS,
		PreviewRunError,
		readStatement,
		runFailure,
		runStatus,
		startRun,
		TERMINAL,
		type ExecutionStatus,
		type PreviewTarget
	} from './previewRun';

	type RenderOptions = { grain: string; from?: string; to?: string; limit: number };
	type Phase =
		| 'rendering'
		| 'queued'
		| 'running'
		| 'finished'
		| 'failed'
		| 'cancelled'
		| 'timeout'
		| 'error'
		| 'refused';
	type Outcome =
		| { kind: 'value'; text: string }
		| { kind: 'null' }
		| { kind: 'empty' }
		| { kind: 'series'; rows: number };
	type Result = {
		/** What the run was made from: the definition, the engine, the grain and the range. */
		key: string;
		grain: string;
		from: string;
		to: string;
		engine: string;
		filters: string[];
		phase: Phase;
		executionId: string;
		position: number;
		failure: unknown;
		/** Why the rows of the run are not served. */
		refusal?: string;
		outcome: Outcome | null;
	};

	let {
		target,
		engine,
		definitionKey,
		filters,
		grains,
		grain = $bindable(''),
		showGrain = true,
		disabled = false,
		render
	}: {
		/** Where the run goes; null until the metric has one. */
		target: PreviewTarget | null;
		/** The engine's name, as shown with the result. */
		engine: string;
		/** Changes whenever the definition, the table or the engine does. */
		definitionKey: string;
		/** The metric's filters in words, shown with the result. */
		filters: string[];
		/** The grains a series may use; none means one value only. */
		grains: string[];
		grain?: string;
		/** The parent already has a grain picker. */
		showGrain?: boolean;
		disabled?: boolean;
		/** The metric's SQL for this grain and range, capped to `limit` rows. */
		render: (options: RenderOptions) => Promise<string>;
	} = $props();

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	let fromDay = $state('');
	let toDay = $state('');
	let result = $state<Result | null>(null);
	let cancelling = $state(false);

	const grained = $derived(grain !== '');
	const fromIso = $derived(grained ? dayStart(fromDay) : undefined);
	const toIso = $derived(grained ? dayStart(toDay) : undefined);
	const rangeInvalid = $derived(Boolean(fromIso && toIso && fromIso >= toIso));
	const targetKey = $derived(target ? JSON.stringify(target) : '');
	const currentKey = $derived(
		JSON.stringify([definitionKey, targetKey, grain, grained ? fromDay : '', grained ? toDay : ''])
	);
	const stale = $derived(result !== null && result.key !== currentKey);
	const active = $derived(
		result !== null &&
			(result.phase === 'rendering' || result.phase === 'queued' || result.phase === 'running')
	);
	const grainOptions = $derived([
		{ value: '', label: m.metrics_preview_no_grain() },
		...grains.map((value) => ({ value, label: value }))
	]);

	const runs = createLatest();
	let poller: PollController<ExecutionStatus> | undefined;

	function update(patch: Partial<Result>) {
		if (result) result = { ...result, ...patch };
	}

	async function run() {
		if (!target || !workspaceId || disabled || rangeInvalid || active) return;
		const ws = workspaceId;
		const sentTarget = target;
		const current = runs.begin();
		poller?.stop();
		result = {
			key: currentKey,
			grain,
			from: grained ? fromDay : '',
			to: grained ? toDay : '',
			engine,
			filters,
			phase: 'rendering',
			executionId: '',
			position: 1,
			failure: null,
			outcome: null
		};
		try {
			const sql = await render({ grain, from: fromIso, to: toIso, limit: PREVIEW_ROWS });
			if (!current()) return;
			const id = await startRun(ws, sql, sentTarget);
			if (!current()) {
				// Cancelled while it was starting: the run exists now, so stop it.
				void cancelRun(ws, id).catch((e) => toasts.error(apiErrorMessage(e)));
				return;
			}
			// The run exists from here on: it stays cancellable while it is watched.
			// The poller asks at once, retries a failed read and only stops on an end
			// state, so a queued run is still on its way.
			update({ executionId: id, phase: 'running' });
			poller = poll(() => runStatus(ws, id), {
				until: (status) => TERMINAL.has(status),
				onValue: (status) => {
					if (current() && !TERMINAL.has(status)) {
						update({ phase: status === 'queued' ? 'queued' : 'running' });
					}
				}
			});
			const final = (await poller.done) as ExecutionStatus | 'timeout' | 'stopped';
			if (!current() || final === 'stopped') return;
			if (final === 'timeout') return update({ phase: 'timeout' });
			if (final === 'cancelled') return update({ phase: 'cancelled' });
			await finish(ws, id, final === 'failed', current);
		} catch (e) {
			if (!current()) return;
			update({
				phase: 'error',
				failure: {
					code:
						e instanceof PreviewRunError ? e.code : ((e as { code?: string }).code ?? 'internal'),
					message: apiErrorMessage(e)
				}
			});
		}
	}

	// The run ended: say why it failed, or read what it returned.
	async function finish(ws: string, id: string, failed: boolean, current: () => boolean) {
		const statement = await readStatement(ws, id);
		if (!current()) return;
		if (statement?.failure) {
			return update({ phase: 'failed', failure: statement.failure });
		}
		if (failed) {
			// Refused before it had a statement (a full queue, a wait that ran out).
			const failure = await runFailure(ws, id);
			if (current()) update({ phase: 'failed', failure });
			return;
		}
		const rows = statement?.rows ?? 0;
		if (rows === 0) return update({ phase: 'finished', outcome: { kind: 'empty' } });
		const position = statement?.position ?? 1;
		if (result?.grain) {
			return update({ phase: 'finished', position, outcome: { kind: 'series', rows } });
		}
		const store = new ResultsStore();
		await store.load(
			`/workspaces/${ws}/executions/${id}/statements/${position}/results?result_index=0`,
			rows
		);
		if (!current()) return;
		if (store.refusal) return update({ phase: 'refused', refusal: store.refusal });
		if (store.error) throw new Error(store.error);
		// The metric is the last column; a precise value is read from the Arrow
		// cell and written as text, never through a double.
		const column = store.columns.length - 1;
		const value = store.cell(0, column);
		update({
			phase: 'finished',
			position,
			outcome:
				value === null || value === undefined
					? { kind: 'null' }
					: { kind: 'value', text: formatCell(value, store.columns[column]).text }
		});
	}

	async function cancel() {
		if (!result || !active) return;
		const ws = workspaceId;
		const id = result.executionId;
		if (!id) {
			// Nothing is running yet: dropping the answers is enough.
			runs.cancel();
			update({ phase: 'cancelled' });
			return;
		}
		cancelling = true;
		try {
			await cancelRun(ws, id);
			// The run may have ended, or a newer one may own the result by now.
			if (result?.executionId !== id || !active) return;
			runs.cancel();
			poller?.stop();
			update({ phase: 'cancelled' });
		} catch {
			toasts.error(m.metrics_preview_cancel_failed());
		} finally {
			cancelling = false;
		}
	}

	onDestroy(() => {
		runs.cancel();
		poller?.stop();
	});

	function rangeText(r: Result): string {
		if (r.from && r.to) return m.metrics_preview_range_both({ from: r.from, to: r.to });
		if (r.from) return m.metrics_preview_range_from({ from: r.from });
		if (r.to) return m.metrics_preview_range_to({ to: r.to });
		return m.metrics_preview_all_time();
	}
</script>

<div class="rounded-lg border border-border bg-bg-panel p-4" data-testid="metric-preview">
	<div class="flex flex-wrap items-end gap-2">
		<h2 class="mr-auto text-[12px] font-semibold">{m.metrics_preview_title()}</h2>
		{#if showGrain && grains.length > 0}
			<div class="w-32">
				<Select label={m.metrics_preview_grain()} bind:value={grain} options={grainOptions} />
			</div>
		{/if}
		{#if grained}
			<div class="w-36">
				<Input type="date" label={m.metrics_preview_from()} bind:value={fromDay} />
			</div>
			<div class="w-36">
				<Input type="date" label={m.metrics_preview_to()} bind:value={toDay} />
			</div>
		{/if}
		{#if active}
			<Button loading={cancelling} disabled={cancelling} onclick={cancel}>
				{m.metrics_preview_cancel()}
			</Button>
		{:else}
			<Button variant="primary" disabled={disabled || !target || rangeInvalid} onclick={run}>
				{m.metrics_preview_run()}
			</Button>
		{/if}
	</div>
	{#if rangeInvalid}
		<p class="mt-1 text-[11px] text-danger" role="alert">{m.metrics_preview_range_invalid()}</p>
	{/if}
	<p class="mt-2 text-[11px] text-slate-600 dark:text-slate-300">
		{!target ? m.metrics_preview_choose_table() : m.metrics_preview_hint({ rows: PREVIEW_ROWS })}
	</p>

	{#if result}
		<div
			class="mt-3 border-t border-border pt-3 {stale ? 'opacity-60' : ''}"
			data-testid="preview-result"
		>
			{#if stale}
				<p
					class="mb-2 rounded border border-amber-200 bg-amber-50 px-2 py-1 text-[11px] text-amber-700 dark:border-[#4d3600] dark:bg-[#241a06] dark:text-amber-300"
					role="status"
				>
					<Badge tone="warning">{m.metrics_preview_stale_badge()}</Badge>
					{m.metrics_preview_stale()}
				</p>
			{/if}

			{#if result.phase === 'rendering'}
				<p class="text-[12px]" role="status">{m.metrics_preview_rendering()}</p>
			{:else if result.phase === 'queued'}
				<p class="text-[12px]" role="status">{m.metrics_preview_queued()}</p>
			{:else if result.phase === 'running'}
				<p class="text-[12px]" role="status">{m.metrics_preview_running()}</p>
			{:else if result.phase === 'cancelled'}
				<p class="text-[12px]" role="status">{m.metrics_preview_cancelled()}</p>
			{:else if result.phase === 'timeout'}
				<p class="text-[12px]" role="status">{m.metrics_preview_timeout()}</p>
			{:else if result.phase === 'refused'}
				<ResultsRefused code={result.refusal ?? ''} onrunagain={run} />
			{:else if result.phase === 'failed' || result.phase === 'error'}
				<ErrorPanel error={result.failure} scope="statement" open />
			{:else if result.outcome?.kind === 'value'}
				<p
					class="text-3xl font-semibold tabular-nums break-all"
					aria-label={m.metrics_preview_value_label()}
					data-testid="preview-value"
				>
					{result.outcome.text}
				</p>
			{:else if result.outcome?.kind === 'null'}
				<p class="text-3xl font-semibold" data-testid="preview-null">{m.metrics_preview_null()}</p>
				<p class="mt-1 text-[11px] text-slate-600 dark:text-slate-300">
					{m.metrics_preview_null_note()}
				</p>
			{:else if result.outcome?.kind === 'empty'}
				<p class="text-[13px] font-semibold" data-testid="preview-empty">
					{m.metrics_preview_empty_title()}
				</p>
				<p class="mt-1 text-[11px] text-slate-600 dark:text-slate-300">
					{m.metrics_preview_empty_note()}
				</p>
			{:else if result.outcome?.kind === 'series'}
				<div class="flex h-80 min-h-0 flex-col overflow-hidden rounded border border-border">
					<ResultsPanel
						onrunagain={run}
						executionId={result.executionId}
						enabled={true}
						initialPosition={result.position}
					/>
				</div>
				{#if result.outcome.rows >= PREVIEW_ROWS}
					<p class="mt-1 text-[11px] text-amber-700 dark:text-amber-300" role="status">
						{m.metrics_preview_capped({ rows: PREVIEW_ROWS })}
					</p>
				{/if}
			{/if}

			<dl class="mt-3 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-[11px]">
				<dt class="text-slate-600 dark:text-slate-300">{m.metrics_preview_engine()}</dt>
				<dd>{result.engine || m.metrics_preview_default_engine()}</dd>
				<dt class="text-slate-600 dark:text-slate-300">{m.metrics_preview_filters()}</dt>
				<dd>
					{result.filters.length > 0 ? result.filters.join(' · ') : m.metrics_preview_no_filters()}
				</dd>
				{#if result.grain}
					<dt class="text-slate-600 dark:text-slate-300">{m.metrics_preview_grouped()}</dt>
					<dd>{result.grain}</dd>
				{/if}
				<dt class="text-slate-600 dark:text-slate-300">{m.metrics_preview_range()}</dt>
				<dd>{rangeText(result)}</dd>
			</dl>
			{#if result.executionId}
				<p class="mt-2 text-[11px]">
					<a class="text-primary underline" href={resolve('history')}>
						{m.metrics_preview_history()}
					</a>
				</p>
			{/if}
		</div>
	{/if}
</div>
