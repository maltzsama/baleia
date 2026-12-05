// Words for a policy as a revision holds it (#1263).
import { m } from '#lib/paraglide/messages.js';
import type { DataPolicyPublished } from './api';

export const kindLabel = (policy: DataPolicyPublished) =>
	policy.kind === 'row_filter' ? m.governance_kind_row_filter() : m.governance_kind_column_mask();

/** "Row filter eu on sales.orders". */
export function policyTitle(policy: DataPolicyPublished): string {
	return m.governance_change_policy_label({
		kind: kindLabel(policy),
		name: policy.name,
		table: `${policy.schema}.${policy.table}`
	});
}

export const modeLabel = (policy: DataPolicyPublished) =>
	policy.mode === 'restrictive' ? m.governance_mode_restrictive() : m.governance_mode_permissive();
