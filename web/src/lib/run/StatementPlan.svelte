<script lang="ts">
	// Where the time went inside one executed statement (#1212): its stages and
	// operators as the engine measured them. Nothing is loaded until it is asked
	// for, and asking never runs the statement. Every number is a measurement of
	// the run; there are no estimates here to confuse them with.
	import { m } from '#lib/paraglide/messages.js';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import { formatBytes } from '#lib/util/size.js';
	import { formatDuration } from '#lib/util/time.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import PlanGraph from './PlanGraph.svelte';
	import {
		highlightsByStage,
		highlightsOf,
		layout,
		stageNumber,
		type Highlight,
		type PlanOperator,
		type PlanStage,
		type StatementPlan
	} from './plan';

	let {
		workspaceId,
		executionId,
		position
	}: { workspaceId: string; executionId: string; position: number } = $props();

	let open = $state(false);
	let phase = $state<'idle' | 'loading' | 'ready' | 'error'>('idle');
	let plan = $state<StatementPlan | null>(null);
	let error = $state('');
	let selected = $state('');
	let seq = 0;

	async function load() {
		const mine = ++seq;
		phase = 'loading';
		error = '';
		try {
			const { data, error: readError } = await client.GET(
				'/workspaces/{id}/executions/{execution_id}/statements/{position}/plan',
				{ params: { path: { id: workspaceId, execution_id: executionId, position } } }
			);
			if (mine !== seq) return;
			if (readError || !data) {
				error = apiErrorMessage(readError, m.plan_failed_to_load());
				phase = 'error';
				return;
			}
			plan = data;
			selected = data.stages[0]?.id ?? '';
			phase = 'ready';
		} catch (e) {
			if (mine !== seq) return;
			error = apiErrorMessage(e);
			phase = 'error';
		}
	}

	function toggle() {
		open = !open;
		if (open && phase === 'idle') void load();
	}

	// What it was asked about changed: nothing read for the old one applies.
	$effect(() => {
		void workspaceId;
		void executionId;
		void position;
		return () => {
			seq++;
		};
	});

	const stages = $derived(plan?.stages ?? []);
	const highlights = $derived(highlightsOf(stages, plan?.stages_truncated ?? false));
	const marks = $derived(highlightsByStage(highlights));
	const placed = $derived(layout(stages));
	const current = $derived(stages.find((s) => s.id === selected));

	const duration = (ms: number | null | undefined) => (ms == null ? '—' : formatDuration(ms));
	const bytes = (value: number | null | undefined) => (value == null ? '—' : formatBytes(value));
	const rows = (value: number | null | undefined) => (value == null ? '—' : value.toLocaleString());
	const amount = (b: number | null | undefined, r: number | null | undefined) =>
		b == null && r == null ? '—' : `${bytes(b)} · ${rows(r)}`;

	function describe(h: Highlight): string {
		const stage = m.plan_stage({ id: stageNumber(h.stage) });
		switch (h.kind) {
			case 'expensive':
				return m.plan_highlight_expensive({
					stage,
					share: Math.round(h.share * 100),
					cpu: formatDuration(h.cpuMs),
					total: formatDuration(h.totalCpuMs)
				});
			case 'skew':
				return m.plan_highlight_skew({
					stage,
					max: formatDuration(h.maxMs),
					average: formatDuration(h.averageMs),
					ratio: h.ratio.toFixed(1),
					tasks: h.tasks
				});
			case 'spill':
				return m.plan_highlight_spill({
					stage,
					spilled: formatBytes(h.spilledBytes),
					peak: h.peakMemoryBytes == null ? '—' : formatBytes(h.peakMemoryBytes)
				});
		}
	}

	function kindLabel(kind: Highlight['kind']): string {
		switch (kind) {
			case 'expensive':
				return m.plan_mark_expensive();
			case 'skew':
				return m.plan_mark_skew();
			case 'spill':
				return m.plan_mark_spill();
		}
	}

	function unavailable(reason: StatementPlan['reason']): string {
		switch (reason) {
			case 'engine_unsupported':
				return m.plan_unavailable_engine_unsupported();
			case 'not_retained':
				return m.plan_unavailable_not_retained();
			case 'no_engine_query':
				return m.plan_unavailable_no_engine_query();
			case 'no_stages':
				return m.plan_unavailable_no_stages();
			default:
				return m.plan_unavailable_engine_error();
		}
	}

	function operatorsOf(stage: PlanStage): PlanOperator[] {
		return stage.operators;
	}
