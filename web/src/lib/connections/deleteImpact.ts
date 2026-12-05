// What deleting a connection does, for the confirmation on the connections list
// and on a connection's own page (#1231). Both read the impact endpoint through
// this one function, so they never disagree: the API refuses to delete a
// connection that backs an engine (409), so the engine blocks the deletion and
// must be deleted first.
import { m } from '#lib/paraglide/messages.js';
import type { CatalogConnectionImpact } from './api';

export type ConnectionDeleteImpact = {
	items: string[];
	/** The deletion cannot proceed until the engine is deleted. */
	blocked: boolean;
	engine: { id: string; name: string } | null;
};

/**
 * `catalogNames` is what the list page looked up; a page that has only the
 * impact's counts passes nothing and gets the counts instead.
 */
export function connectionDeleteImpact(
	impact: CatalogConnectionImpact,
	catalogNames?: string[]
): ConnectionDeleteImpact {
	const items: string[] = [];
	// The impact endpoint is authoritative: an engine attached after the page
	// loaded is not in a cached engine list yet.
	if (impact.engine) {
		items.push(m.connections_its_engine_must_be_deleted_first({ value: impact.engine.name }));
	}
	if (catalogNames) {
		if (catalogNames.length > 0) {
			items.push(
				m.connections_catalog_s_and_their_bindings_will({
					length: catalogNames.length,
					value: catalogNames.join(', ')
				})
			);
		}
	} else {
		items.push(
			m.connections_detail_catalog_s_and_binding_s_depend({
				catalogs: impact.catalogs,
				bindings: impact.bindings
			})
		);
	}
	items.push(
		m.connections_detail_execution_s_are_running_now({
			running_executions: impact.running_executions
		})
	);
	items.push(m.connections_saved_queries_and_metrics_that_target());
	return { items, blocked: !!impact.engine, engine: impact.engine ?? null };
}
