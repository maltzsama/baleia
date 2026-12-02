<script lang="ts">
	import { m } from '$lib/paraglide/messages';
	import { apiErrorMessage, apiFetch, client } from '$lib/api/client';
	import { workspaceStore } from '$lib/stores/workspace.svelte';
	import { editor } from '$lib/stores/editor.svelte';
	import { toasts } from '$lib/ui/toast.svelte';
	import { poll } from '$lib/util/poll';
	import { columnMeta, formatCell, type ColumnMeta } from '$lib/results/format';
	import { canOpenInBI } from '$lib/ui/patterns/kindIcon';
	import { loadTable, type MetadataTableDetail, type TableRef } from '$lib/metadata/client';
	import { unsupportedReason } from '$lib/metadata/unsupported';
	import Badge from '$lib/ui/Badge.svelte';
	import Button from '$lib/ui/Button.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorState from '$lib/ui/ErrorState.svelte';
	import Loader from '$lib/ui/Skeleton.svelte';
	import Modal from '$lib/ui/Modal.svelte';
	import MarkdownView from '$lib/ui/patterns/MarkdownView.svelte';
	import RelativeTime from '$lib/ui/patterns/RelativeTime.svelte';
	import CopyButton from '$lib/ui/patterns/CopyButton.svelte';
	import DocEditor from '$lib/semantic/DocEditor.svelte';
	import DocumentColumns from '$lib/semantic/DocumentColumns.svelte';
	import LineageGraph from './LineageGraph.svelte';
	import type { SemanticDoc } from '$lib/semantic/docs';
	import BIConnectionDialog from '$lib/bi/BIConnectionDialog.svelte';

	let { table, focusColumn = '' }: { table: TableRef | null; focusColumn?: string } = $props();

	const workspaceId = $derived(workspaceStore.current?.id ?? '');

	let loading = $state(false);
	let error = $state('');
	let bindingId = $state('');
	// What was last loaded, and for which table and binding (#456). The view
	// only shows a detail of the selected table, and actions only run on the
	// detail of the selected binding, so a pending switch never acts on the
	// previous object.
	let loaded = $state<{ detail: MetadataTableDetail; tableId: string; bindingId: string } | null>(
		null
	);
	const detail = $derived(
		loaded && table && loaded.tableId === table.tableId ? loaded.detail : null
	);
	const detailCurrent = $derived(!!detail && loaded?.bindingId === bindingId);
	let colSearch = $state('');
	let expandedCol = $state<string | null>(null);
	let lastTableId = '';
	let retryTick = $state(0);
	let docEditorOpen = $state(false);
	let docColumn = $state<string | null>(null);
	let docForEdit = $state<SemanticDoc | null>(null);
	let columnsOpen = $state(false);

	// A new table selects its first binding; picking an engine keeps the table
	// and only changes the rendering binding (types, qualified name, preview).
	$effect(() => {
		const id = table?.tableId ?? '';
		if (id === lastTableId) return;
		lastTableId = id;
		bindingId = table?.bindings[0]?.binding_id ?? '';
		colSearch = '';
		expandedCol = null;
	});

	$effect(() => {
		const ref = table;
		const binding = bindingId;
		// Retry is driven by a tick so re-running the same read re-issues it.
		void retryTick;
		if (!ref) {
			loaded = null;
			error = '';
			loading = false;
			return;
		}
		// Wait for the reset effect when the table just changed.
		if (ref.tableId !== lastTableId) return;
		if (!workspaceId) return;

		let cancelled = false;
		loading = true;
		error = '';
		loadTable(workspaceId, ref.tableId, binding || undefined)
			.then((result) => {
				if (!cancelled) loaded = { detail: result, tableId: ref.tableId, bindingId: binding };
			})
			.catch((e) => {
				if (!cancelled) error = apiErrorMessage(e);
			})
			.finally(() => {
				if (!cancelled) loading = false;
			});
		return () => {
			cancelled = true;
		};
	});

	const filteredColumns = $derived(
		(detail?.columns ?? []).filter((column) => {
			if (!colSearch) return true;
			return column.name.toLowerCase().includes(colSearch.toLowerCase());
		})
	);

	// A link to a column (#474) opens the table with that column expanded,
	// scrolled into view and focused, once per table and column.
	let focusedFor = '';
	$effect(() => {
		const name = focusColumn;
		const loadedName = detail?.columns.some((column) => column.name === name) ? name : '';
		if (!loadedName || !detail) return;
		const key = `${detail.id}:${loadedName}`;
		if (focusedFor === key) return;
		focusedFor = key;
		colSearch = '';
		expandedCol = loadedName;
		requestAnimationFrame(() => {
			const row = document.querySelector<HTMLElement>(
				`[data-column="${CSS.escape(loadedName)}"] button`
			);
			row?.scrollIntoView?.({ block: 'center' });
			row?.focus();
		});
	});

	const hasBindings = $derived((table?.bindings.length ?? 0) > 1);
	const selectedBinding = $derived(
		table?.bindings.find((binding) => binding.binding_id === bindingId) ?? table?.bindings[0]
	);
	// The BI file points at the gateway (ADR 0017). Only a Trino target can be
	// served; the guided dialog explains any missing gateway or workspace
	// prerequisite instead of hiding the action.
	const biAvailable = $derived(!!selectedBinding && canOpenInBI(selectedBinding.engine_kind));

	let biOpen = $state(false);
	let biTool = $state<'tableau' | 'powerbi'>('tableau');

	function openBI(tool: 'tableau' | 'powerbi') {
		biTool = tool;
		biOpen = true;
	}

	function insertName() {
		if (!detailCurrent || !detail?.qualified_name) return;
		editor.insert(detail.qualified_name);
		toasts.success(m.components_tabledetail_inserted_into_the_editor());
	}

	// ── Preview ──────────────────────────────────────────────────────────
	let previewOpen = $state(false);
	let previewLoading = $state(false);
	let previewError = $state('');
	// The preview formats cells like the result grid: one set of rules from the
	// Arrow schema (#1199).
	let previewColumns = $state.raw<ColumnMeta[]>([]);
	let previewRows = $state.raw<unknown[][]>([]);
	let previewRun = 0;
	let stopPreviewPoll: (() => void) | undefined;

	async function runPreview() {
		if (!detailCurrent || !detail?.preview_sql || !table) return;
		const runId = ++previewRun;
		previewOpen = true;
		previewLoading = true;
		previewError = '';
		previewColumns = [];
		previewRows = [];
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
			if (runId !== previewRun) return;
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
			stopPreviewPoll = controller.stop;
			const execution = await controller.done;
			if (runId !== previewRun) return;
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
			if (!response.ok) throw new Error(`Could not load the preview (${response.status})`);
			const buffer = await response.arrayBuffer();
			if (buffer.byteLength === 0) {
				previewColumns = [];
				previewRows = [];
				return;
			}
			const { tableFromIPC } = await import('apache-arrow/ipc/serialization');
			const decoded = tableFromIPC(new Uint8Array(buffer));
			const columns = decoded.schema.fields.map(columnMeta);
			const vectors = columns.map((_, index) => decoded.getChildAt(index));
			previewColumns = columns;
			previewRows = Array.from({ length: Math.min(decoded.numRows, 100) }, (_, row) =>
				vectors.map((vector) => vector?.get(row) ?? null)
			);
		} catch (e) {
			previewError = apiErrorMessage(e);
		} finally {
			if (runId === previewRun) {
				stopPreviewPoll = undefined;
				previewLoading = false;
			}
		}
	}

	function closePreview() {
		previewRun += 1;
		stopPreviewPoll?.();
		stopPreviewPoll = undefined;
		previewLoading = false;
	}

	function typeClass(type: string): string {
		const t = type.toLowerCase();
		if (t.includes('char') || t.includes('text') || t.includes('uuid') || t.includes('json'))
			return 'type-string';
		if (
			t.includes('int') ||
			t.includes('float') ||
			t.includes('double') ||
			t.includes('decimal') ||
			t.includes('numeric')
		)
			return 'type-numeric';
		if (t.includes('time') || t.includes('date')) return 'type-temporal';
		if (t.includes('bool')) return 'type-bool';
		return 'type-other';
	}
