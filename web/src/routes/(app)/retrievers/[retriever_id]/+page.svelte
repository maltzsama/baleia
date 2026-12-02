<script lang="ts">
	import { apiErrorMessage } from '$lib/api/errors';
	import { m } from '$lib/paraglide/messages';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { can } from '$lib/authz/can';
	import { workspaceStore } from '$lib/stores/workspace.svelte';
	import RetrieverForm from '$lib/retrievers/RetrieverForm.svelte';
	import {
		getRetriever,
		listHistory,
		refreshRetriever,
		type Retriever,
		type RetrieverHistory
	} from '$lib/retrievers/client';
	import { poll } from '$lib/util/poll';
	import { formatDuration } from '$lib/util/time';
	import Button from '$lib/ui/Button.svelte';
	import ErrorState from '$lib/ui/ErrorState.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import RelativeTime from '$lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '$lib/ui/patterns/StatusBadge.svelte';
	import { refreshStatus } from '$lib/retrievers/refreshStatus';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const retrieverId = $derived(page.params.retriever_id ?? '');

	let retriever = $state<Retriever | null>(null);
	let history = $state<RetrieverHistory[]>([]);
	let loading = $state(true);
	let error = $state('');
	let refreshing = $state(false);
	// A failed refresh is said next to its button: the page and its form stay.
	let refreshError = $state('');

	async function load() {
		if (!workspaceId || !retrieverId) return;
		loading = true;
		error = '';
		try {
			retriever = await getRetriever(workspaceId, retrieverId);
			history = await listHistory(workspaceId, retrieverId);
		} catch (e) {
			error = apiErrorMessage(e);
		} finally {
			loading = false;
		}
	}

	async function refresh() {
		if (!retriever) return;
		const id = retriever.id;
		refreshing = true;
		refreshError = '';
		try {
			await refreshRetriever(workspaceId, retriever.id);
			const controller = poll(
				async () => {
					const rows = await listHistory(workspaceId, retriever!.id);
					history = rows;
					return rows;
				},
				{
					until: (rows) => (rows[0]?.status ?? 'running') !== 'running',
					intervals: [1000, 2000, 5000]
				}
			);
			await controller.done;
			retriever = await getRetriever(workspaceId, retriever.id);
		} catch (e) {
			// Only the retriever still on screen owns the message.
			if (retrieverId === id) refreshError = apiErrorMessage(e);
		} finally {
			refreshing = false;
		}
	}

	onMount(() => {
		void workspaceStore.load();
	});

	// Reload when the URL id changes (#739): SPA navigation between two
	// retrievers of the same route reuses this component, so onMount alone
	// would keep stale data under the new URL.
	$effect(() => {
		const id = retrieverId;
		if (!workspaceId || !id) return;
		retriever = null;
		// An error from the retriever that was on screen is not this one's.
		refreshError = '';
		void load();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	{#if loading}
		<Skeleton class="h-48 w-full" />
	{:else if error}
		<ErrorState
			title={m.retrievers_detail_could_not_load_the_retriever()}
			message={error}
			onretry={load}
		/>
	{:else if retriever}
		<div class="mb-4 flex flex-wrap items-start justify-between gap-3">
			<div>
				<h1 class="text-xl font-semibold tracking-[-0.3px]">{retriever.name}</h1>
				<p class="mt-1 text-[12px] text-slate-600 dark:text-slate-300">
					{retriever.destination
						? `${retriever.destination.engine.name} · ${retriever.destination.catalog.name}.${retriever.dest_namespace}.${retriever.dest_table}`
						: `${retriever.dest_catalog}.${retriever.dest_namespace}.${retriever.dest_table}`}
				</p>
			</div>
			<div class="flex items-center gap-2">
				<StatusBadge kind="retriever" status={retriever.status} />
				{#if can(retriever, 'refresh')}
					<Button loading={refreshing} disabled={refreshing} onclick={refresh}
						>{m.retrievers_detail_refresh_now()}</Button
					>
				{/if}
			</div>
		</div>

		{#if refreshError}
			<p class="mb-4 text-[12px] text-danger" role="alert">{refreshError}</p>
		{/if}

		{#if retriever.error_code}
			<div
				class="mb-4 rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-[12px] text-red-800 dark:border-[#4d1111] dark:bg-[#1f0f0f] dark:text-red-300"
			>
				<span class="font-mono">{retriever.error_code}</span>
				{#if retriever.status === 'error'}
					{m.retrievers_detail_choose_a_new_destination_or_fix()}
				{/if}
			</div>
		{/if}

		<div class="grid gap-6 lg:grid-cols-[minmax(0,1fr)_380px]">
			<RetrieverForm
				{retriever}
				readOnly={!can(retriever, 'update')}
				ondone={(saved) => {
					retriever = saved;
					void load();
				}}
			/>

			<section class="min-w-0">
				<h2 class="text-[13px] font-semibold">{m.retrievers_detail_refresh_history()}</h2>
				<div class="mt-2 overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-2 py-2">{m.retrievers_detail_status()}</th>
								<th class="px-2 py-2">{m.retrievers_detail_started()}</th>
								<th class="px-2 py-2">{m.retrievers_detail_duration()}</th>
								<th class="px-2 py-2">{m.retrievers_detail_rows()}</th>
							</tr>
						</thead>
						<tbody>
							{#each history as run (run.id)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-2 py-1.5">
										<StatusBadge
											kind="retrieverRefresh"
											status={refreshStatus(run.status)}
											title={run.status}
										/>
										{#if run.error_code}
											<span class="block font-mono text-[10px] text-danger">{run.error_code}</span>
										{/if}
									</td>
									<td class="px-2 py-1.5"><RelativeTime at={run.started_at} /></td>
									<td class="px-2 py-1.5">
										{run.duration_ms != null ? formatDuration(run.duration_ms) : '—'}
									</td>
									<td class="px-2 py-1.5">{run.rows_processed ?? '—'}</td>
								</tr>
							{:else}
								<tr>
									<td class="px-2 py-3 text-slate-600 dark:text-slate-300" colspan="4">
										{m.retrievers_detail_no_refreshes_yet()}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			</section>
		</div>
	{/if}
</div>
