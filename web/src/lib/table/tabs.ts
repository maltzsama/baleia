// The sections of the table detail (#1210). The selected one lives in the URL
// (`?tab=`) in the data explorer and in the component elsewhere.
import { m } from '#lib/paraglide/messages.js';

export const TABLE_TABS = [
	'overview',
	'columns',
	'preview',
	'queries',
	'lineage',
	'snapshots',
	'health'
] as const;
export type TableTab = (typeof TABLE_TABS)[number];

export function isTableTab(value: string | null | undefined): value is TableTab {
	return !!value && (TABLE_TABS as readonly string[]).includes(value);
}

/**
 * The tab a link opens: the one it names; else Columns when it points at a
 * column (links from before the tabs); else Overview.
 */
export function resolveTab(requested: string | null | undefined, focusColumn = ''): TableTab {
	if (isTableTab(requested)) return requested;
	return focusColumn ? 'columns' : 'overview';
}

export function tableTabs(): { id: TableTab; label: string }[] {
	return [
		{ id: 'overview', label: m.tabledetail_tab_overview() },
		{ id: 'columns', label: m.tabledetail_tab_columns() },
		{ id: 'preview', label: m.tabledetail_tab_preview() },
		{ id: 'queries', label: m.tabledetail_tab_queries() },
		{ id: 'lineage', label: m.tabledetail_tab_lineage() },
		{ id: 'snapshots', label: m.tabledetail_tab_snapshots() },
		{ id: 'health', label: m.tabledetail_tab_health() }
	];
}
