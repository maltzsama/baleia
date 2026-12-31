<script lang="ts">
	// Catalogs that share a warehouse with one that has data policies (ADR
	// 0033, #1563): a warning, which refuses nothing.
	import { m } from '#lib/paraglide/messages.js';
	import type { DataPolicySharedWarehouse } from './api';

	let { pairs }: { pairs: DataPolicySharedWarehouse[] } = $props();
</script>

{#if pairs.length > 0}
	<div
		class="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-[12px] text-amber-800 dark:border-[#4d3600] dark:bg-[#241a06] dark:text-amber-300"
		role="status"
	>
		<ul>
			{#each pairs as pair (pair)}
				<li>{m.governance_shared_warehouse({ catalog: pair.catalog, other: pair.other })}</li>
			{/each}
		</ul>
		<p class="mt-1">{m.governance_shared_warehouse_settle()}</p>
	</div>
{/if}
