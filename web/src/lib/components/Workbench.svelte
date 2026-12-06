<script lang="ts">
	import LeftSidebar from './LeftSidebar.svelte';
	import RightSidebar from './RightSidebar.svelte';
	import QueryEditor from './QueryEditor.svelte';
	import { loadTable, type TableRef } from '#lib/metadata/client.js';
	import { toasts } from '#lib/ui/toast.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import type { GenerateTarget } from '#lib/workbench/sqlTemplates.js';
	import { editor } from '#lib/stores/editor.svelte.js';
	import { m } from '#lib/paraglide/messages.js';
	import { browser } from '$app/env';
	import PanelResizer from '#lib/ui/PanelResizer.svelte';
	import { loadWidth } from '#lib/ui/panelWidth.js';

	// Both sidebars can be widened on a large screen (#468).
	const LEFT = { min: 200, max: 560, initial: 260 };
	const RIGHT = { min: 280, max: 720, initial: 340 };
	let leftWidth = $state(browser ? loadWidth('workbench-left', LEFT) : LEFT.initial);
	let rightWidth = $state(browser ? loadWidth('workbench-right', RIGHT) : RIGHT.initial);

	let leftCollapsed = $state(false);
	let rightCollapsed = $state(true);
	let sidebarTab = $state<'datasources' | 'queries'>('datasources');
	let selectedTable = $state<TableRef | null>(null);

	/** The table's first 100 rows (#1331): the query the server renders for the
	 *  tab's binding (its dialect's limit), or the SELECT template without one. */
	async function selectRows(target: GenerateTarget) {
		const workspaceId = workspaceStore.current?.id;
		if (!workspaceId) return editor.generateSql('select', target);
		const scope = editor.referenceScope;
		const bindingId = scope?.catalogId === target.catalogId ? scope.bindingId : undefined;
		try {
			const detail = await loadTable(workspaceId, target.tableId, bindingId);
			if (detail.preview_sql) editor.insert(detail.preview_sql);
			else editor.generateSql('select', target);
		} catch {
			toasts.error(m.table_menu_rows_unavailable());
		}
	}
</script>

<div class="panel-split">
	<LeftSidebar
		bind:collapsed={leftCollapsed}
		bind:activeTab={sidebarTab}
		onSelectTable={(table) => (selectedTable = table)}
		onGenerateSql={(kind, target) => editor.generateSql(kind, target)}
		onSelectRows={(target) => void selectRows(target)}
		width={leftWidth}
	/>
	{#if !leftCollapsed}
		<PanelResizer
			bind:value={leftWidth}
			bounds={LEFT}
			side="left"
			storageKey="workbench-left"
			label={m.ui_panelresizer_resize_sidebar()}
		/>
	{/if}
	<div
		class="flex min-w-0 flex-1 flex-col overflow-hidden rounded-[var(--radius)] border border-border bg-bg-panel shadow-sm"
	>
		<QueryEditor
			onopentable={(table) => {
				selectedTable = table;
				rightCollapsed = false;
			}}
		/>
	</div>
	{#if !rightCollapsed}
		<PanelResizer
			bind:value={rightWidth}
			bounds={RIGHT}
			side="right"
			storageKey="workbench-right"
			label={m.ui_panelresizer_resize_inspector()}
		/>
	{/if}
	<RightSidebar bind:collapsed={rightCollapsed} bind:selectedTable width={rightWidth} />
</div>
