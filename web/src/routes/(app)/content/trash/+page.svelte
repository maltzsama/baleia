<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { restorableKinds, restorableKindsText } from '#lib/content/kinds.js';
	import { onMount } from 'svelte';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import HistoryDrawer from '#lib/content/HistoryDrawer.svelte';
	import { listTrash, restoreVersion, type TrashItem } from '#lib/content/history.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	let items = $state<TrashItem[]>([]);
	let loading = $state(true);
	let error = $state('');
	let kind = $state<'' | 'saved_query' | 'semantic_metric' | 'semantic_model'>('');
	let busy = $state('');
	let actionError = $state('');

	let historyOpen = $state(false);
	let historyKind = $state<'saved_query' | 'semantic_metric' | 'semantic_model'>('saved_query');
	let historyId = $state('');

	async function load() {
		if (!workspaceId) return;
		loading = true;
		error = '';
		try {
			items = await listTrash(workspaceId, kind || undefined);
		} catch (e) {
			error = apiErrorMessage(e);
		} finally {
			loading = false;
		}
	}

	async function restore(item: TrashItem) {
		busy = item.entity_id;
		actionError = '';
		try {
			await restoreVersion(workspaceId, item.entity_type, item.entity_id, item.restore_version);
			items = items.filter((row) => row.entity_id !== item.entity_id);
		} catch (e) {
			actionError = apiErrorMessage(e);
		} finally {
			busy = '';
		}
	}

	function openHistory(item: TrashItem) {
		historyKind = item.entity_type;
		historyId = item.entity_id;
		historyOpen = true;
	}

	onMount(async () => {
		await workspaceStore.load();
		await load();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4 flex flex-wrap items-end justify-between gap-3">
		<div>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.content_trash_trash()}</h1>
			<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
				{m.content_trash_deleted_kinds_can_be_restored({ kinds: restorableKindsText() })}
			</p>
		</div>
		<div class="w-44">
			<Select
				label={m.common_kind()}
				bind:value={kind}
				options={[
					{ value: '', label: m.content_trash_all_kinds() },
					...restorableKinds.map((entry) => ({ value: entry.kind, label: entry.plural() }))
				]}
				onchange={() => load()}
			/>
		</div>
	</div>

	{#if actionError}
		<p class="mb-3 text-[11px] text-danger" role="alert">{actionError}</p>
	{/if}

	{#if loading}
		<Skeleton class="h-32 w-full" />
	{:else if error}
		<ErrorState title={m.content_trash_could_not_load_the_trash()} message={error} onretry={load} />
	{:else if items.length === 0}
		<EmptyState
			title={m.content_trash_trash_is_empty()}
			description={m.content_trash_deleted_kinds_appear_here({ kinds: restorableKindsText() })}
		/>
	{:else}
		<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
			<table class="w-full text-left text-[11px]">
				<thead
					class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
				>
					<tr>
						<th class="px-3 py-2">{m.content_trash_kind()}</th>
						<th class="px-3 py-2">{m.content_trash_name()}</th>
						<th class="px-3 py-2">{m.content_trash_space()}</th>
						<th class="px-3 py-2">{m.content_trash_deleted()}</th>
						<th class="px-3 py-2 text-right">{m.content_trash_actions()}</th>
					</tr>
				</thead>
				<tbody>
					{#each items as item (item.entity_type + item.entity_id)}
						<tr class="border-b border-border/60 last:border-b-0">
							<td class="px-3 py-1.5">
								<Badge tone="neutral">
									{item.entity_type === 'saved_query'
										? m.content_trash_query()
										: item.entity_type === 'semantic_model'
											? m.content_trash_model()
											: m.content_trash_metric()}
								</Badge>
							</td>
							<td class="px-3 py-1.5">{item.name ?? item.slug}</td>
							<td class="px-3 py-1.5">{item.space?.name ?? '—'}</td>
							<td class="px-3 py-1.5"><RelativeTime at={item.deleted_at} /></td>
							<td class="px-3 py-1.5 text-right">
								<button
									type="button"
									class="text-primary hover:underline"
									onclick={() => openHistory(item)}
								>
									{m.content_trash_history()}
								</button>
								<Button
									size="sm"
									class="ml-2"
									loading={busy === item.entity_id}
									disabled={busy === item.entity_id}
									onclick={() => restore(item)}
								>
									{m.content_trash_restore()}
								</Button>
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</div>

<HistoryDrawer
	bind:open={historyOpen}
	kind={historyKind}
	entityId={historyId}
	{workspaceId}
	onrestored={load}
/>
