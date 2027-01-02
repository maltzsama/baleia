// Words for a policy as a revision holds it (#1263).
import { m } from '#lib/paraglide/messages.js';
import type { DataPolicyPublished } from './api';

export const kindLabel = (policy: DataPolicyPublished) =>
	policy.kind === 'row_filter'
		? m.governance_kind_row_filter()
		: policy.kind === 'tag_mask'
			? m.governance_kind_tag_mask()
			: m.governance_kind_column_mask();

/** Where a mask by tag applies, or the table of a row filter or column mask. */
function targetLabel(policy: DataPolicyPublished): string {
	if (policy.kind !== 'tag_mask') return `${policy.schema}.${policy.table}`;
	return policy.tag
		? m.governance_columns_tagged({ tag: policy.tag })
		: m.governance_columns_without_tags();
}

/** "Row filter eu on sales.orders", "Mask by tag mask-pii on columns tagged pii". */
export function policyTitle(policy: DataPolicyPublished): string {
	return m.governance_change_policy_label({
		kind: kindLabel(policy),
		name: policy.name,
		table: targetLabel(policy)
	});
}

export const modeLabel = (policy: DataPolicyPublished) =>
	policy.mode === 'restrictive' ? m.governance_mode_restrictive() : m.governance_mode_permissive();

/** The template a mask by tag generates its expression from, with its options. */
export function templateSummary(policy: DataPolicyPublished): string {
	const label =
		policy.template === 'null_value'
			? m.governance_template_null()
			: policy.template === 'constant'
				? m.governance_template_constant()
				: policy.template === 'partial'
					? m.governance_template_partial()
					: policy.template === 'sha256'
						? m.governance_template_sha256()
						: policy.template === 'custom'
							? m.governance_template_custom()
							: '';
	if (policy.template === 'constant' && policy.constant_value != null) {
		return `${label} ('${policy.constant_value}')`;
	}
	if (policy.template === 'partial') {
		const side =
			policy.keep_from === 'start' ? m.governance_keep_first() : m.governance_keep_last();
		return `${label} (${policy.keep_characters ?? ''} ${side})`;
	}
	return label;
}
