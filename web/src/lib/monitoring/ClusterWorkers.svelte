<script lang="ts">
	// The nodes of the cluster as of its latest sample (#1336): heap, memory
	// pool and CPU of each. Only the coordinator's UI API reports them, so a
	// cluster that does not says so instead of showing an empty table.
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import Badge from '#lib/ui/Badge.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import { m } from '#lib/paraglide/messages.js';
	import { formatBytes } from '#lib/util/size.js';
	import type { ClusterWorker, ClusterWorkers } from './client';

	let {
		workers,
		loading,
		error,
		onretry
	}: {
		workers: ClusterWorkers | null;
		loading: boolean;
		error: string;
		onretry: () => void;
	} = $props();

	const percent = (v: number | null | undefined) => (v == null ? '—' : `${Math.round(v * 100)}%`);
	const bytes = (v: number | null | undefined) => (v == null ? '—' : formatBytes(v));

	function heap(w: ClusterWorker): string {
		if (w.heap_used_bytes == null || !w.heap_available_bytes) return '—';
		return `${formatBytes(w.heap_used_bytes)} / ${formatBytes(w.heap_available_bytes)}`;
	}

	function pool(w: ClusterWorker): string {
		if (w.pool_reserved_bytes == null || !w.pool_max_bytes) return '—';
		return `${formatBytes(w.pool_reserved_bytes)} / ${formatBytes(w.pool_max_bytes)}`;
	}
</script>

<section aria-labelledby="cluster-workers-title" class="mt-3">
	<h2 id="cluster-workers-title" class="mb-1 text-sm font-semibold">
		{m.monitoring_workers_table_title()}
	</h2>
	{#if loading && !workers}
		<Skeleton class="h-24 w-full" />
	{:else if error}
		<ErrorState title={m.monitoring_workers_load_failed()} message={error} {onretry} />
	{:else if !workers?.reported}
		<EmptyState
			title={m.monitoring_workers_not_reported()}
			description={m.monitoring_workers_not_reported_hint()}
		/>
	{:else}
		<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
			<table class="w-full text-left text-[11px]">
				<thead
					class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
				>
					<tr>
						<th class="px-3 py-2">{m.monitoring_worker_node()}</th>
						<th class="px-3 py-2">{m.monitoring_state()}</th>
						<th class="px-3 py-2">{m.monitoring_worker_cpu()}</th>
						<th class="px-3 py-2">{m.monitoring_worker_heap()}</th>
						<th class="px-3 py-2">{m.monitoring_worker_pool()}</th>
						<th class="px-3 py-2">{m.monitoring_worker_non_heap()}</th>
						<th class="px-3 py-2">{m.monitoring_worker_version()}</th>
					</tr>
				</thead>
				<tbody>
					{#each workers.items as worker (worker.node_id)}
						<tr class="border-b border-border last:border-0">
							<td class="px-3 py-2 font-mono">
								{worker.node_ip || worker.node_id}
								{#if worker.coordinator}
									<Badge>{m.monitoring_worker_coordinator()}</Badge>
								{/if}
							</td>
							<td class="px-3 py-2">{worker.state}</td>
							{#if worker.reported}
								<td class="px-3 py-2">{percent(worker.process_cpu_load)}</td>
								<td class="px-3 py-2">{heap(worker)}</td>
								<td class="px-3 py-2">{pool(worker)}</td>
								<td class="px-3 py-2">{bytes(worker.non_heap_used_bytes)}</td>
							{:else}
								<td class="px-3 py-2 text-text-muted" colspan="4">
									{m.monitoring_worker_unreachable()}
								</td>
							{/if}
							<td class="px-3 py-2">{worker.version || '—'}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
		{#if workers.captured_at}
			<p class="mt-1 text-[10px] text-text-muted">
				{m.monitoring_workers_as_of()}
				<RelativeTime at={workers.captured_at} live />
			</p>
		{/if}
	{/if}
</section>
