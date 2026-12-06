// "Select first 100 rows" from a table's menu (#1331). The query is the one the
// server renders for the tab's binding, so it carries that engine's own limit
// syntax. Kept apart from the component so the choices below are testable.
import type { GenerateTarget } from './sqlTemplates';

export type SelectRowsDeps = {
	workspaceId: string | undefined;
	/** What the active tab targets; null without one. */
	scope: { catalogId: string; bindingId: string } | null;
	/** The tab that is active now. */
	activeTab: () => string;
	/** Names this visit to this tab: it changes when the active tab does (even
	 *  if it comes back), when the tabs are replaced and when the workbench is left. */
	visit: () => string;
	load: (tableId: string, bindingId: string) => Promise<{ preview_sql?: string | null }>;
	/** Puts SQL in the named tab; a view-only tab gets a new one. */
	insert: (sql: string, tabId: string, bindingId: string) => void;
	/** The SELECT template, for when there is no query for the tab's engine. */
	template: () => void;
	failed: () => void;
};

export async function selectRows(target: GenerateTarget, deps: SelectRowsDeps): Promise<void> {
	const { scope } = deps;
	// Without a binding of the table's catalog on the tab's engine, a rendered
	// query could name another engine's dialect: use the template instead.
	if (!deps.workspaceId || !scope?.bindingId || scope.catalogId !== target.catalogId) {
		return deps.template();
	}
	const tabId = deps.activeTab();
	const visit = deps.visit();
	try {
		const detail = await deps.load(target.tableId, scope.bindingId);
		// The person left the tab while the table loaded, even to come back: the
		// query is not written.
		if (deps.activeTab() !== tabId || deps.visit() !== visit) return;
		if (detail.preview_sql) deps.insert(detail.preview_sql, tabId, scope.bindingId);
		else deps.template();
	} catch {
		deps.failed();
	}
}
