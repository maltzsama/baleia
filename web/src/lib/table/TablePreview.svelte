<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { apiErrorMessage, apiFetch, client } from '#lib/api/client.js';
	import { poll } from '#lib/util/poll.js';
	import { columnMeta, formatCell, type ColumnMeta } from '#lib/results/format.js';
	import { responseError } from '#lib/results/store.svelte.js';
	import { resultsRefusal } from '#lib/errors/catalog.js';
	import ResultsRefused from '#lib/components/ResultsRefused.svelte';
	import type { MetadataTableDetail } from '#lib/metadata/client.js';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Loader from '#lib/ui/Skeleton.svelte';

	// The table's first rows (#1210). It runs only when the person asks, never on
	// opening the tab, and what it shows belongs to the table and engine it was
	// run for: another table or binding starts from the button again.
	let {
		workspaceId,
		detail,
		current
	}: { workspaceId: string; detail: MetadataTableDetail; current: boolean } = $props();

	let ran = $state(false);
	let loading = $state(false);
	let error = $state('');
	let refusal = $state('');
	// The preview formats cells like the result grid: one set of rules from the
	// Arrow schema (#1199).
	let columns = $state.raw<ColumnMeta[]>([]);
	let rows = $state.raw<unknown[][]>([]);
	let run = 0;
	let stopPoll: (() => void) | undefined;

	const previewKey = $derived(`${detail.id}:${detail.binding_id ?? ''}`);
	let shownKey = '';

	$effect(() => {
		const key = previewKey;
		if (key === shownKey) return;
		shownKey = key;
		stop();
		ran = false;
		error = '';
		refusal = '';
		columns = [];
		rows = [];
	});

	function stop() {
		run += 1;
		stopPoll?.();
		stopPoll = undefined;
		loading = false;
	}

	$effect(() => () => stop());

	async function runPreview() {
		if (!current || !detail.preview_sql) return;
		const runId = ++run;
		ran = true;
		loading = true;
		error = '';
		refusal = '';
		columns = [];
		rows = [];
		try {
			const { data, error: startError } = await client.POST('/workspaces/{id}/executions', {
				params: { path: { id: workspaceId } },
				body: {
					workspace_id: workspaceId,
					sql: detail.preview_sql,
					target: detail.binding_id ? { binding_id: detail.binding_id } : undefined
				}
			});
			if (startError || !data)
				throw new Error(
					apiErrorMessage(startError, m.components_tabledetail_could_not_start_the_preview())
				);

			const executionId = data.id;
			if (runId !== run) return;
			const controller = poll(
				async () => {
					const { data: execution } = await client.GET(
						'/workspaces/{id}/executions/{execution_id}',
						{ params: { path: { id: workspaceId, execution_id: executionId } } }
					);
					return execution;
				},
				{
					until: (execution) =>
						!!execution && ['finished', 'failed', 'cancelled'].includes(execution.status),
					intervals: [400, 800, 1500, 2500]
				}
			);
			stopPoll = controller.stop;
			const execution = await controller.done;
			if (runId !== run) return;
			if (!execution || typeof execution === 'string') {
				throw new Error(m.components_tabledetail_the_preview_did_not_finish_in_time());
			}
			if (execution.status !== 'finished') {
				throw new Error(
					execution.status === 'cancelled'
						? m.components_tabledetail_preview_cancelled()
						: m.components_tabledetail_preview_failed()
				);
			}

			const response = await apiFetch(
				`/workspaces/${workspaceId}/executions/${executionId}/results`
			);
			if (runId !== run) return;
			if (!response.ok) {
				const failure = await responseError(response);
				if (runId !== run) return;
				refusal = resultsRefusal(failure.status, failure.apiCode);
				if (refusal) return;
				throw new Error(m.components_tabledetail_preview_failed());
			}
			const buffer = await response.arrayBuffer();
			if (runId !== run) return;
			if (buffer.byteLength === 0) {
				columns = [];
				rows = [];
				return;
			}
			const { tableFromIPC } = await import('apache-arrow/ipc/serialization');
			if (runId !== run) return;
			const decoded = tableFromIPC(new Uint8Array(buffer));
			const metas = decoded.schema.fields.map(columnMeta);
			const vectors = metas.map((_, index) => decoded.getChildAt(index));
			columns = metas;
			rows = Array.from({ length: Math.min(decoded.numRows, 100) }, (_, row) =>
				vectors.map((vector) => vector?.get(row) ?? null)
			);
		} catch (e) {
			if (runId === run) error = apiErrorMessage(e);
		} finally {
			if (runId === run) {
				stopPoll = undefined;
				loading = false;
			}
		}
	}
</script>

<div class="flex flex-col gap-3 px-4 py-3">
	<div class="flex flex-wrap items-center gap-2">
		<Button
			variant="secondary"
			size="sm"
			disabled={!current || !detail.preview_sql || loading}
			onclick={runPreview}
		>
			{ran ? m.tabledetail_preview_rerun() : m.tabledetail_preview_run()}
		</Button>
		<p class="text-[11px] text-text-muted">
			{detail.preview_sql ? m.tabledetail_preview_hint() : m.tabledetail_preview_unavailable()}
		</p>
	</div>

	{#if loading}
		<div class="space-y-2" aria-label={m.components_tabledetail_running_preview()} role="status">
			<Loader class="h-4 w-2/3" />
			<Loader class="h-4 w-3/4" />
			<Loader class="h-4 w-1/2" />
		</div>
	{:else if refusal}
		<!-- The button above already runs the preview again. -->
		<ResultsRefused code={refusal} />
	{:else if error}
		<ErrorState
			title={m.components_tabledetail_preview_failed()}
			message={error}
			onretry={runPreview}
		/>
	{:else if ran && columns.length === 0}
		<EmptyState
			title={m.components_tabledetail_no_rows()}
			description={m.components_tabledetail_the_preview_returned_no_rows()}
		/>
	{:else if ran}
		<div class="overflow-auto">
			<table class="w-full border-separate border-spacing-0 text-left text-xs">
				<thead>
					<tr>
						{#each columns as column, columnIndex (columnIndex)}
							<th
								class="sticky top-0 border-b border-border bg-bg-toolbar px-3 py-2 text-[11px] font-semibold uppercase text-text-muted"
							>
								{column.name}
							</th>
						{/each}
					</tr>
				</thead>
				<tbody>
					{#if rows.length === 0}
						<tr>
							<td class="px-3 py-3 text-text-muted" colspan={columns.length}>
								{m.components_tabledetail_the_preview_returned_no_rows()}
							</td>
						</tr>
					{/if}
					{#each rows as row, index (index)}
						<tr class="hover:[&>td]:bg-bg-toolbar">
							{#each row as cell, cellIndex (cellIndex)}
								{@const display = formatCell(cell, columns[cellIndex])}
								<td
									class="whitespace-nowrap border-b border-border px-3 py-1.5 font-mono {display.align ===
									'right'
										? 'text-right'
										: ''} {display.null ? 'italic text-text-muted' : ''}"
									title={display.text}
								>
									{display.text}
								</td>
							{/each}
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</div>
