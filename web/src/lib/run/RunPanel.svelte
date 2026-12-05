<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import { formatDuration } from '#lib/util/time.js';
	import { engineMessage, orderedStatements, type RunState, type StatementState } from './reducer';

	let {
		state,
		executing,
		canCancel,
		oncancel,
		onrerun,
		onpick,
		ondetails,
		link = '',
		located,
		onlocate
	}: {
		state: RunState;
		executing: boolean;
		canCancel: boolean;
		oncancel: () => void;
		onrerun: (position: number) => void;
		onpick?: (position: number) => void;
		ondetails?: () => void;
		// The address of this run in History (#1208); empty when there is none to share.
		link?: string;
		// Where in the tab an engine error is, for the statements whose position
		// could be told reliably (#1204): only these get a way to jump there.
		located?: Record<number, { line: number; column: number }>;
		onlocate?: (position: number) => void;
	} = $props();

	const statements = $derived(orderedStatements(state));
	const failed = $derived(
		statements.find((s) => s.status === 'failed' || s.status === 'cancelled')
	);
	const skipped = $derived(statements.filter((s) => s.status === 'skipped'));
	const interrupted = $derived(statements.find((s) => s.errorCode === 'interrupted'));

	function firstLine(sql: string): string {
		return (
			sql
				.split('\n')
				.find((line) => line.trim())
				?.trim() ?? ''
		);
	}

	// Rows only for a statement that finished: a failed one has none to count.
	function rowsLabel(statement: StatementState): string {
		if (statement.rowsReturned == null || statement.status !== 'finished') return '';
		const rows = statement.rowsReturned;
		return plural(rows, m.run_runpanel_row_count_one, m.run_runpanel_row_count_other);
	}

	// What a write affected, apart from the rows a query returned (#1209). Zero is
	// shown; a count the engine did not report is not.
	function affectedLabel(statement: StatementState): string {
		if (statement.updateCount == null || statement.status !== 'finished') return '';
		return plural(
			statement.updateCount,
			m.run_runpanel_rows_affected_one,
			m.run_runpanel_rows_affected_other
		);
	}

	// A lone statement is summarised in the header; the list (one row per
	// statement) is for scripts, where it tells the statements apart (#393).
	const single = $derived(statements.length === 1 ? statements[0] : null);
	const singleError = $derived(
		single && single.status === 'failed' && single.errorCode ? single : null
	);
</script>

