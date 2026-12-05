<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { getMetric, type SemanticMetric } from '#lib/metrics/client.js';
	import MetricBuilder from '#lib/metrics/MetricBuilder.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const metricId = $derived(page.params.metric_id ?? '');
	let metric = $state<SemanticMetric | null>(null);
	let loading = $state(true);
	let error = $state('');

	async function load() {
		if (!workspaceId || !metricId) return;
		loading = true;
		error = '';
		try {
			metric = await getMetric(workspaceId, metricId);
		} catch (e) {
			error = apiErrorMessage(e);
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void workspaceStore.load();
	});

	// Reload when the URL id changes (#739): SPA navigation between two metrics
	// of the same route reuses this component, so onMount alone would keep stale
	// data under the new URL.
	$effect(() => {
		const id = metricId;
		if (!workspaceId || !id) return;
		metric = null;
		void load();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4">
		<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.metrics_edit_edit_metric()}</h1>
	</div>
	{#if loading}
		<Skeleton class="h-32 w-full" />
	{:else if error}
		<ErrorState
			title={m.metrics_detail_edit_could_not_load_the_metric()}
			message={error}
			onretry={load}
		/>
	{:else if metric}
		<MetricBuilder {metric} />
	{/if}
</div>
