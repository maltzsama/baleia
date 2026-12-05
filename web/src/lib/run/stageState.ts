import { m } from '#lib/paraglide/messages.js';

/** The words for the states a Trino stage reports; any other state reads as unknown. */
export function stageStateLabel(state: string): string {
	switch (state) {
		case 'PLANNED':
			return m.plan_state_planned();
		case 'SCHEDULING':
			return m.plan_state_scheduling();
		case 'RUNNING':
			return m.plan_state_running();
		case 'FLUSHING':
			return m.plan_state_flushing();
		case 'FINISHED':
			return m.plan_state_finished();
		case 'CANCELED':
			return m.plan_state_canceled();
		case 'ABORTED':
			return m.plan_state_aborted();
		case 'FAILED':
			return m.plan_state_failed();
		default:
			return m.plan_state_unknown();
	}
}
