<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { apiErrorMessage } from '#lib/api/client.js';
	import { describeError } from '#lib/errors/catalog.js';
	import { m } from '#lib/paraglide/messages.js';
	import { editor, MAX_TAB_NAME } from '#lib/stores/editor.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import { formatBytes } from '#lib/util/size.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import {
		listTableSnapshots,
		loadSnapshotQuery,
		TableReadError,
		type TableSnapshot
	} from './client';

	// The Iceberg snapshots of the table (#1215), read as the signed-in user: the
	// engine decides whether the table may be read. Opening one makes an editable
	// time-travel query in the workbench; it is never run from here.
	let {
		workspaceId,
		tableId,
		tableName,
		bindingId,
		current: bindingReady = true
	}: {
		workspaceId: string;
		tableId: string;
		tableName: string;
		bindingId: string;
		/** False while the table's detail is still loading for the chosen binding. */
		current?: boolean;
	} = $props();

	type Page = { key: string; rows: TableSnapshot[]; next: string | null };

	const key = $derived(`${tableId}/${bindingId}`);
	let page = $state.raw<Page | null>(null);
	let loading = $state(false);
	let error = $state('');
	let unsupported = $state(false);
	let denied = $state(false);
	let moreError = $state('');
	let loadingMore = $state(false);
	let opening = $state('');
	let openFailure = $state<{ id: string; title: string; message: string } | null>(null);
	let tick = $state(0);
	const latest = createLatest();
	// Bumped whenever the list reloads (another table or binding, a refresh): an
	// open still in flight for the old one must not add a tab or touch the state.
	let openGeneration = 0;

	// Rows of another table or binding are never shown, whatever is still loaded.
	const shown = $derived(page && page.key === key ? page : null);

	$effect(() => {
		const ws = workspaceId;
		const table = tableId;
		const binding = bindingId;
		const forKey = key;
		const ready = bindingReady;
		void tick;
		const check = latest.begin();
		openGeneration++;
		page = null;
		error = '';
		unsupported = false;
		denied = false;
		moreError = '';
		loadingMore = false;
		opening = '';
		openFailure = null;
		if (!ready) {
			loading = true;
			return () => latest.cancel();
		}
		loading = true;
		listTableSnapshots(ws, table, binding)
			.then((result) => {
				if (check()) page = { key: forKey, ...result };
			})
			.catch((e) => {
				if (!check()) return;
				if (e instanceof TableReadError && e.code === 'not_supported') unsupported = true;
				else if (e instanceof TableReadError && e.code === 'permission_denied') denied = true;
				else
					error =
						e instanceof TableReadError ? apiErrorMessage(e) : m.tabledetail_snapshots_failed();
			})
			.finally(() => {
				if (check()) loading = false;
			});
		return () => latest.cancel();
	});

	async function loadMore() {
		const base = shown;
		if (!base?.next || loadingMore) return;
		const check = latest.begin();
		loadingMore = true;
		moreError = '';
		try {
			const result = await listTableSnapshots(workspaceId, tableId, bindingId, base.next);
			if (check())
				page = { key: base.key, rows: [...base.rows, ...result.rows], next: result.next };
		} catch {
			if (check()) moreError = m.tabledetail_snapshots_more_failed();
		} finally {
			if (check()) loadingMore = false;
		}
	}

	async function open(snapshot: TableSnapshot) {
		if (opening) return;
		const generation = openGeneration;
		opening = snapshot.snapshot_id;
		openFailure = null;
		try {
			const query = await loadSnapshotQuery(workspaceId, tableId, snapshot.snapshot_id, bindingId);
			if (generation !== openGeneration) return;
			editor.addTab({
				name: m
					.tabledetail_snapshots_tab_name({ table: tableName, id: snapshot.snapshot_id })
					.slice(0, MAX_TAB_NAME),
				sql: query.sql,
				bindingId: query.bindingId
			});
			void goto(resolve('sql'));
		} catch (e) {
			if (generation !== openGeneration) return;
			const code = e instanceof TableReadError ? e.code : '';
			const described = describeError({ code: code || 'internal' });
			openFailure = {
				id: snapshot.snapshot_id,
				title:
					code === 'snapshot_expired' ? described.title : m.tabledetail_snapshots_open_failed(),
				message:
					code === 'snapshot_expired' || code === 'not_supported'
						? described.explanation
						: e instanceof TableReadError
							? apiErrorMessage(e)
							: m.tabledetail_snapshots_open_failed()
			};
		} finally {
			if (generation === openGeneration) opening = '';
		}
	}

	/** The summary entries the API allows, in reading order, with their labels. */
	function summaryParts(snapshot: TableSnapshot): { label: string; value: string }[] {
		const s = snapshot.summary;
		const count = (v: string) => Number(v).toLocaleString();
		const parts: { label: string; value: string }[] = [];
		if (s['added-data-files'] != null)
			parts.push({ label: m.tabledetail_snapshots_added(), value: count(s['added-data-files']) });
		if (s['deleted-data-files'] != null)
			parts.push({
				label: m.tabledetail_snapshots_removed(),
				value: count(s['deleted-data-files'])
			});
		if (s['total-data-files'] != null)
			parts.push({ label: m.tabledetail_snapshots_files(), value: count(s['total-data-files']) });
		if (s['total-files-size'] != null)
			parts.push({
				label: m.tabledetail_snapshots_size(),
				value: formatBytes(Number(s['total-files-size']))
			});
		if (s['changed-partition-count'] != null)
			parts.push({
				label: m.tabledetail_snapshots_partitions(),
				value: count(s['changed-partition-count'])
			});
		return parts;
	}