</script>

<div class="flex h-full flex-col overflow-hidden" data-testid="table-detail">
	{#if !table}
		<EmptyState
			title={m.components_tabledetail_select_a_table()}
			description={m.components_tabledetail_browse_the_catalogs_to_inspect_a()}
		/>
	{:else if loading && !detail}
		<div class="space-y-3 p-4" aria-label={m.components_tabledetail_loading_table()}>
			<Loader class="h-5 w-1/2" />
			<Loader class="h-4 w-2/3" />
			<Loader class="h-4 w-3/4" />
		</div>
	{:else if error}
		<ErrorState
			title={m.components_tabledetail_could_not_load_the_table()}
			message={error}
			onretry={() => retryTick++}
		/>
	{:else if detail}
		<div class="shrink-0 border-b border-border px-4 py-3">
			<div class="flex flex-wrap items-center gap-2">
				<span class="font-mono text-[15px] font-bold">{detail.name}</span>
				<Badge tone="neutral">{detail.kind.replace('_', ' ')}</Badge>
				{#if detail.removed_at}
					<Badge tone="warning">{m.components_tabledetail_removed_from_the_source()}</Badge>
				{/if}
			</div>
			<div class="mt-1 flex flex-wrap items-center gap-2 text-[11px] text-text-muted">
				<span class="font-mono">{[table.catalogName, ...table.namespace].join('.')}</span>
				<span aria-hidden="true">·</span>
				<span>
					{#if detail.freshness.metadata_synced_at}
						{m.components_tabledetail_synced()}
						<RelativeTime at={detail.freshness.metadata_synced_at} />
					{:else}
						{m.components_tabledetail_never_synced()}
					{/if}
				</span>
			</div>

			<div class="mt-3 flex flex-wrap items-center gap-2">
				{#if hasBindings}
					<label class="flex items-center gap-1.5 text-[11px] text-text-muted">
						<span>{m.components_tabledetail_engine()}</span>
						<select
							aria-label={m.components_tabledetail_engine_binding()}
							class="rounded border border-border bg-bg-panel px-1.5 py-1 text-[11px]"
							value={bindingId}
							onchange={(e) => (bindingId = (e.currentTarget as HTMLSelectElement).value)}
						>
							{#each table.bindings as binding (binding.binding_id)}
								<option value={binding.binding_id}>
									{binding.engine_name} · {binding.engine_catalog_name}
								</option>
							{/each}
						</select>
					</label>
				{/if}

				<Button
					variant="secondary"
					size="sm"
					disabled={!detailCurrent || !detail.preview_sql}
					onclick={runPreview}>{m.components_tabledetail_preview_2()}</Button
				>
				<Button
					variant="secondary"
					size="sm"
					disabled={!detailCurrent || !detail.qualified_name}
					onclick={insertName}>{m.components_tabledetail_insert_name()}</Button
				>
				{#if biAvailable && detailCurrent && !detail.unsupported}
					<Button variant="secondary" size="sm" onclick={() => openBI('tableau')}
						>{m.components_tabledetail_open_in_tableau()}</Button
					>
					<Button variant="secondary" size="sm" onclick={() => openBI('powerbi')}
						>{m.components_tabledetail_open_in_powerbi()}</Button
					>
				{/if}
				{#if detail.qualified_name}
					<span class="inline-flex items-center gap-1 text-[11px] text-text-muted">
						<code class="font-mono">{detail.qualified_name}</code>
						<CopyButton
							value={detail.qualified_name}
							label={m.components_tabledetail_qualified_name()}
						/>
					</span>
				{/if}
			</div>
			{#if detail.unsupported}
				<!-- The source lists the table but cannot read it (#977). -->
				<div
					class="mt-3 rounded border border-border bg-slate-50 px-3 py-2 text-[12px] text-text-muted dark:bg-[#1c2128]"
					role="note"
				>
					<p class="font-semibold">{m.metadata_unsupported_table()}</p>
					<p class="whitespace-pre-line">{unsupportedReason(detail.unsupported)}</p>
					<p>{m.metadata_unsupported_table_unreadable()}</p>
				</div>
			{/if}
		</div>

		<div class="flex-1 overflow-y-auto">
			<div class="border-b border-border px-4 py-3">
				<div class="mb-2 flex items-center justify-between gap-2">
					<div class="flex items-center gap-1.5">
						<p class="text-[10px] font-bold uppercase tracking-wide text-text-muted">
							{m.components_tabledetail_about()}
						</p>
						{#if detail.doc?.certified}<Badge tone="success"
								>{m.components_tabledetail_certified()}</Badge
							>{/if}
					</div>
					<Button
						size="sm"
						onclick={() => {
							docColumn = null;
							docForEdit = detail?.doc ?? null;
							docEditorOpen = true;
						}}
					>
						{m.components_tabledetail_edit()}
					</Button>
				</div>
				{#if detail.doc?.description}
					<MarkdownView source={detail.doc.description} />
				{:else if !detail.comment?.trim()}
					<p class="text-[11px] text-text-muted">{m.components_tabledetail_no_description_yet()}</p>
				{/if}
				<!-- The source's own comment is plain text, never HTML, and a Baleia
				     description neither hides nor replaces it (#1201). -->
				{#if detail.comment?.trim()}
					<div class="mt-2" data-testid="source-comment">
						<p class="text-[10px] font-semibold uppercase tracking-wide text-text-muted">
							{m.components_tabledetail_source_comment()}
						</p>
						<p class="mt-0.5 whitespace-pre-line text-[12px]">{detail.comment}</p>
					</div>
				{/if}
				{#if detail.doc?.tags?.length}
					<div class="mt-2 flex flex-wrap gap-1">
						{#each detail.doc.tags as tag (tag)}
							<Badge tone="info">{tag}</Badge>
						{/each}
					</div>
				{/if}
			</div>

			<div class="px-3 py-2">
				<div class="mb-2 flex items-center gap-2 px-1">
					<p class="text-[10px] font-bold uppercase tracking-wide text-text-muted">
						{m.components_tabledetail_columns()}
						<span class="font-normal">({detail.columns.length})</span>
					</p>
					<input
						type="text"
						placeholder={m.components_tabledetail_filter_columns()}
						aria-label={m.components_tabledetail_filter_columns_2()}
						bind:value={colSearch}
						class="ml-auto w-40 rounded border border-border bg-bg-panel px-2 py-1 text-[11px] outline-none focus:border-primary"
					/>
					<Button size="sm" onclick={() => (columnsOpen = true)}
						>{m.components_tabledetail_document_columns()}</Button
					>
				</div>

				{#if filteredColumns.length === 0}
					<EmptyState
						title={m.components_tabledetail_no_columns()}
						description={m.components_tabledetail_this_table_has_no_columns_in()}
					/>
				{:else}
					{#each filteredColumns as column (column.ordinal)}
						<div
							class="border-b border-border last:border-b-0 {focusColumn === column.name
								? 'bg-primary/10'
								: ''}"
							data-column={column.name}
						>
							<button
								class="flex w-full flex-col gap-1 px-1 py-2 text-left hover:bg-slate-50 dark:hover:bg-[#1c2128]"
								onclick={() => (expandedCol = expandedCol === column.name ? null : column.name)}
							>
								<div class="flex items-center gap-1.5">
									<span
										class="min-w-0 flex-1 overflow-hidden text-ellipsis whitespace-nowrap font-mono text-xs font-semibold"
										>{column.name}</span
									>
									{#if column.nullable === false}
										<Badge tone="neutral">{m.components_tabledetail_not_null()}</Badge>
									{/if}
									<span
										class="type-chip inline-flex shrink-0 items-center rounded border border-transparent px-1.5 py-px font-mono text-[10px] font-semibold {typeClass(
											column.display_type || column.native_type
										)}"
									>
										{column.display_type || column.native_type}
									</span>
								</div>
								{#if column.comment}
									<span class="text-[11px] text-text-muted">{column.comment}</span>
								{/if}
							</button>
							{#if expandedCol === column.name}
								<div class="px-1 pb-2">
									{#if column.doc?.description}
										<MarkdownView source={column.doc.description} />
									{:else}
										<p class="text-[11px] text-text-muted">
											{m.components_tabledetail_no_description_yet()}
										</p>
									{/if}
									<div class="mt-1 flex items-center gap-2">
										{#if column.doc?.certified}<Badge tone="success"
												>{m.components_tabledetail_certified()}</Badge
											>{/if}
										<Button
											size="sm"
											onclick={() => {
												docColumn = column.name;
												docForEdit = column.doc ?? null;
												docEditorOpen = true;
											}}
										>
											{m.components_tabledetail_edit_doc()}
										</Button>
									</div>
								</div>
							{/if}
						</div>
					{/each}
				{/if}
			</div>

			{#if Object.keys(detail.properties).length > 0}
				<div class="border-t border-border px-4 py-3">
					<p class="mb-2 text-[10px] font-bold uppercase tracking-wide text-text-muted">
						{m.components_tabledetail_properties()}
					</p>
					<dl class="grid grid-cols-[minmax(90px,auto)_1fr] gap-x-3 gap-y-1 text-[12px]">
						{#each Object.entries(detail.properties) as [key, value] (key)}
							<dt class="text-text-muted">{key}</dt>
							<dd class="break-all font-mono">{value}</dd>
						{/each}
					</dl>
				</div>
			{/if}

			{#if table}
				<div class="border-t border-border px-4 py-3">
					<LineageGraph {workspaceId} node={`table:${table.tableId}`} direction="up" />
				</div>
			{/if}
		</div>
	{/if}
</div>

{#if detail}
	<DocEditor
		bind:open={docEditorOpen}
		catalogId={detail.catalog_id}
		namespace={detail.namespace}
		table={detail.name}
		column={docColumn}
		doc={docForEdit}
		onSaved={() => (retryTick += 1)}
	/>
	<DocumentColumns
		bind:open={columnsOpen}
		catalogId={detail.catalog_id}
		namespace={detail.namespace}
		table={detail.name}
		columns={detail.columns}
		onSaved={() => (retryTick += 1)}
	/>
{/if}

<Modal
	bind:open={previewOpen}
	title={`${m.components_tabledetail_preview()} ${detail?.name ?? ''}`}
	size="lg"
	onclose={closePreview}
>
	{#if previewLoading}
		<div class="space-y-2" aria-label={m.components_tabledetail_running_preview()}>
			<Loader class="h-4 w-2/3" />
			<Loader class="h-4 w-3/4" />
			<Loader class="h-4 w-1/2" />
		</div>
	{:else if previewError}
		<ErrorState
			title={m.components_tabledetail_preview_failed()}
			message={previewError}
			onretry={runPreview}
		/>
	{:else if previewColumns.length === 0}
		<EmptyState
			title={m.components_tabledetail_no_rows()}
			description={m.components_tabledetail_the_preview_returned_no_rows()}
		/>
	{:else}
		<table class="w-full border-separate border-spacing-0 text-left text-xs">
			<thead>
				<tr>
					{#each previewColumns as column, columnIndex (columnIndex)}
						<th
							class="sticky top-0 border-b border-border bg-bg-toolbar px-3 py-2 text-[11px] font-semibold uppercase text-text-muted"
							>{column.name}</th
						>
					{/each}
				</tr>
			</thead>
			<tbody>
				{#each previewRows as row, index (index)}
					<tr class="hover:[&>td]:bg-bg-toolbar">
						{#each row as cell, cellIndex (cellIndex)}
							{@const display = formatCell(cell, previewColumns[cellIndex])}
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
	{/if}
</Modal>

{#if biOpen && table && selectedBinding && detail}
	<BIConnectionDialog
		bind:open={biOpen}
		tool={biTool}
		{workspaceId}
		workspaceName={workspaceStore.current?.name ?? ''}
		engineId={selectedBinding.engine_id}
		engineName={selectedBinding.engine_name}
		catalog={selectedBinding.engine_catalog_name}
		schema={table.namespace.join('.')}
		table={table.tableName}
	/>
{/if}

<style>
	/* The type chips read the theme tokens of app.css, so they follow dark mode (#1200). */
	.type-string {
		color: var(--color-type-string);
		background: var(--color-type-string-bg);
		border-color: var(--color-type-string-border);
	}
	.type-numeric {
		color: var(--color-type-numeric);
		background: var(--color-type-numeric-bg);
		border-color: var(--color-type-numeric-border);
	}
	.type-temporal {
		color: var(--color-type-temporal);
		background: var(--color-type-temporal-bg);
		border-color: var(--color-type-temporal-border);
	}
	.type-bool {
		color: var(--color-type-bool);
		background: var(--color-type-bool-bg);
		border-color: var(--color-type-bool-border);
	}
	.type-other {
		color: var(--color-type-other);
		background: var(--color-type-other-bg);
		border-color: var(--color-type-other-border);
	}
</style>
