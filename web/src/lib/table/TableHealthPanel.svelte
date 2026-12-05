<script lang="ts">
	import { resolve } from '$app/paths';
	import { apiErrorMessage } from '#lib/api/client.js';
	import { m } from '#lib/paraglide/messages.js';
	import { createLatest } from '#lib/util/latest.js';
	import { formatBytes } from '#lib/util/size.js';
	import { operationLabel } from '#lib/maintenance/labels.js';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import { loadTableHealth, TableReadError, type TableHealth } from './client';

	// The table's health snapshot (#1210), read with the catalog's access in
	// Monitoring: someone who cannot read it is told so, not shown an empty tab.
	let { catalogId, namespace, name }: { catalogId: string; namespace: string[]; name: string } =
		$props();

	type Loaded = { key: string; health: TableHealth | null };

	const key = $derived(`${catalogId}/${namespace.join('.')}/${name}`);
	let loaded = $state.raw<Loaded | null>(null);
	let loading = $state(false);
	let error = $state('');
	let denied = $state(false);
	let tick = $state(0);
	const latest = createLatest();

	const shown = $derived(loaded && loaded.key === key ? loaded : null);

	$effect(() => {
		const id = catalogId;
		const ns = namespace;
		const table = name;
		const forKey = key;
		void tick;
		const current = latest.begin();
		loading = true;
		error = '';
		denied = false;
		loaded = null;
		loadTableHealth(id, ns, table)
			.then((health) => {
				if (current()) loaded = { key: forKey, health };
			})
			.catch((e) => {
				if (!current()) return;
				if (e instanceof TableReadError && (e.status === 403 || e.status === 404)) denied = true;
				else
					error = e instanceof TableReadError ? apiErrorMessage(e) : m.tabledetail_health_failed();
			})
			.finally(() => {
				if (current()) loading = false;
			});
		return () => latest.cancel();
	});

	const monitoringQuery = $derived(
		new URLSearchParams({
			tab: 'tables',
			catalog_id: catalogId,
			namespace: namespace.join('.')
		}).toString()
	);

	function lastMaintenance(health: TableHealth): string | null {
		return health.last_maintenance_at ?? null;
	}
</script>

<div class="flex flex-col gap-3 px-4 py-3">
	{#if loading && !shown}
		<div class="space-y-2" role="status" aria-label={m.tabledetail_health_loading()}>
			<Skeleton class="h-5 w-1/3" />
			<Skeleton class="h-4 w-2/3" />
			<Skeleton class="h-4 w-1/2" />
		</div>
	{:else if denied}
		<EmptyState
			title={m.tabledetail_health_denied_title()}
			description={m.tabledetail_health_denied_description()}
		/>
	{:else if error}
		<ErrorState title={m.tabledetail_health_failed()} message={error} onretry={() => tick++} />
	{:else if shown && !shown.health}
		<EmptyState
			title={m.tabledetail_health_empty_title()}
			description={m.tabledetail_health_empty_description()}
		/>
	{:else if shown?.health}
		{@const health = shown.health}
		<dl class="grid grid-cols-[minmax(120px,auto)_1fr] gap-x-3 gap-y-1.5 text-[12px]">
			<dt class="text-text-muted">{m.tabledetail_health_score()}</dt>
			<dd class="font-semibold">{health.health_score}</dd>
			{#if health.snapshot_count != null}
				<dt class="text-text-muted">{m.tabledetail_health_snapshots()}</dt>
				<dd>{health.snapshot_count.toLocaleString()}</dd>
			{/if}
			{#if health.file_count != null}
				<dt class="text-text-muted">{m.tabledetail_health_files()}</dt>
				<dd>{health.file_count.toLocaleString()}</dd>
			{/if}
			{#if health.small_file_count != null}
				<dt class="text-text-muted">{m.tabledetail_health_small_files()}</dt>
				<dd>{health.small_file_count.toLocaleString()}</dd>
			{/if}
			{#if health.total_size_bytes != null}
				<dt class="text-text-muted">{m.tabledetail_health_size()}</dt>
				<dd>{formatBytes(health.total_size_bytes)}</dd>
			{/if}
			<dt class="text-text-muted">{m.tabledetail_health_last_maintenance()}</dt>
			<dd>
				{#if lastMaintenance(health)}
					<RelativeTime at={lastMaintenance(health) ?? ''} />
				{:else}
					{m.tabledetail_health_never()}
				{/if}
			</dd>
			<dt class="text-text-muted">{m.tabledetail_health_due()}</dt>
			<dd>
				{health.due_operations.length > 0
					? health.due_operations.map(operationLabel).join(', ')
					: m.tabledetail_health_nothing_due()}
			</dd>
			<dt class="text-text-muted">{m.tabledetail_health_measured()}</dt>
			<dd>
				{#if health.captured_at}<RelativeTime at={health.captured_at} />{/if}
			</dd>
		</dl>
		<div>
			<a
				class="text-[12px] text-primary hover:underline"
				href={resolve(`monitoring?${monitoringQuery}`)}
			>
				{m.tabledetail_health_open_monitoring()}
			</a>
		</div>
	{/if}
</div>