</script>

<div class="flex flex-col gap-3 px-4 py-3">
	{#if loading && !shown}
		<div class="space-y-2" role="status" aria-label={m.tabledetail_snapshots_loading()}>
			<Skeleton class="h-5 w-1/3" />
			<Skeleton class="h-4 w-2/3" />
			<Skeleton class="h-4 w-1/2" />
		</div>
	{:else if unsupported}
		<EmptyState
			title={m.tabledetail_snapshots_unsupported_title()}
			description={m.tabledetail_snapshots_unsupported_description()}
		/>
	{:else if denied}
		<EmptyState
			title={m.tabledetail_snapshots_denied_title()}
			description={m.tabledetail_snapshots_denied_description()}
		/>
	{:else if error}
		<ErrorState title={m.tabledetail_snapshots_failed()} message={error} onretry={() => tick++} />
	{:else if shown && shown.rows.length === 0}
		<EmptyState
			title={m.tabledetail_snapshots_empty_title()}
			description={m.tabledetail_snapshots_empty_description()}
		/>
	{:else if shown}
		<div class="flex items-center justify-between gap-2">
			<p class="text-[12px] text-text-muted">{m.tabledetail_snapshots_intro()}</p>
			<Button size="sm" variant="secondary" onclick={() => tick++}>
				{m.tabledetail_snapshots_refresh()}
			</Button>
		</div>
		<ul class="flex flex-col divide-y divide-border rounded-md border border-border">
			{#each shown.rows as snapshot (snapshot.snapshot_id)}
				<li class="flex flex-col gap-1.5 px-3 py-2">
					<div class="flex flex-wrap items-center gap-x-2 gap-y-1">
						<span class="font-mono text-[12px] font-semibold">{snapshot.snapshot_id}</span>
						<CopyButton value={snapshot.snapshot_id} label={m.tabledetail_snapshots_copy_label()} />
						{#if snapshot.current}
							<Badge tone="success">{m.tabledetail_snapshots_current()}</Badge>
						{/if}
						{#if snapshot.operation}<Badge>{snapshot.operation}</Badge>{/if}
						{#each snapshot.refs as ref (`${ref.type}/${ref.name}`)}
							<Badge tone="info">
								{ref.type === 'tag'
									? m.tabledetail_snapshots_tag({ name: ref.name })
									: m.tabledetail_snapshots_branch({ name: ref.name })}
							</Badge>
						{/each}
						<span class="ml-auto text-[11px] text-text-muted">
							<RelativeTime at={snapshot.committed_at} />
						</span>
					</div>
					{#if summaryParts(snapshot).length > 0}
						<dl class="flex flex-wrap gap-x-4 gap-y-0.5 text-[11px] text-text-muted">
							{#each summaryParts(snapshot) as part (part.label)}
								<div class="flex gap-1">
									<dt>{part.label}</dt>
									<dd class="font-medium text-text-main">{part.value}</dd>
								</div>
							{/each}
						</dl>
					{/if}
					<div class="flex flex-wrap items-center gap-2">
						<Button
							size="sm"
							variant="secondary"
							loading={opening === snapshot.snapshot_id}
							disabled={opening !== '' && opening !== snapshot.snapshot_id}
							onclick={() => open(snapshot)}
						>
							{m.tabledetail_snapshots_open()}
						</Button>
					</div>
					{#if openFailure?.id === snapshot.snapshot_id}
						<p class="text-[12px] text-danger" role="alert">
							<span class="font-semibold">{openFailure.title}</span>
							{openFailure.message}
						</p>
					{/if}
				</li>
			{/each}
		</ul>
		{#if moreError}<p class="text-[12px] text-danger" role="alert">{moreError}</p>{/if}
		{#if shown.next}
			<div>
				<Button size="sm" loading={loadingMore} onclick={loadMore}>
					{m.tabledetail_snapshots_load_more()}
				</Button>
			</div>
		{/if}
	{/if}
</div>
