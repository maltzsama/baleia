// The context menu of a table in the metadata tree (#1331): a short list of the
// frequent actions, the SQL templates in a submenu and the sections of the table
// detail that apply to this table. Pure, so the tests can check what each kind of
// table is offered without a tree.
import { m } from '#lib/paraglide/messages.js';
import type { ContextMenuItem } from '#lib/ui/ContextMenu.svelte';
import type { DmlKind } from '#lib/workbench/sqlTemplates.js';
import type { TableTab } from './tabs.js';

export type TableMenuInput = {
	kind: 'table' | 'view' | 'materialized_view';
	/** `catalog.schema.table`, as the tree resolved it. */
	qualifiedName: string;
	tableName: string;
	/** Baleia never writes to the table's catalog. */
	catalogReadOnly: boolean;
	/** An Iceberg-family source catalog: snapshots and health apply to its tables. */
	tableHealth: boolean;
	/** Whether the table is a favorite, or why that is not known yet; null when there is no workspace to keep it in. */
	favorite: 'on' | 'off' | 'loading' | 'error' | null;
	/** An editor is there to receive SQL (the workbench). */
	editor: boolean;
	on: {
		selectRows: () => void;
		generate: (kind: DmlKind) => void;
		openTab: (tab: TableTab | null) => void;
		copy: (text: string) => void;
		toggleFavorite: () => void;
		reloadFavorites: () => void;
	};
};

const WRITE_KINDS: DmlKind[] = ['insert', 'update', 'delete'];

/** Why writes are not offered for this table, or null when they are. */
export function writeRefusal(
	input: Pick<TableMenuInput, 'kind' | 'catalogReadOnly'>
): string | null {
	if (input.catalogReadOnly) return m.table_menu_read_only();
	if (input.kind !== 'table') return m.table_menu_view_read_only();
	return null;
}

export function tableMenuItems(input: TableMenuInput): ContextMenuItem[] {
	const { on } = input;
	const refusal = writeRefusal(input);
	const items: ContextMenuItem[] = [
		{ id: 'select_rows', label: m.table_menu_select_rows(), onselect: on.selectRows }
	];

	if (input.editor) {
		items.push({
			id: 'generate',
			label: m.components_datasourcetree_generate_sql(),
			submenu: (['select', ...WRITE_KINDS] as DmlKind[]).map((kind) => {
				const write = kind !== 'select';
				return {
					id: kind,
					label: kind.toUpperCase(),
					onselect: () => on.generate(kind),
					disabled: write && refusal !== null,
					reason: write && refusal ? refusal : undefined
				};
			})
		});
	}

	const goTo: ContextMenuItem[] = [
		{ id: 'tab_queries', label: m.table_menu_history(), onselect: () => on.openTab('queries') },
		{ id: 'tab_lineage', label: m.tabledetail_tab_lineage(), onselect: () => on.openTab('lineage') }
	];
	// Health and snapshots read tables; a view has neither.
	if (input.tableHealth && input.kind === 'table') {
		goTo.push(
			{
				id: 'tab_snapshots',
				label: m.tabledetail_tab_snapshots(),
				onselect: () => on.openTab('snapshots')
			},
			{ id: 'tab_health', label: m.tabledetail_tab_health(), onselect: () => on.openTab('health') }
		);
	}
	items.push(
		{ id: 'details', label: m.table_menu_open_details(), onselect: () => on.openTab(null) },
		{ id: 'go_to', label: m.table_menu_go_to(), submenu: goTo },
		{
			id: 'copy',
			label: m.table_menu_copy(),
			submenu: [
				{
					id: 'copy_qualified',
					label: m.table_menu_copy_qualified(),
					onselect: () => on.copy(input.qualifiedName)
				},
				{
					id: 'copy_name',
					label: m.table_menu_copy_name(),
					onselect: () => on.copy(input.tableName)
				}
			]
		}
	);

	if (input.favorite !== null) {
		const separated = true;
		switch (input.favorite) {
			case 'loading':
				items.push({
					id: 'favorite',
					label: m.favorites_add(),
					disabled: true,
					reason: m.favorites_loading(),
					separated
				});
				break;
			case 'error':
				// The read failed: the entry retries it instead of guessing a state.
				items.push({
					id: 'favorite',
					label: m.favorites_retry(),
					onselect: on.reloadFavorites,
					separated
				});
				break;
			default:
				items.push({
					id: 'favorite',
					label: input.favorite === 'on' ? m.favorites_remove() : m.favorites_add(),
					onselect: on.toggleFavorite,
					separated
				});
		}
	}
	return items;
}
