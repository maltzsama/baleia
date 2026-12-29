<script lang="ts">
	import { onDestroy } from 'svelte';
	import LeftSidebar from './LeftSidebar.svelte';
	import RightSidebar from './RightSidebar.svelte';
	import QueryEditor from './QueryEditor.svelte';
	import { loadTable, type TableRef } from '#lib/metadata/client.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import type { GenerateTarget } from '#lib/workbench/sqlTemplates.js';
	import { selectRows } from '#lib/workbench/selectRows.js';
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
	// False once the workbench is left, so a request still loading does not write
	// into the editor on a later visit.
	let alive = true;
	onDestroy(() => (alive = false));

	/** The table's first 100 rows (#1331); see `selectRows` for the cases. A
	 *  view-only tab gets the query in a new tab. */
	function previewRows(target: GenerateTarget) {
		return selectRows(target, {
			workspaceId: workspaceStore.current?.id,
			scope: editor.referenceScope,
			activeTab: () => editor.activeId,
			visit: () => (alive ? `${editor.generation}:${editor.activations}` : 'left'),
			load: (tableId, bindingId) => loadTable(workspaceStore.current?.id ?? '', tableId, bindingId),
			insert: (sql, tabId, bindingId) =>
				editor.insert(sql, undefined, { tabId, bindingId, orNewTab: true }),
			template: () => editor.generateSql('select', target),
			failed: () => toasts.error(m.table_menu_rows_unavailable())
		});
	}
</script>

<div class="panel-split">
	<LeftSidebar
		bind:collapsed={leftCollapsed}
		bind:activeTab={sidebarTab}
		onSelectTable={(table) => (selectedTable = table)}
		onGenerateSql={(kind, target) => editor.generateSql(kind, target)}
		onSelectRows={(target) => void previewRows(target)}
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