{#snippet locate(position: number)}
	{@const at = located?.[position]}
	{#if at && onlocate}
		<div class="mt-1">
			<Button size="sm" onclick={() => onlocate(position)}>
				{m.run_runpanel_go_to_error({ line: at.line, column: at.column })}
			</Button>
		</div>
	{/if}
{/snippet}

<section
	class="flex flex-col border-t border-border bg-bg-panel"
	aria-label={m.run_runpanel_run_progress()}
>
	<header
		class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-border px-3.5 py-1.5 text-[11px]"
	>
		<StatusBadge kind="execution" status={state.status} />
		{#if state.status === 'queued' && state.queue}
			<span class="font-semibold">
				{m.run_runpanel_queued({
					position: state.queue.position,
					wait: formatDuration(state.queue.wait_ms),
					class: state.queue.class
				})}
			</span>
		{/if}
		{#if single}
			{#if rowsLabel(single)}
				<span class="font-semibold">{rowsLabel(single)}</span>
			{/if}
			{#if affectedLabel(single)}
				<span class="font-semibold">{affectedLabel(single)}</span>
			{/if}
			{#if single.durationMs != null}
				<span class="text-slate-600 dark:text-slate-300">{formatDuration(single.durationMs)}</span>
			{/if}
			{#if single.truncated}
				<Badge tone="warning">{m.run_runpanel_truncated()}</Badge>
			{/if}
		{:else if statements.length > 1}
			<span class="text-slate-600 dark:text-slate-300">
				{m.run_runpanel_statements({ count: statements.length })}
			</span>
		{/if}
		<span class="flex-1"></span>
		{#if state.target}
			<span class="text-slate-600 dark:text-slate-300">
				{state.target.engine_name} · {state.target.catalog_name}{state.target.schema
					? `.${state.target.schema}`
					: ''}
			</span>
		{/if}
		{#if state.readOnly}
			<Badge tone="warning">{m.common_read_only()}</Badge>
		{/if}
		{#if link}
			<CopyButton value={link} label={m.history_execution_link()} />
		{/if}
		{#if ondetails}
			<Button size="sm" onclick={ondetails}>{m.history_execution_details()}</Button>
		{/if}
		{#if executing && canCancel}
			<Button size="sm" onclick={oncancel}>{m.common_cancel()}</Button>
		{/if}
	</header>

	{#if interrupted}
		<div
			class="border-b border-amber-200 bg-amber-50 px-3.5 py-2 text-[11px] text-amber-900 dark:border-[#4d3600] dark:bg-[#241a06] dark:text-amber-300"
		>
			<p>
				{m.run_runpanel_the_run_stopped_because_the_baleia_worker()}
				{interrupted.position}
				{m.run_runpanel_may_or_may_not_have_completed_on_the_engin()}
			</p>
			<div class="mt-1 flex gap-2">
				<Button size="sm" onclick={() => onrerun(interrupted.position)}>
					{m.run_runpanel_re_run_from_statement()}
					{interrupted.position}
				</Button>
				<Button size="sm" onclick={() => onrerun(interrupted.position + 1)}>
					{m.run_runpanel_re_run_from_statement()}
					{interrupted.position + 1}
				</Button>
			</div>
		</div>
	{:else if failed && skipped.length > 0}
		<div
			class="border-b border-red-200 bg-red-50 px-3.5 py-2 text-[11px] text-red-800 dark:border-[#4d1111] dark:bg-[#1f0f0f] dark:text-red-300"
		>
			<p>
				{m.run_runpanel_statement_failed_statements_were_not_run({
					position: failed.position,
					position2: skipped[0].position,
					position3: skipped[skipped.length - 1].position
				})}
			</p>
			<div class="mt-1 flex gap-2">
				<Button size="sm" onclick={() => onrerun(failed.position)}>
					{m.run_runpanel_re_run_from_statement_2({ position: failed.position })}
				</Button>
				<Button size="sm" onclick={() => onrerun(skipped[0].position)}>
					{m.run_runpanel_re_run_from_statement_2({ position: skipped[0].position })}
				</Button>
			</div>
		</div>
	{/if}

	{#if singleError}
		<div class="px-3.5 py-2">
			<ErrorPanel
				open
				scope="statement"
				error={{
					code: singleError.errorCode,
					error_native: engineMessage(singleError.errorCode!, singleError.errorMessage)
				}}
			/>
			{@render locate(singleError.position)}
		</div>
	{:else if state.errorCode === 'queue_timeout' || state.errorCode === 'queue_full'}
		<div class="px-3.5 py-2">
			<ErrorPanel open error={{ code: state.errorCode }} />
		</div>
	{:else if statements.length > 1}
		<ol class="max-h-40 overflow-y-auto px-3.5 py-1 text-[11px]">
			{#each statements as statement (statement.position)}
				<li class="flex flex-col gap-1 border-b border-border/60 py-1 last:border-b-0">
					<div class="flex items-center gap-2">
						<span class="w-5 shrink-0 font-mono text-slate-600 dark:text-slate-300">
							{statement.position}
						</span>
						{#if statement.status !== 'finished'}
							<StatusBadge kind="statement" status={statement.status} />
						{/if}
						<button
							type="button"
							class="min-w-0 flex-1 truncate text-left font-mono text-slate-600 hover:text-primary dark:text-slate-300"
							title={statement.sql}
							onclick={() => onpick?.(statement.position)}
						>
							{firstLine(statement.sql)}
						</button>
						{#if statement.truncated}
							<Badge tone="warning">{m.run_runpanel_truncated()}</Badge>
						{/if}
						{#if rowsLabel(statement)}
							<span class="shrink-0">{rowsLabel(statement)}</span>
						{/if}
						{#if affectedLabel(statement)}
							<span class="shrink-0">{affectedLabel(statement)}</span>
						{/if}
						{#if statement.durationMs != null}
							<span class="w-14 shrink-0 text-right text-slate-600 dark:text-slate-300">
								{formatDuration(statement.durationMs)}
							</span>
						{/if}
					</div>
					{#if statement.status === 'failed' && statement.errorCode}
						<div class="pl-7">
							<ErrorPanel
								open
								scope="statement"
								error={{
									code: statement.errorCode,
									error_native: engineMessage(statement.errorCode, statement.errorMessage)
								}}
							/>
							{@render locate(statement.position)}
						</div>
					{/if}
				</li>
			{/each}
		</ol>
	{:else if statements.length === 0}
		<p class="px-3.5 py-2 text-[11px] text-slate-600 dark:text-slate-300">
			{m.run_runpanel_waiting_for_the_first_statement()}
		</p>
	{/if}
</section>
