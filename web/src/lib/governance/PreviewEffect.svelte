<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import Badge from '#lib/ui/Badge.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import type { DataPolicyPreviewEffect } from './api';

	let {
		effect,
		dialect
	}: {
		effect: DataPolicyPreviewEffect;
		/** The enforcing engine's CodeMirror base, for the policy SQL. */
		dialect: string | null;
	} = $props();

	function name(table: { schema: string; table: string }): string {
		return `${table.schema}.${table.table}`;
	}
</script>

{#if effect.tables.length === 0}
	<p class="px-3 py-2 text-[12px] text-text-muted">{m.governance_preview_side_empty()}</p>
{:else}
	<table class="w-full text-left text-[12px]">
		<thead class="text-[10px] uppercase tracking-wide text-text-muted">
			<tr>
				<th class="px-3 py-2">{m.governance_table()}</th>
				<th class="px-3 py-2">{m.governance_filtered()}</th>
				<th class="px-3 py-2">{m.governance_masked()}</th>
			</tr>
		</thead>
		<tbody>
			{#each effect.tables as table (name(table))}
				<tr class="border-t border-border/60 align-top">
					<td class="px-3 py-2 font-mono">{name(table)}</td>
					<td class="px-3 py-2">
						{#if table.rows === 'unfiltered'}
							<span class="text-text-muted">{m.governance_all_rows()}</span>
						{:else}
							{#if table.rows === 'none'}
								<Badge tone="danger">{m.governance_no_rows()}</Badge>
								<div class="mt-1 text-text-muted">{m.governance_default_deny()}</div>
							{:else if table.filter}
								<CodeBlock
									code={table.filter}
									language="sql"
									{dialect}
									label={m.governance_filter_of({ table: name(table) })}
									maxHeight="120px"
								/>
							{/if}
							{#if table.row_policies.length > 0}
								<div class="mt-1 text-text-muted">{table.row_policies.join(', ')}</div>
							{/if}
						{/if}
					</td>
					<td class="px-3 py-2">
						{#if table.masks.length === 0}
							<span class="text-text-muted">{m.governance_no_masks()}</span>
						{:else}
							<ul class="flex flex-col gap-1">
								{#each table.masks as mask (mask.column)}
									<li>
										<span class="font-mono">{mask.column}</span>
										→
										{#if mask.conflict}
											<span role="alert" class="text-red-700 dark:text-red-300">
												{m.governance_preview_conflict({
													names: [mask.policy, ...mask.shadowed].join(', ')
												})}
											</span>
										{:else}
											<CodeBlock
												code={mask.expression}
												language="sql"
												{dialect}
												label={m.governance_mask_of({ column: mask.column, table: name(table) })}
												maxHeight="80px"
											/>
											<span class="text-text-muted">({mask.policy})</span>
											{#if mask.shadowed.length > 0}
												<div class="text-text-muted">
													{m.governance_shadowed({ names: mask.shadowed.join(', ') })}
												</div>
											{/if}
										{/if}
									</li>
								{/each}
							</ul>
						{/if}
					</td>
				</tr>
			{/each}
		</tbody>
	</table>
{/if}
