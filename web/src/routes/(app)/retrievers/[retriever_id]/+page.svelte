<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { can } from '#lib/authz/can.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import RetrieverForm from '#lib/retrievers/RetrieverForm.svelte';
	import RefreshFailure from '#lib/retrievers/RefreshFailure.svelte';
	import { describeError } from '#lib/errors/catalog.js';
	import {
		getRetriever,
		listHistory,
		refreshRetriever,
		type Retriever,
		type RetrieverHistory
	} from '#lib/retrievers/client.js';
	import { poll } from '#lib/util/poll.js';
	import { formatDuration } from '#lib/util/time.js';
	import Button from '#lib/ui/Button.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';
	import { refreshStatus } from '#lib/retrievers/refreshStatus.js';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const retrieverId = $derived(page.params.retriever_id ?? '');

	let retriever = $state<Retriever | null>(null);
	let history = $state<RetrieverHistory[]>([]);
	let loading = $state(true);
	let error = $state('');
	let refreshing = $state(false);
	// A failed refresh is said next to its button: the page and its form stay.
	let refreshError = $state('');
	// Failed runs whose reason is open (#1269); the latest one is always shown.
	let openRuns = $state<string[]>([]);
	let formHost = $state<HTMLElement>();
	const latestFailure = $derived(history[0]?.status === 'failed' ? history[0] : null);

	function editRetriever() {
		formHost?.scrollIntoView?.({ block: 'start' });
		formHost?.querySelector<HTMLElement>('input, select, [contenteditable]')?.focus();
	}

	function toggleRun(id: string) {
		openRuns = openRuns.includes(id) ? openRuns.filter((item) => item !== id) : [...openRuns, id];
	}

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

	// The refresh on screen: leaving its retriever stops the poll and ends the run,
	// so a late answer never lands on the next retriever.
	let refreshRun = 0;
	let refreshPoll: { stop: () => void } | null = null;

	function endRefresh() {
		refreshRun++;
		refreshPoll?.stop();
		refreshPoll = null;
		refreshing = false;
	}

	async function refresh() {
		if (!retriever) return;
		const id = retriever.id;
		const ws = workspaceId;
		const run = ++refreshRun;
		const owns = () => run === refreshRun && retrieverId === id;
		refreshing = true;
		refreshError = '';
		try {
			await refreshRetriever(ws, id);
			if (!owns()) return;
			const controller = poll(
				async () => {
					const rows = await listHistory(ws, id);
					if (owns()) history = rows;
					return rows;
				},
				{
					until: (rows) => (rows[0]?.status ?? 'running') !== 'running',
					intervals: [1000, 2000, 5000]
				}
			);
			refreshPoll = controller;
			await controller.done;
			if (!owns()) return;
			const fresh = await getRetriever(ws, id);
			if (owns()) retriever = fresh;
		} catch (e) {
			// Only the retriever still on screen owns the message.
			if (owns()) refreshError = apiErrorMessage(e);
		} finally {
			if (run === refreshRun) {
				refreshing = false;
				refreshPoll = null;
			}
		}
	}

	onMount(() => {
		void workspaceStore.load();
		return endRefresh;
	});

	// Reload when the URL id changes (#739): SPA navigation between two
	// retrievers of the same route reuses this component, so onMount alone
	// would keep stale data under the new URL.
	$effect(() => {
		const id = retrieverId;
		if (!workspaceId || !id) return;
		retriever = null;
		// An error or a refresh of the retriever that was on screen is not this one's.
		refreshError = '';
		endRefresh();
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
					<Button loading={refreshing} disabled={refreshing} onclick={refresh}>
						{m.retrievers_detail_refresh_now()}
					</Button>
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
				<span class="font-semibold">
					{describeError(retriever.error_code, 'retriever').title}
				</span>
				<span class="font-mono text-[11px]">{retriever.error_code}</span>
				{#if retriever.status === 'error'}
					{m.retrievers_detail_choose_a_new_destination_or_fix()}
				{/if}
			</div>
		{/if}

		{#if latestFailure}
			<div class="mb-4">
				<RefreshFailure
					run={latestFailure}
					canEdit={can(retriever, 'update')}
					canRefresh={can(retriever, 'refresh')}
					{refreshing}
					onedit={editRetriever}
					onrefresh={refresh}
				/>
			</div>
		{/if}

		<div class="grid gap-6 lg:grid-cols-[minmax(0,1fr)_380px]">
			<div bind:this={formHost} class="min-w-0">
				<RetrieverForm
					{retriever}
					readOnly={!can(retriever, 'update')}
					ondone={(saved) => {
						retriever = saved;
						void load();
					}}
				/>
			</div>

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
										{#if run.status === 'failed' && run.id !== latestFailure?.id}
											<button
												type="button"
												class="mt-0.5 block text-[10px] text-primary hover:underline"
												aria-expanded={openRuns.includes(run.id)}
												onclick={() => toggleRun(run.id)}
											>
												{openRuns.includes(run.id)
													? m.retrievers_failure_hide()
													: m.retrievers_failure_why()}
											</button>
										{/if}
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
								{#if run.id !== latestFailure?.id && openRuns.includes(run.id)}
									<tr class="border-b border-border/60 last:border-b-0">
										<td class="px-2 py-2" colspan="4">
											<RefreshFailure
												{run}
												canEdit={can(retriever, 'update')}
												canRefresh={can(retriever, 'refresh')}
												{refreshing}
												onedit={editRetriever}
												onrefresh={refresh}
											/>
										</td>
									</tr>
								{/if}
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
