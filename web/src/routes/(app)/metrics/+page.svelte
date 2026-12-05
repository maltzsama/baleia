<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { can } from '#lib/authz/can.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { watchWorkspace } from '#lib/stores/workspaceScope.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import { onEnter } from '#lib/util/onEnter.js';
	import { savedQueries } from '#lib/stores/savedQueries.svelte.js';
	import { listMetrics, type MetricDefinition, type SemanticMetric } from '#lib/metrics/client.js';
	import { describeDefinition } from '#lib/metrics/definition.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	import { page } from '$app/state';
	import { readUrlState, useUrlState, type UrlSpec } from '#lib/util/urlState.svelte.js';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const spaces = $derived(savedQueries.spaces);
	// A new metric goes into a space the caller can edit (#1230).
	const mayCreate = $derived(spaces.some((space) => can(space, 'edit_content')));

	let metrics = $state<SemanticMetric[]>([]);
	let loading = $state(true);
	let error = $state('');
	// The filters the list was read with are in the URL (#1265).
	const VIEW = {
		q: { param: 'q' },
		space: { param: 'space', max: 64 },
		certified: { param: 'certified', allowed: ['yes', 'no'] }
	} satisfies UrlSpec;
	const initial = readUrlState(page.url, VIEW);
	let q = $state(initial.q);
	let certified = $state(initial.certified as '' | 'yes' | 'no');
	let spaceId = $state(initial.space);
	const urlState = useUrlState(VIEW, (next) => {
		q = next.q;
		spaceId = next.space;
		certified = next.certified as '' | 'yes' | 'no';
		void load();
	});
	// Whether the list on screen was read with a filter: an empty one then means
	// "nothing matches", not "there are no metrics".
	let filtered = $state(false);

	const latest = createLatest();

	async function load() {
		const id = workspaceId;
		if (!id) return;
		const current = latest.begin();
		// One snapshot of the filters, used for the request and for what it means.
		const search = q.trim();
		const status = certified;
		let space = spaceId;
		loading = true;
		error = '';
		try {
			await savedQueries.reload(id);
			if (!current()) return;
			// A space the link names but this workspace does not have is no filter;
			// a failed spaces list proves nothing, so it keeps the one asked for.
			if (space && !savedQueries.error && !savedQueries.spaces.some((item) => item.id === space)) {
				if (spaceId === space) spaceId = '';
				space = '';
			}
			const hasFilter = !!(search || space || status);
			urlState.commit({ q: search, space, certified: status });
			const next = await listMetrics(id, {
				q: search || undefined,
				space_id: space || undefined,
				certified: status === '' ? undefined : status === 'yes'
			});
			if (current()) {
				metrics = next;
				filtered = hasFilter;
			}
		} catch (e) {
			if (current()) error = apiErrorMessage(e);
		} finally {
			if (current()) loading = false;
		}
	}

	function clearFilters() {
		q = '';
		spaceId = '';
		certified = '';
		void load();
	}

	function definition(metric: SemanticMetric): MetricDefinition {
		return metric.definition as unknown as MetricDefinition;
	}

	function openMetric(metric: SemanticMetric) {
		void goto(resolve(`metrics/${metric.id}`));
	}

	onMount(() => workspaceStore.load());

	// A space of the previous workspace is no filter of this one (#1226).
	watchWorkspace((id, previous) => {
		latest.cancel();
		metrics = [];
		error = '';
		if (previous !== null && previous !== id) spaceId = '';
		if (id) void load();
		else loading = true;
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4 flex flex-wrap items-end justify-between gap-3">
		<div>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.common_metrics()}</h1>
			<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
				{m.metrics_named_aggregations_over_one_table_rendered()}
			</p>
		</div>
		{#if mayCreate}
			<Button variant="primary" onclick={() => goto(resolve('metrics/new'))}>
				{m.common_new_metric()}
			</Button>
		{/if}
	</div>

	<div
		class="mb-3 grid gap-2 rounded-lg border border-border bg-bg-panel p-3 sm:grid-cols-2 lg:grid-cols-4"
	>
		<Input
			label={m.common_search()}
			bind:value={q}
			placeholder={m.common_orders()}
			onkeydown={onEnter(load)}
		/>
		<Select
			label={m.common_space()}
			bind:value={spaceId}
			options={[
				{
					value: '',
					get label() {
						return m.metrics_all();
					}
				},
				...spaces.map((space) => ({ value: space.id, label: space.name }))
			]}
		/>
		<Select
			label={m.common_certified()}
			bind:value={certified}
			options={[
				{ value: '', label: m.monitoring_any() },
				{ value: 'yes', label: m.data_docs_certified_only() },
				{ value: 'no', label: m.metrics_not_certified() }
			]}
		/>
		<div class="flex items-end">
			<Button onclick={load}>{m.common_apply()}</Button>
		</div>
	</div>

	{#if loading}
		<div class="flex flex-col gap-2" role="status" aria-label={m.metrics_loading_metrics()}>
			{#each [0, 1, 2] as item (item)}
				<Skeleton class="h-12 w-full" />
			{/each}
		</div>
	{:else if error}
		<ErrorState title={m.metrics_could_not_load_metrics()} message={error} onretry={load} />
	{:else if metrics.length === 0 && filtered}
		<EmptyState
			title={m.metrics_no_matching_metrics()}
			description={m.common_nothing_matches_filters()}
		>
			<Button size="sm" variant="secondary" onclick={clearFilters}>
				{m.common_clear_filters()}
			</Button>
		</EmptyState>
	{:else if metrics.length === 0}
		<EmptyState
			title={m.metrics_no_metrics()}
			description={m.metrics_create_a_metric_from_a_table()}
		/>
	{:else}
		<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
			<table class="w-full text-left text-[11px]">
				<thead
					class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
				>
					<tr>
						<th class="px-3 py-2">{m.metrics_metric()}</th>
						<th class="px-3 py-2">{m.metrics_definition()}</th>
						<th class="px-3 py-2">{m.metrics_space()}</th>
						<th class="px-3 py-2">{m.metrics_owner()}</th>
						<th class="px-3 py-2">{m.metrics_updated()}</th>
					</tr>
				</thead>
				<tbody>
					{#each metrics as metric (metric.id)}
						<tr class="border-b border-border/60 last:border-b-0 hover:bg-bg-toolbar">
							<td class="px-3 py-2">
								<button
									type="button"
									class="text-left font-medium hover:underline"
									onclick={() => openMetric(metric)}
								>
									{metric.label}
								</button>
								{#if metric.certified}<Badge tone="success">{m.metrics_certified()}</Badge>{/if}
								<div class="font-mono text-[10px] text-slate-600 dark:text-slate-300">
									{metric.slug}
								</div>
							</td>
							<td class="max-w-[420px] px-3 py-2 text-slate-600 dark:text-slate-300">
								{describeDefinition(definition(metric), {
									catalog: metric.catalog_id,
									namespace: metric.namespace,
									table: metric.table
								})}
							</td>
							<td class="px-3 py-2">
								{spaces.find((space) => space.id === metric.space_id)?.name ?? '—'}
							</td>
							<td class="px-3 py-2 font-mono text-[10px]">{metric.owner_user_id ?? '—'}</td>
							<td class="px-3 py-2"><RelativeTime at={metric.updated_at} /></td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</div>
