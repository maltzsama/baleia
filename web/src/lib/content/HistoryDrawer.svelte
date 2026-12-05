<script lang="ts">
	import { untrack } from 'svelte';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import DiffView from '#lib/ui/patterns/DiffView.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import {
		ContentHistoryError,
		getVersion,
		listVersions,
		restoreVersion,
		snapshotMetricJSON,
		snapshotSQL,
		type ContentVersion,
		type ContentVersionDetail
	} from '#lib/content/history.js';

	let {
		open = $bindable(false),
		kind,
		entityId,
		workspaceId,
		canRestore = false,
		onrestored
	}: {
		open?: boolean;
		kind: 'saved_query' | 'semantic_metric' | 'semantic_model';
		entityId: string;
		workspaceId: string;
		/** The server lets the user edit this item (its allowed actions); without it the drawer only reads. */
		canRestore?: boolean;
		onrestored?: () => void;
	} = $props();

	let versions = $state<ContentVersion[]>([]);
	let selected = $state<ContentVersion | null>(null);
	let detail = $state<ContentVersionDetail | null>(null);
	let previous = $state<ContentVersionDetail | null>(null);
	let loading = $state(false);
	let detailLoading = $state(false);
	let restoring = $state(false);
	let error = $state('');
	let conflict = $state(false);
	let newName = $state('');

	/**
	 * Bumped when the drawer moves to another item, and again for every version
	 * chosen. A response carries the numbers it started with and is dropped when
	 * either changed, so a late answer never lands on another item or version.
	 */
	let itemRun = 0;
	let versionRun = 0;

	function reset() {
		itemRun++;
		versionRun++;
		versions = [];
		selected = null;
		detail = null;
		previous = null;
		loading = false;
		detailLoading = false;
		restoring = false;
		error = '';
		conflict = false;
		newName = '';
	}

	// Another item, workspace or kind starts from nothing: versions, selection,
	// diff, name conflict and new name of the previous one never carry over.
	$effect(() => {
		void workspaceId;
		void kind;
		void entityId;
		const isOpen = open;
		untrack(() => {
			reset();
			if (isOpen && entityId && workspaceId) void load();
		});
	});

	async function load() {
		const run = itemRun;
		loading = true;
		error = '';
		conflict = false;
		try {
			const next = await listVersions(workspaceId, kind, entityId);
			if (run !== itemRun) return;
			versions = next;
			const first = next[0];
			if (first) await select(first);
		} catch (e) {
			if (run === itemRun) error = apiErrorMessage(e);
		} finally {
			if (run === itemRun) loading = false;
		}
	}

	async function select(version: ContentVersion) {
		const item = itemRun;
		const run = ++versionRun;
		selected = version;
		detail = null;
		previous = null;
		detailLoading = true;
		error = '';
		try {
			const current = await getVersion(workspaceId, kind, entityId, version.version);
			const before =
				version.version > 1
					? await getVersion(workspaceId, kind, entityId, version.version - 1)
					: null;
			if (item !== itemRun || run !== versionRun) return;
			detail = current;
			previous = before;
		} catch (e) {
			if (item === itemRun && run === versionRun) error = apiErrorMessage(e);
		} finally {
			if (item === itemRun && run === versionRun) detailLoading = false;
		}
	}

	// Restore acts on the chosen version only while its diff is the one on screen.
	const diffMatchesSelection = $derived(
		!!selected && !!detail && !detailLoading && detail.version === selected.version
	);

	const before = $derived(
		kind === 'saved_query'
			? snapshotSQL(previous?.snapshot)
			: snapshotMetricJSON(previous?.snapshot)
	);
	const after = $derived(
		kind === 'saved_query' ? snapshotSQL(detail?.snapshot) : snapshotMetricJSON(detail?.snapshot)
	);

	async function restore() {
		if (!selected || !canRestore || !diffMatchesSelection) return;
		const item = itemRun;
		restoring = true;
		error = '';
		try {
			await restoreVersion(workspaceId, kind, entityId, selected.version, {
				new_name: newName.trim() || undefined
			});
			if (item !== itemRun) return;
			conflict = false;
			onrestored?.();
			await load();
		} catch (e) {
			if (item !== itemRun) return;
			if (
				e instanceof ContentHistoryError &&
				(e.code === 'name_conflict' || e.code === 'slug_conflict')
			) {
				conflict = true;
			}
			error = apiErrorMessage(e);
		} finally {
			if (item === itemRun) restoring = false;
		}
	}
</script>

<Drawer size="lg" bind:open title={m.content_historydrawer_history()}>
	{#if loading}
		<Skeleton class="h-40 w-full" />
	{:else if error}
		<p class="mb-2 text-[11px] text-danger" role="alert">{error}</p>
	{/if}
	<div class="grid gap-3 sm:grid-cols-[160px_1fr]">
		<ul class="flex flex-col gap-1 text-[11px]">
			{#each versions as version (version.version)}
				<li>
					<button
						type="button"
						class="w-full rounded px-2 py-1 text-left {selected?.version === version.version
							? 'bg-bg-toolbar font-semibold'
							: 'hover:bg-bg-toolbar'}"
						onclick={() => select(version)}
					>
						<span class="block">
							{m.content_historydrawer_v()}{version.version} · {version.change_kind}
						</span>
						<span class="block text-[10px] text-slate-600 dark:text-slate-300">
							{version.author?.name ?? m.content_historydrawer_unknown()} · <RelativeTime
								at={version.created_at}
							/>
						</span>
						{#if version.restored_from != null}
							<span class="block text-[10px] text-slate-600 dark:text-slate-300">
								{m.content_historydrawer_from_v()}{version.restored_from}
							</span>
						{/if}
					</button>
				</li>
			{:else}
				<li class="text-slate-600 dark:text-slate-300">
					{m.content_historydrawer_no_versions_yet()}
				</li>
			{/each}
		</ul>
		<div class="min-w-0">
			{#if selected && detail && diffMatchesSelection}
				<div class="mb-2 flex items-center justify-between gap-2">
					<p class="text-[11px] text-slate-600 dark:text-slate-300">
						{m.content_historydrawer_v()}{selected.version}
						{m.content_historydrawer_vs_v()}{selected.version > 1
							? selected.version - 1
							: selected.version}
					</p>
					{#if canRestore}
						<Button
							size="sm"
							loading={restoring}
							disabled={restoring || !diffMatchesSelection}
							onclick={restore}
						>
							{m.content_historydrawer_restore_this_version()}
						</Button>
					{/if}
				</div>
				{#if conflict && canRestore}
					<div class="mb-2 flex items-end gap-2">
						<Input
							label={m.content_historydrawer_name_conflict_restore_as()}
							bind:value={newName}
						/>
						<Button size="sm" onclick={restore} disabled={restoring}>{m.common_retry()}</Button>
					</div>
				{/if}
				{#if kind === 'saved_query'}
					<DiffView {before} {after} language="sql" />
				{:else}
					<DiffView {before} {after} language="json" />
				{/if}
			{:else if selected && detailLoading}
				<Skeleton class="h-40 w-full" />
			{:else}
				<p class="text-[11px] text-slate-600 dark:text-slate-300">
					{m.content_historydrawer_choose_a_version()}
				</p>
			{/if}
		</div>
	</div>
	{#snippet footer()}
		<div class="flex justify-end">
			<Button onclick={() => (open = false)}>{m.common_close()}</Button>
		</div>
	{/snippet}
</Drawer>
