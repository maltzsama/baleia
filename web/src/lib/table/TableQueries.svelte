<script lang="ts">
	import { resolve } from '$app/paths';
	import { apiErrorMessage } from '#lib/api/client.js';
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import { createLatest } from '#lib/util/latest.js';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import Duration from '#lib/ui/patterns/Duration.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';
	import { listTableQueries, TableReadError, type Execution } from './client';

	// The recent runs that used the table (#1210), from the table references
	// each statement was parsed into, never a text match. It loads when the tab
	// opens, and only the answer for the table shown may fill it.
	let { workspaceId, tableId }: { workspaceId: string; tableId: string } = $props();

	type Page = { tableId: string; rows: Execution[]; next: string | null };

	let page = $state.raw<Page | null>(null);
	let loading = $state(false);
	let error = $state('');
	let moreError = $state('');
	let loadingMore = $state(false);
	let tick = $state(0);
	const latest = createLatest();

	// Rows of another table are never shown, whatever is still loaded.
	const shown = $derived(page && page.tableId === tableId ? page : null);

	$effect(() => {
		const ws = workspaceId;
		const id = tableId;
		void tick;
		const current = latest.begin();
		loading = true;
		error = '';
		moreError = '';
		page = null;
		loadingMore = false;
		listTableQueries(ws, id)
			.then((result) => {
				if (current()) page = { tableId: id, ...result };
			})
			.catch((e) => {
				if (current())
					error = e instanceof TableReadError ? apiErrorMessage(e) : m.tabledetail_queries_failed();
			})
			.finally(() => {
				if (current()) loading = false;
			});
		return () => latest.cancel();
	});

	async function loadMore() {
		const base = shown;
		if (!base?.next || loadingMore) return;
		const current = latest.begin();
		loadingMore = true;
		moreError = '';
		try {
			const result = await listTableQueries(workspaceId, base.tableId, base.next);
			if (current())
				page = { tableId: base.tableId, rows: [...base.rows, ...result.rows], next: result.next };
		} catch {
			if (current()) moreError = m.tabledetail_queries_more_failed();
		} finally {
			if (current()) loadingMore = false;
		}
	}
</script>

<div class="flex flex-col gap-3 px-4 py-3">
	<p class="text-[11px] text-text-muted">{m.tabledetail_queries_intro()}</p>

	{#if loading && !shown}
		<div class="space-y-2" role="status" aria-label={m.tabledetail_queries_loading()}>
			<Skeleton class="h-10 w-full" />
			<Skeleton class="h-10 w-full" />
			<Skeleton class="h-10 w-full" />
		</div>
	{:else if error}
		<ErrorState title={m.tabledetail_queries_failed()} message={error} onretry={() => tick++} />
	{:else if shown && shown.rows.length === 0}
		<EmptyState
			title={m.tabledetail_queries_empty_title()}
			description={m.tabledetail_queries_empty_description()}
		/>
	{:else if shown}
		<ul class="flex flex-col divide-y divide-border rounded-md border border-border">
			{#each shown.rows as run (run.id)}
				<li class="flex flex-col gap-1 px-3 py-2">
					<div class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-text-muted">
						<StatusBadge status={run.status} kind="execution" />
						{#if run.started_at}<RelativeTime at={run.started_at} />{/if}
						{#if run.user_name}<span>{m.tabledetail_queries_by({ name: run.user_name })}</span>{/if}
						{#if run.duration_ms != null}<Duration ms={run.duration_ms} />{/if}
						{#if run.rows_returned != null}
							<span>
								{plural(
									run.rows_returned,
									m.tabledetail_queries_rows_one,
									m.tabledetail_queries_rows_other
								)}
							</span>
						{/if}
						<a
							class="ml-auto text-primary hover:underline"
							href={resolve(
								`history?ws=${encodeURIComponent(workspaceId)}&execution=${encodeURIComponent(run.id)}`
							)}
						>
							{m.tabledetail_queries_open()}
						</a>
					</div>
					<CodeBlock
						code={run.sql}
						language="sql"
						label={m.tabledetail_queries_sql_label()}
						maxHeight="96px"
					/>
				</li>
			{/each}
		</ul>
		{#if moreError}<p class="text-[12px] text-danger" role="alert">{moreError}</p>{/if}
		{#if shown.next}
			<div>
				<Button size="sm" loading={loadingMore} onclick={loadMore}>
					{m.tabledetail_queries_load_more()}
				</Button>
			</div>
		{/if}
	{/if}
</div>
