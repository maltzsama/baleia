<script lang="ts">
	import { untrack } from 'svelte';
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import { folderOptions, mergeResults, runBulk, type BulkResult } from '#lib/content/bulk.js';
	import { savedQueries, type SavedQuery } from '#lib/stores/savedQueries.svelte.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';

	let {
		open = $bindable(false),
		mode,
		queries,
		spaceId,
		ondone
	}: {
		open?: boolean;
		mode: 'move' | 'delete';
		queries: SavedQuery[];
		/** The space the queries are in, offered first as the destination. */
		spaceId: string;
		/** The ids that were done, for the page to drop from its selection. */
		ondone?: (ids: string[]) => void;
	} = $props();

	// What was asked, fixed when the dialog opens: the page's list changes as items move.
	let items = $state.raw<SavedQuery[]>([]);
	let phase = $state<'confirm' | 'running' | 'done'>('confirm');
	let results = $state.raw<BulkResult[]>([]);
	let progress = $state(0);
	let space = $state('');
	let folder = $state('');
	// A run the dialog no longer wants (closed meanwhile) stops between items.
	let run = 0;

	const spaces = $derived(savedQueries.spaces.filter((s) => savedQueries.canEdit(s.id)));
	const folders = $derived<{ value: string; label: string }[]>([
		{ value: '', label: m.content_spaces_detail_space_root() },
		...folderOptions(savedQueries.foldersIn(space))
	]);
	const destination = $derived.by(() => {
		const name = spaces.find((s) => s.id === space)?.name ?? '';
		const where = folders.find((f) => f.value === folder)?.label.replace(/^(— )+/, '') ?? '';
		return folder ? `${name} › ${where}` : name;
	});
	const failed = $derived(results.filter((r) => r.error !== null));
	const succeeded = $derived(results.filter((r) => r.error === null));
	const todo = $derived(items.filter((q) => !succeeded.some((r) => r.id === q.id)));

	// Leaving the page with the dialog open stops the run between items too.
	$effect(() => () => {
		run++;
	});

	$effect(() => {
		if (!open) {
			run++;
			return;
		}
		// Only opening starts it over: the page's list changing as items move does not.
		untrack(() => {
			items = queries;
			phase = 'confirm';
			results = [];
			progress = 0;
			space = spaces.some((s) => s.id === spaceId) ? spaceId : (spaces[0]?.id ?? '');
			folder = '';
		});
	});

	function step(query: SavedQuery): Promise<string | null> {
		return (
			mode === 'move'
				? savedQueries.moveQuery(query, space, folder || null)
				: savedQueries.deleteQuery(query)
		).then((res) => res.error ?? null);
	}

	async function start() {
		const mine = ++run;
		phase = 'running';
		progress = 0;
		const outcome = await runBulk(todo, step, {
			progress: (n) => {
				if (mine === run) progress = n;
			},
			current: () => mine === run
		});
		if (mine !== run) return;
		results = mergeResults(results, outcome);
		phase = 'done';
		ondone?.(results.filter((r) => r.error === null).map((r) => r.id));
	}

	const shown = $derived(items.slice(0, 5));
</script>

<Modal
	bind:open
	title={mode === 'move' ? m.content_bulk_move_title() : m.content_bulk_delete_title()}
	dirty={phase === 'running'}
	discard={{
		title: m.content_bulk_stop_title(),
		message: m.content_bulk_stop_message(),
		keep: m.content_bulk_stop_keep(),
		confirm: m.content_bulk_stop_confirm()
	}}
>
	<div class="flex flex-col gap-3 text-[12px]">
		{#if phase === 'confirm'}
			<p>
				{#if mode === 'move'}
					{plural(
						items.length,
						(v) => m.content_bulk_move_summary_one({ ...v, destination }),
						(v) => m.content_bulk_move_summary_other({ ...v, destination })
					)}
				{:else}
					{plural(
						items.length,
						m.content_bulk_delete_summary_one,
						m.content_bulk_delete_summary_other
					)}
				{/if}
			</p>
			<ul class="list-inside list-disc text-text-muted">
				{#each shown as query (query.id)}
					<li>{query.name}</li>
				{/each}
				{#if items.length > shown.length}
					<li>{m.content_bulk_and_more({ count: items.length - shown.length })}</li>
				{/if}
			</ul>
			{#if mode === 'move'}
				{#if spaces.length === 0}
					<p class="text-text-muted" role="status">{m.content_spaces_no_editable_destination()}</p>
				{:else}
					<Select
						label={m.content_spaces_destination_space()}
						bind:value={space}
						options={spaces.map((s) => ({ value: s.id, label: s.name }))}
						onchange={() => (folder = '')}
					/>
					<Select
						label={m.content_bulk_destination_folder()}
						bind:value={folder}
						options={folders}
					/>
				{/if}
				<p class="text-text-muted">{m.content_bulk_move_keeps()}</p>
			{:else}
				<p class="text-text-muted">{m.content_spaces_deleted_items_can_be_restored_from_trash()}</p>
			{/if}
			<p class="text-text-muted">{m.content_bulk_retry_safe()}</p>
		{:else if phase === 'running'}
			<p role="status">{m.content_bulk_progress({ done: progress, total: todo.length })}</p>
		{:else}
			<p role="status">
				{failed.length === 0
					? plural(succeeded.length, m.content_bulk_all_done_one, m.content_bulk_all_done_other)
					: m.content_bulk_partial({
							ok: succeeded.length,
							failed: failed.length,
							total: results.length
						})}
			</p>
			<ul
				class="flex max-h-64 flex-col gap-1 overflow-y-auto"
				aria-label={m.content_bulk_results()}
			>
				{#each results as result (result.id)}
					<li class="flex flex-wrap items-center gap-2">
						<Badge tone={result.error === null ? 'success' : 'danger'}>
							{result.error === null ? m.content_bulk_item_done() : m.content_bulk_item_failed()}
						</Badge>
						<span class="font-medium">{result.name}</span>
						{#if result.error}<span class="text-danger">{result.error}</span>{/if}
					</li>
				{/each}
			</ul>
		{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			{#if phase === 'confirm'}
				<Button onclick={() => (open = false)}>{m.common_cancel()}</Button>
				<Button
					variant={mode === 'delete' ? 'danger' : 'primary'}
					disabled={mode === 'move' && (!space || spaces.length === 0)}
					onclick={start}
				>
					{mode === 'move' ? m.common_move() : m.content_spaces_detail_delete()}
				</Button>
			{:else if phase === 'running'}
				<Button disabled loading>{m.content_bulk_running()}</Button>
			{:else}
				{#if failed.length > 0}
					<Button variant="primary" onclick={start}>
						{m.content_bulk_retry_failed({ count: failed.length })}
					</Button>
				{/if}
				<Button onclick={() => (open = false)}>{m.common_close()}</Button>
			{/if}
		</div>
	{/snippet}
</Modal>
