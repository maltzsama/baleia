import type { components } from '#lib/api/schema.js';
import { m } from '#lib/paraglide/messages.js';

export type WithheldCatalog = components['schemas']['WithheldCatalog'];

/** Why a catalog is not on an engine, and which engine of the workspace has it. */
export function withheldText(
	withheld: WithheldCatalog,
	targets: components['schemas']['WorkspaceTarget'][]
): string {
	const others = targets
		.filter((target) => target.catalog_id === withheld.catalog_id)
		.map((target) => target.engine_name);
	const values = { catalog: withheld.catalog_name, engine: withheld.engine_name };
	return others.length
		? m.workbench_catalog_withheld_use({ ...values, others: others.join(', ') })
		: m.workbench_catalog_withheld(values);
}
