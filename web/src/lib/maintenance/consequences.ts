// What starting a maintenance operation does to a table, for the confirmation
// before a run (#1220). The operation comes from the table's own plan, so the
// dialog names what will run; when it cannot be known the dialog lists them all.
import { m } from '#lib/paraglide/messages.js';
import type { MaintenanceOperation } from './client';

const OPERATIONS: MaintenanceOperation[] = [
	'optimize',
	'optimize_manifests',
	'expire_snapshots',
	'remove_orphan_files'
];

export function operationConsequence(operation: MaintenanceOperation): string {
	switch (operation) {
		case 'optimize':
			return m.maintenance_consequence_optimize();
		case 'optimize_manifests':
			return m.maintenance_consequence_optimize_manifests();
		case 'expire_snapshots':
			return m.maintenance_consequence_expire_snapshots();
		case 'remove_orphan_files':
			return m.maintenance_consequence_remove_orphan_files();
	}
}

/** Every operation's consequence, for when the next one cannot be told in advance. */
export function possibleConsequences(): string[] {
	return [m.maintenance_consequence_unknown(), ...OPERATIONS.map(operationConsequence)];
}
