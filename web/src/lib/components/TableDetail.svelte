<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { apiErrorMessage } from '#lib/api/client.js';
	import { can, canGlobal } from '#lib/authz/can.js';
	import { getCatalog } from '#lib/catalogs/admin.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { editor } from '#lib/stores/editor.svelte.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import { canOpenInBI } from '#lib/ui/patterns/kindIcon.js';
	import {
		invalidateTable,
		loadTable,
		type MetadataColumn,
		type MetadataTableDetail,
		type TableRef
	} from '#lib/metadata/client.js';
	import { knownColumnTags } from '#lib/metadata/column-tags.js';
	import ColumnTagsEditor from '#lib/metadata/ColumnTagsEditor.svelte';
	import { unsupportedReason } from '#lib/metadata/unsupported.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Loader from '#lib/ui/Skeleton.svelte';
	import Tabs from '#lib/ui/Tabs.svelte';
	import MarkdownView from '#lib/ui/patterns/MarkdownView.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import FavoriteButton from '#lib/favorites/FavoriteButton.svelte';
	import DocEditor from '#lib/semantic/DocEditor.svelte';
	import DocumentColumns from '#lib/semantic/DocumentColumns.svelte';
	import LineageGraph from './LineageGraph.svelte';
	import TablePreview from '#lib/table/TablePreview.svelte';
	import TableQueries from '#lib/table/TableQueries.svelte';
	import TableHealthPanel from '#lib/table/TableHealthPanel.svelte';
	import TableSnapshots from '#lib/table/TableSnapshots.svelte';
	import { resolveTab, tableTabs, type TableTab } from '#lib/table/tabs.js';
	import type { SemanticDoc } from '#lib/semantic/docs.js';
	import BIConnectionDialog from '#lib/bi/BIConnectionDialog.svelte';

	// `tab` is the section the URL names (the data explorer); without it the
	// section is kept here (the workbench inspector). A link to a column opens
	// Columns when it names no section (#1210).
	let {
		table,
		focusColumn = '',
		tab,
		ontabchange
	}: {
		table: TableRef | null;
		focusColumn?: string;
		tab?: string;
		ontabchange?: (tab: TableTab) => void;
	} = $props();

	let localTab = $state<string | null>(null);
	const activeTab = $derived(resolveTab(tab !== undefined ? tab : localTab, focusColumn));

	function selectTab(id: string) {
		localTab = id;
		ontabchange?.(id as TableTab);
	}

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
	// Column tags (#1570): the catalog's `manage_data_policies` decides who may
	// write them, and the editor edits one column at a time. The target is
	// captured when the editor opens, so a late answer never touches another
	// table's selection.
	type TagTarget = {
		workspaceId: string;
		tableId: string;
		bindingId: string;
		catalogId: string;
		schema: string;
		table: string;
		column: string;
		tags: string[];
		tagsError: string | null;
		knownTags: string[];
	};
	let tagSession = $state.raw<{
		target: TagTarget;
		onSaved: () => void;
		onReload: () => Promise<{ tags: string[]; tagsError: string | null } | null>;
	} | null>(null);
	let tagCatalog = $state<{ id: string; allowed: boolean } | null>(null);
	let tagAccessFailed = $state<string | null>(null);
	let tagAccessTick = $state(0);
	let tagEditorOpen = $state(false);
	let tagEditorSession = $state(0);
	const isAdmin = $derived(canGlobal(authStore.user, 'manage_data_policies'));
	const canEditTags = $derived(
		isAdmin || (!!detail && tagCatalog?.id === detail.catalog_id && tagCatalog.allowed)
	);
	// The settled permission state of the shown catalog, for the column view
	// (and the end-to-end spec that waits for it before asserting the control).
	const tagsAccess = $derived.by(() => {
		if (!detail) return 'pending';
		if (isAdmin) return 'allowed';
		if (tagCatalog?.id === detail.catalog_id) return tagCatalog.allowed ? 'allowed' : 'denied';
		if (tagAccessFailed === detail.catalog_id) return 'failed';
		return 'pending';
	});
	const tagsEditable = $derived(
		!!detail &&
			detail.kind === 'table' &&
			!detail.removed_at &&
			!detail.unsupported &&
			detail.namespace.length === 1
	);

	// A new table selects its first binding; picking an engine keeps the table
	// and only changes the rendering binding (types, qualified name, preview).
	$effect(() => {
		const id = table?.tableId ?? '';
		if (id === lastTableId) return;
		lastTableId = id;
		bindingId = table?.bindings[0]?.binding_id ?? '';
		colSearch = '';
		expandedCol = null;
		tagEditorOpen = false;
	});

	// Who may write tags: the owner of the catalog's connection or a global
	// admin (FD9, `manage_data_policies` on the catalog). A global admin needs no
	// read; the others read the catalog's allowed_actions once. A failed read is
	// not a denial: it can be retried.
	$effect(() => {
		const id = detail?.catalog_id;
		if (!id || activeTab !== 'columns') return;
		const user = authStore.user;
		if (!user || canGlobal(user, 'manage_data_policies')) return;
		void tagAccessTick;
		if (tagCatalog?.id === id) return;
		if (tagAccessFailed === id) return;
		let live = true;
		getCatalog(id)
			.then((catalog) => {
				if (live) tagCatalog = { id, allowed: can(catalog, 'manage_data_policies') };
			})
			.catch((e) => {
				if (!live) return;
				const status = (e as { status?: number } | null)?.status;
				if (status === 403 || status === 404) {
					// Baleia itself refused the read: this user cannot manage the catalog.
					tagCatalog = { id, allowed: false };
				} else {
					tagAccessFailed = id;
				}
			});
		return () => {
			live = false;
		};
	});

	// A new catalog starts with a fresh permission check.
	$effect(() => {
		const id = detail?.catalog_id ?? '';
		if (tagAccessFailed && tagAccessFailed !== id) tagAccessFailed = null;
	});

	function retryTagAccess() {
		tagAccessFailed = null;
		tagAccessTick += 1;
	}

	function openTagEditor(column: MetadataColumn) {
		if (!detail || !workspaceId) return;
		const target: TagTarget = {
			workspaceId,
			tableId: detail.id,
			bindingId,
			catalogId: detail.catalog_id,
			schema: detail.namespace[0] ?? '',
			table: detail.name,
			column: column.name,
			tags: [...(column.tags ?? [])],
			tagsError: column.tags_error ?? null,
			knownTags: knownColumnTags(detail.columns)
		};
		tagSession = {
			target,
			onSaved: () => tagsSaved(target),
			onReload: () => reloadColumnTags(target)
		};
		tagEditorSession += 1;
		tagEditorOpen = true;
	}

	// After a successful write the stored copy already has the new tags; drop
	// the cached detail so the next read shows them without a sync.
	function tagsSaved(target: TagTarget) {
		toasts.success(m.column_tags_saved({ column: target.column }));
		invalidateTable(target.tableId);
		if (
			workspaceId === target.workspaceId &&
			table?.tableId === target.tableId &&
			bindingId === target.bindingId
		) {
			retryTick += 1;
		}
	}

	// Re-read the table for a conflict; store the fresh detail only when the
	// panel still shows that table and binding.
	async function reloadColumnTags(
		target: TagTarget
	): Promise<{ tags: string[]; tagsError: string | null } | null> {
		invalidateTable(target.tableId);
		const result = await loadTable(
			target.workspaceId,
			target.tableId,
			target.bindingId || undefined
		);
		const column = result.columns.find((item) => item.name === target.column);
		if (
			workspaceId === target.workspaceId &&
			table?.tableId === target.tableId &&
			bindingId === target.bindingId
		) {
			loaded = { detail: result, tableId: target.tableId, bindingId: target.bindingId };
		}
		return column ? { tags: column.tags ?? [], tagsError: column.tags_error ?? null } : null;
	}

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
		// The rows exist only while Columns is the open section.
		if (activeTab !== 'columns') return;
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
				<!-- A table the source dropped is gone for favorites too (#1213). -->
				{#if !detail.removed_at}
					<FavoriteButton {workspaceId} kind="table" id={detail.id} name={detail.name} />
				{/if}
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
					disabled={!detailCurrent || !detail.qualified_name}
					onclick={insertName}
				>
					{m.components_tabledetail_insert_name()}
				</Button>
				{#if biAvailable && detailCurrent && !detail.unsupported}
					<Button variant="secondary" size="sm" onclick={() => openBI('tableau')}>
						{m.components_tabledetail_open_in_tableau()}
					</Button>
					<Button variant="secondary" size="sm" onclick={() => openBI('powerbi')}>
						{m.components_tabledetail_open_in_powerbi()}
					</Button>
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

		<div class="shrink-0 px-4">
			<Tabs
				tabs={tableTabs()}
				active={activeTab}
				onchange={selectTab}
				idPrefix="table-"
				label={m.tabledetail_tabs_label()}
				compact
				controls
			/>
		</div>

		<div
			class="flex-1 overflow-y-auto"
			role="tabpanel"
			id="table-panel-{activeTab}"
			aria-labelledby="table-tab-{activeTab}"
			tabindex="0"
		>
			{#if activeTab === 'overview'}
				<div class="border-b border-border px-4 py-3">
					<div class="mb-2 flex items-center justify-between gap-2">
						<div class="flex items-center gap-1.5">
							<p class="text-[10px] font-bold uppercase tracking-wide text-text-muted">
								{m.components_tabledetail_about()}
							</p>
							{#if detail.doc?.certified}<Badge tone="success">
									{m.components_tabledetail_certified()}
								</Badge>{/if}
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
						<p class="text-[11px] text-text-muted">
							{m.components_tabledetail_no_description_yet()}
						</p>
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

				<div class="border-b border-border px-4 py-3">
					<p class="mb-2 text-[10px] font-bold uppercase tracking-wide text-text-muted">
						{m.tabledetail_freshness()}
					</p>
					<dl class="grid grid-cols-[minmax(120px,auto)_1fr] gap-x-3 gap-y-1 text-[12px]">
						<dt class="text-text-muted">{m.tabledetail_metadata_synced()}</dt>
						<dd>
							{#if detail.freshness.metadata_synced_at}
								<RelativeTime at={detail.freshness.metadata_synced_at} />
							{:else}
								{m.components_tabledetail_never_synced()}
							{/if}
						</dd>
						<dt class="text-text-muted">{m.tabledetail_last_changed()}</dt>
						<dd>
							{#if detail.last_changed_at}
								<RelativeTime at={detail.last_changed_at} />
							{:else}
								{m.tabledetail_no_change_recorded()}
							{/if}
						</dd>
					</dl>
				</div>
				{#if Object.keys(detail.properties).length > 0}
					<div class="px-4 py-3">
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
			{:else if activeTab === 'columns'}
				<div class="px-3 py-2" data-tags-access={tagsAccess}>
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
						<Button size="sm" onclick={() => (columnsOpen = true)}>
							{m.components_tabledetail_document_columns()}
						</Button>
					</div>

					{#if detail && tagAccessFailed === detail.catalog_id}
						<div
							class="mb-2 flex items-center justify-between gap-2 rounded border border-border bg-slate-50 px-2 py-1 text-[11px] text-text-muted dark:bg-[#1c2128]"
							role="alert"
						>
							<span>{m.column_tags_access_failed()}</span>
							<Button size="sm" onclick={retryTagAccess}>{m.common_retry()}</Button>
						</div>
					{/if}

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
										>
											{column.name}
										</span>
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
									{#if column.tags?.length}
										<span class="flex flex-wrap gap-1">
											{#each column.tags as tag (tag)}
												<Badge tone="info">{tag}</Badge>
											{/each}
										</span>
									{/if}
									{#if column.tags_error}
										<span
											class="inline-flex items-center gap-1.5 text-[11px] text-amber-700 dark:text-amber-300"
										>
											<Badge tone="warning">{m.column_tags_unreadable()}</Badge>
											<span class="break-all font-mono">{column.tags_error}</span>
										</span>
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
											{#if column.doc?.certified}<Badge tone="success">
													{m.components_tabledetail_certified()}
												</Badge>{/if}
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
											{#if canEditTags && tagsEditable && column.column_id != null}
												<Button
													size="sm"
													ariaLabel={m.column_tags_edit_for({ column: column.name })}
													onclick={() => openTagEditor(column)}
												>
													{m.column_tags_edit()}
												</Button>
											{/if}
										</div>
									</div>
								{/if}
							</div>
						{/each}
					{/if}
				</div>
			{:else if activeTab === 'preview'}
				<TablePreview {workspaceId} {detail} current={detailCurrent} />
			{:else if activeTab === 'queries'}
				<TableQueries {workspaceId} tableId={detail.id} />
			{:else if activeTab === 'lineage'}
				<div class="px-4 py-3">
					<LineageGraph {workspaceId} node={`table:${detail.id}`} direction="up" />
				</div>
			{:else if activeTab === 'snapshots'}
				<TableSnapshots
					{workspaceId}
					tableId={detail.id}
					tableName={detail.name}
					bindingId={detail.binding_id ?? ''}
					current={detailCurrent}
				/>
			{:else if activeTab === 'health'}
				<TableHealthPanel
					catalogId={detail.catalog_id}
					namespace={detail.namespace}
					name={detail.name}
				/>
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
	{#if tagSession}
		{#key tagEditorSession}
			<ColumnTagsEditor
				bind:open={tagEditorOpen}
				catalogId={tagSession.target.catalogId}
				schema={tagSession.target.schema}
				table={tagSession.target.table}
				column={{
					name: tagSession.target.column,
					tags: tagSession.target.tags,
					tagsError: tagSession.target.tagsError
				}}
				knownTags={tagSession.target.knownTags}
				onSaved={tagSession.onSaved}
				onReload={tagSession.onReload}
			/>
		{/key}
	{/if}
{/if}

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