</script>

<div class="mt-2">
	<Button size="sm" onclick={toggle} ariaExpanded={open}>
		{open ? m.plan_hide() : m.plan_show()}
	</Button>

	{#if open}
		<div class="mt-2 flex flex-col gap-3" aria-live="polite">
			{#if phase === 'loading'}
				<div class="space-y-2" role="status" aria-label={m.plan_loading()}>
					<Skeleton class="h-4 w-full" />
					<Skeleton class="h-4 w-2/3" />
				</div>
			{:else if phase === 'error'}
				<ErrorState title={m.plan_failed_to_load()} message={error} onretry={load} />
			{:else if plan && plan.availability === 'unavailable'}
				<p class="text-[11px] text-text-muted" role="status">{unavailable(plan.reason)}</p>
			{:else if plan}
				<div class="flex flex-wrap items-center gap-2 text-[11px] text-text-muted">
					<Badge tone="info">{m.plan_basis_measured()}</Badge>
					<span>{m.plan_basis_note()}</span>
				</div>

				{#if highlights.length > 0}
					<section aria-label={m.plan_highlights()}>
						<h4 class="mb-1 text-[10px] font-bold uppercase tracking-wide text-text-muted">
							{m.plan_highlights()}
						</h4>
						<ul class="flex flex-col gap-1">
							{#each highlights as h (`${h.kind}:${h.stage}`)}
								<li class="flex flex-wrap items-center gap-2 text-[11px]">
									<Badge tone="warning">{kindLabel(h.kind)}</Badge>
									<span>{describe(h)}</span>
									<button
										type="button"
										class="text-primary underline"
										onclick={() => (selected = h.stage)}
									>
										{m.plan_show_stage({ id: stageNumber(h.stage) })}
									</button>
								</li>
							{/each}
						</ul>
					</section>
				{:else}
					<p class="text-[11px] text-text-muted">{m.plan_no_highlights()}</p>
				{/if}

				<PlanGraph {stages} {selected} {marks} onselect={(id) => (selected = id)} />

				<table class="w-full text-left text-[11px]">
					<caption class="sr-only">{m.plan_table_caption()}</caption>
					<thead>
						<tr class="text-text-muted">
							<th scope="col" class="py-0.5 font-semibold">{m.plan_col_stage()}</th>
							<th scope="col" class="py-0.5 text-right font-semibold">{m.plan_col_tasks()}</th>
							<th scope="col" class="py-0.5 text-right font-semibold">
								{m.execution_details_cpu()}
							</th>
							<th scope="col" class="py-0.5 text-right font-semibold">{m.plan_col_input()}</th>
							<th scope="col" class="py-0.5 text-right font-semibold">{m.plan_col_output()}</th>
							<th scope="col" class="py-0.5 text-right font-semibold">
								{m.execution_details_peak_memory()}
							</th>
							<th scope="col" class="py-0.5 text-right font-semibold">
								{m.execution_details_spilled()}
							</th>
						</tr>
					</thead>
					<tbody>
						{#each placed as p (p.stage.id)}
							<tr class={p.stage.id === selected ? 'bg-bg-toolbar' : ''}>
								<th scope="row" class="py-0.5 font-normal" style:padding-left="{p.depth * 12}px">
									<button
										type="button"
										class="underline"
										aria-pressed={p.stage.id === selected}
										onclick={() => (selected = p.stage.id)}
									>
										{m.plan_stage({ id: stageNumber(p.stage.id) })}
									</button>
									{#each marks.get(p.stage.id) ?? [] as kind (kind)}
										<Badge tone="warning">{kindLabel(kind)}</Badge>
									{/each}
								</th>
								<td class="text-right font-mono">{p.stage.tasks}</td>
								<td class="text-right font-mono">{duration(p.stage.measured.cpu_ms)}</td>
								<td class="text-right font-mono">
									{amount(p.stage.measured.input_bytes, p.stage.measured.input_rows)}
								</td>
								<td class="text-right font-mono">
									{amount(p.stage.measured.output_bytes, p.stage.measured.output_rows)}
								</td>
								<td class="text-right font-mono">{bytes(p.stage.measured.peak_memory_bytes)}</td>
								<td class="text-right font-mono">{bytes(p.stage.measured.spilled_bytes)}</td>
							</tr>
						{/each}
					</tbody>
				</table>
				{#if plan.stages_truncated}
					<p class="text-[11px] text-text-muted" role="status">{m.plan_stages_truncated()}</p>
				{/if}

				{#if current}
					<section
						class="rounded-md border border-border px-3 py-2"
						aria-label={m.plan_stage_details({ id: stageNumber(current.id) })}
					>
						<h4 class="mb-1 text-[11px] font-semibold">
							{m.plan_stage_details({ id: stageNumber(current.id) })}
						</h4>
						<dl class="grid grid-cols-2 gap-x-4 gap-y-1 text-[11px] sm:grid-cols-3">
							<div>
								<dt class="text-text-muted">{m.execution_details_cpu()}</dt>
								<dd class="font-mono">{duration(current.measured.cpu_ms)}</dd>
							</div>
							<div>
								<dt class="text-text-muted">{m.plan_scheduled()}</dt>
								<dd class="font-mono">{duration(current.measured.scheduled_ms)}</dd>
							</div>
							<div>
								<dt class="text-text-muted">{m.plan_blocked()}</dt>
								<dd class="font-mono">{duration(current.measured.blocked_ms)}</dd>
							</div>
							<div>
								<dt class="text-text-muted">{m.plan_col_input()}</dt>
								<dd class="font-mono">
									{amount(current.measured.input_bytes, current.measured.input_rows)}
								</dd>
							</div>
							<div>
								<dt class="text-text-muted">{m.plan_col_output()}</dt>
								<dd class="font-mono">
									{amount(current.measured.output_bytes, current.measured.output_rows)}
								</dd>
							</div>
							<div>
								<dt class="text-text-muted">{m.execution_details_peak_memory()}</dt>
								<dd class="font-mono">{bytes(current.measured.peak_memory_bytes)}</dd>
							</div>
							<div>
								<dt class="text-text-muted">{m.execution_details_spilled()}</dt>
								<dd class="font-mono">{bytes(current.measured.spilled_bytes)}</dd>
							</div>
							<div>
								<dt class="text-text-muted">{m.plan_task_cpu()}</dt>
								<dd class="font-mono">
									{duration(current.measured.task_cpu_ms_min)} – {duration(
										current.measured.task_cpu_ms_max
									)}
								</dd>
							</div>
						</dl>

						{#if operatorsOf(current).length > 0}
							<table class="mt-2 w-full text-left text-[11px]">
								<caption class="sr-only">{m.plan_operators_caption()}</caption>
								<thead>
									<tr class="text-text-muted">
										<th scope="col" class="py-0.5 font-semibold">{m.plan_col_operator()}</th>
										<th scope="col" class="py-0.5 text-right font-semibold">
											{m.execution_details_cpu()}
										</th>
										<th scope="col" class="py-0.5 text-right font-semibold">{m.plan_col_wall()}</th>
										<th scope="col" class="py-0.5 text-right font-semibold">
											{m.plan_col_input()}
										</th>
										<th scope="col" class="py-0.5 text-right font-semibold">
											{m.plan_col_output()}
										</th>
										<th scope="col" class="py-0.5 text-right font-semibold">
											{m.execution_details_peak_memory()}
										</th>
										<th scope="col" class="py-0.5 text-right font-semibold">
											{m.execution_details_spilled()}
										</th>
									</tr>
								</thead>
								<tbody>
									{#each operatorsOf(current) as operator, index (`${operator.plan_node_id ?? ''}:${operator.type}:${index}`)}
										<tr>
											<th scope="row" class="py-0.5 font-mono font-normal">{operator.type}</th>
											<td class="text-right font-mono">{duration(operator.cpu_ms)}</td>
											<td class="text-right font-mono">{duration(operator.wall_ms)}</td>
											<td class="text-right font-mono">
												{amount(operator.input_bytes, operator.input_rows)}
											</td>
											<td class="text-right font-mono">
												{amount(operator.output_bytes, operator.output_rows)}
											</td>
											<td class="text-right font-mono">{bytes(operator.peak_memory_bytes)}</td>
											<td class="text-right font-mono">{bytes(operator.spilled_bytes)}</td>
										</tr>
									{/each}
								</tbody>
							</table>
							{#if current.operators_truncated}
								<p class="mt-1 text-[11px] text-text-muted" role="status">
									{m.plan_operators_truncated()}
								</p>
							{/if}
						{:else}
							<p class="mt-1 text-[11px] text-text-muted">{m.plan_no_operators()}</p>
						{/if}
					</section>
				{/if}
			{/if}
		</div>
	{/if}
</div>
