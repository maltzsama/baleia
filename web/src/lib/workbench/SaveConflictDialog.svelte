<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import type { EditorTab } from '#lib/stores/editor.svelte.js';
	import { savedQueries } from '#lib/stores/savedQueries.svelte.js';
	import Button from '#lib/ui/Button.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import DiffView from '#lib/ui/patterns/DiffView.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import type { Conflict } from './conflict';
	import { definitionsFor } from './queryParams';

	let {
		open = $bindable(false),
		tab,
		workspaceId,
		conflict,
		onsaved,
		oncopy
	}: {
		open?: boolean;
		tab: EditorTab;
		workspaceId: string;
		conflict: Conflict;
		onsaved: (query: components['schemas']['SavedQuery']) => void;
		oncopy: () => void;
	} = $props();

	let compare = $state(false);
	let busy = $state(false);
	let error = $state('');

	async function overwrite() {
		if (!tab.savedRef) return;
		busy = true;
		error = '';
		try {
			const body: components['schemas']['UpdateSavedQueryRequest'] = {
				name: tab.name,
				slug: tab.savedRef.slug,
				space_id: tab.savedRef.space_id,
				sql: tab.sql,
				parameters: definitionsFor(tab.sql, tab.params),
				target: tab.bindingId
					? { binding_id: tab.bindingId, ...(tab.schema ? { schema: tab.schema } : {}) }
					: undefined,
				expected_version: conflict.currentVersion
			};
			if (tab.savedRef.folder_id) body.folder_id = tab.savedRef.folder_id;
			else body.move_to_root = true;
			const { data, error: err } = await client.PATCH('/workspaces/{id}/queries/{query_id}', {
				params: { path: { id: workspaceId, query_id: tab.savedRef.id } },
				body
			});
			if (err || !data) {
				error = apiErrorMessage(
					err,
					m.workbench_saveconflictdialog_could_not_overwrite_the_query()
				);
				return;
			}
			savedQueries.onSaved(data);
			open = false;
			onsaved(data);
		} finally {
			busy = false;
		}
	}
</script>

<Modal bind:open title={m.workbench_saveconflictdialog_this_query_changed_elsewhere()}>
	<div class="flex flex-col gap-3 text-[13px]">
		<p class="text-slate-600 dark:text-slate-300">
			{#if conflict.updatedBy?.name}
				<span class="font-semibold text-text-main">{conflict.updatedBy.name}</span>
			{:else}
				{m.workbench_saveconflictdialog_someone()}
			{/if}
			{m.workbench_saveconflictdialog_saved_version()}
			{conflict.currentVersion}
			{#if conflict.updatedAt}
				<RelativeTime at={conflict.updatedAt} />
			{/if}
			{m.workbench_saveconflictdialog_while_you_were_editing()}
		</p>
		<Button size="sm" onclick={() => (compare = !compare)}>
			{compare
				? m.workbench_saveconflictdialog_hide_comparison()
				: m.workbench_saveconflictdialog_compare()}
		</Button>
		{#if compare}
			<DiffView before={conflict.theirs.sql} after={tab.sql} language="sql" />
		{/if}
		{#if error}
			<p class="text-danger" role="alert">{error}</p>
		{/if}
	</div>
	{#snippet footer()}
		<div class="flex flex-wrap justify-end gap-2">
			<Button onclick={() => (open = false)} disabled={busy}>{m.common_cancel()}</Button>
			<Button
				onclick={() => {
					open = false;
					oncopy();
				}}
				disabled={busy}
			>
				{m.workbench_saveconflictdialog_save_mine_as_a_copy()}
			</Button>
			<Button variant="danger" loading={busy} disabled={busy} onclick={overwrite}>
				{m.common_overwrite()}
			</Button>
		</div>
	{/snippet}
</Modal>
