<script lang="ts">
	// One policy as a revision holds it: mode or priority, who it applies to and
	// the compiled expression that is enforced (#1263).
	import { m } from '#lib/paraglide/messages.js';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import type { DataPolicyPublished } from './api';
	import { subjectSummary, type Directory } from './directory';
	import { modeLabel, templateSummary } from './publishedLabels';

	let {
		policy,
		directory,
		dialect = null
	}: { policy: DataPolicyPublished; directory: Directory; dialect?: string | null } = $props();
</script>

<dl class="grid grid-cols-[max-content_1fr] gap-x-3 gap-y-1 text-[12px]">
	{#if policy.kind === 'row_filter' && policy.mode}
		<dt class="text-text-muted">{m.governance_mode()}</dt>
		<dd>{modeLabel(policy)}</dd>
	{:else if policy.priority !== null && policy.priority !== undefined}
		<dt class="text-text-muted">{m.governance_priority()}</dt>
		<dd>{m.governance_priority_value({ priority: String(policy.priority) })}</dd>
	{/if}
	{#if policy.kind === 'tag_mask'}
		<dt class="text-text-muted">{m.governance_tag()}</dt>
		<dd>
			{policy.tag
				? m.governance_columns_tagged({ tag: policy.tag })
				: m.governance_columns_without_tags()}
		</dd>
		<dt class="text-text-muted">{m.governance_template()}</dt>
		<dd>{templateSummary(policy)}</dd>
	{/if}
	<dt class="text-text-muted">{m.governance_subjects()}</dt>
	<dd>{policy.subjects.map((subject) => subjectSummary(subject, directory)).join(', ')}</dd>
</dl>
{#if policy.kind !== 'tag_mask'}
	<div class="mt-2">
		<CodeBlock
			code={policy.expression}
			language="sql"
			{dialect}
			label={m.governance_expression()}
			maxHeight="160px"
		/>
	</div>
{/if}
