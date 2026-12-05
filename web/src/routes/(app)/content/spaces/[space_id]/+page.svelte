<script lang="ts">
	import { importActionLabel, spaceRoleLabel } from '#lib/i18n/enumLabel.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import ArrowUpRightIcon from '@lucide/svelte/icons/arrow-up-right';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import { goto } from '$app/navigation';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount, untrack } from 'svelte';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import {
		savedQueries,
		type QueryFolder,
		type SavedQuery
	} from '#lib/stores/savedQueries.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import {
		createFolder,
		deleteFolder,
		listMetrics,
		updateFolder,
		type SemanticMetric
	} from '#lib/content/client.js';
	import HistoryDrawer from '#lib/content/HistoryDrawer.svelte';
	import { contentKinds, kindEntry, type ContentKind } from '#lib/content/kinds.js';
	import { listModels, type SemanticModel } from '#lib/semantic/explore.js';
	import { exportSpace, importSpace, type ImportReport } from '#lib/content/history.js';
	import BulkQueriesDialog from '#lib/components/BulkQueriesDialog.svelte';
	import SpaceAccessDialog from '#lib/components/SpaceAccessDialog.svelte';
	import SpaceDialog from '#lib/components/SpaceDialog.svelte';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import FavoriteButton from '#lib/favorites/FavoriteButton.svelte';
	import { mayCreateRetriever, startRetrieverFromQuery } from '#lib/retrievers/start.js';
	import { plural } from '#lib/i18n/plural.js';
	import { readUrlState, useUrlState, type UrlSpec } from '#lib/util/urlState.svelte.js';
	import { sortRows } from '#lib/util/sort.js';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const spaceId = $derived(page.params.space_id ?? '');
	// The selected folder is the URL's: a link, a back/forward or a same-route
	// navigation changes the view (#1169).
	const currentFolder = $derived(page.url.searchParams.get('folder'));
	const space = $derived(savedQueries.space(spaceId));
	const folders = $derived(savedQueries.foldersIn(spaceId));
	let metrics = $state<SemanticMetric[]>([]);
	let models = $state<SemanticModel[]>([]);
	// Metrics and models load on their own (#460): a failure is shown with a
	// retry and never reads as an empty space; whatever did load stays.
	let metricsError = $state('');
	let modelsError = $state('');
	let semanticLoaded = $state(false);
	const loading = $derived(savedQueries.loading);
	const error = $derived(savedQueries.error);

	const canEdit = $derived(space ? savedQueries.canEdit(space.id) : false);
	const canManage = $derived(space ? savedQueries.canManage(space.id) : false);

	const tree = $derived.by(() => {
		const out: { folder: QueryFolder; depth: number }[] = [];
		const walk = (parent: string | null, depth: number) => {
			for (const folder of folders.filter((f) => f.parent_id === parent)) {
				out.push({ folder, depth });
				walk(folder.id, depth + 1);
			}
		};
		walk(null, 0);
		return out;
	});

	// What the list shows is in the URL (#1268): a search, how it is ordered and
	// whether it covers the open folder or the whole space.
	const SORTS = ['kind', 'name', 'updated'];
	const SCOPES = ['folder', 'space'];
	const VIEW = {
		q: { param: 'q', max: 200 },
		sort: { param: 'sort', fallback: 'kind', allowed: SORTS },
		scope: { param: 'scope', fallback: 'folder', allowed: SCOPES }
	} satisfies UrlSpec;
	const initialView = readUrlState(page.url, VIEW);
	let search = $state(initialView.q);
	let sortKey = $state(initialView.sort);
	let scope = $state(initialView.scope);
	const urlState = useUrlState(VIEW, (next) => {
		search = next.q;
		sortKey = next.sort;
		scope = next.scope;
	});

	type Row = {
		key: string;
		kind: ContentKind;
		id: string;
		name: string;
		slug: string;
		updatedAt: string | null;
		certified: boolean;
		/** The folder a query is in, shown when the list spans the space. */
		folderName: string | null;
		query?: SavedQuery;
	};
	// Models, metrics, queries: how the kinds are grouped when ordered by kind.
	const KIND_RANK: Record<string, number> = {
		semantic_model: 0,
		semantic_metric: 1,
		saved_query: 2
	};
	const spaceQueries = $derived(savedQueries.queriesIn(spaceId));
	// Metrics and models belong to the space, not to a folder: they show at the
	// root, or wherever the list spans the whole space.
	const showSemantic = $derived(scope === 'space' || !currentFolder);
	const rows = $derived.by(() => {
		const out: Row[] = [];
		if (showSemantic) {
			for (const model of models) {
				out.push({
					key: `model:${model.id}`,
					kind: 'semantic_model',
					id: model.id,
					name: model.label,
					slug: model.slug,
					updatedAt: model.updated_at ?? null,
					certified: !!model.certified,
					folderName: null
				});
			}
			for (const metric of metrics.filter((item) => item.space_id === spaceId)) {
				out.push({
					key: `metric:${metric.id}`,
					kind: 'semantic_metric',
					id: metric.id,
					name: metric.label,
					slug: metric.slug,
					updatedAt: metric.updated_at ?? null,
					certified: !!metric.certified,
					folderName: null
				});
			}
		}
		for (const query of spaceQueries) {
			if (scope !== 'space' && (query.folder_id ?? null) !== (currentFolder ?? null)) continue;
			out.push({
				key: `query:${query.id}`,
				kind: 'saved_query',
				id: query.id,
				name: query.name,
				slug: query.slug,
				updatedAt: query.updated_at ?? null,
				certified: false,
				folderName: query.folder_id
					? (folders.find((folder) => folder.id === query.folder_id)?.name ?? null)
					: null,
				query
			});
		}
		const text = search.trim().toLowerCase();
		const found = text
			? out.filter(
					(row) => row.name.toLowerCase().includes(text) || row.slug.toLowerCase().includes(text)
				)
			: out;
		return sortRows(
			found,
			{ key: sortKey, direction: sortKey === 'updated' ? 'desc' : 'asc' },
			(row, key) => {
				if (key === 'updated') return row.updatedAt ? Date.parse(row.updatedAt) : null;
				if (key === 'name') return row.name;
				return `${KIND_RANK[row.kind]}:${row.name}`;
			}
		);
	});
	const shownQueries = $derived(
		rows.filter((row) => row.query).map((row) => row.query as SavedQuery)
	);
	// Queries of this space the list does not show: another folder, or filtered out.
	const hiddenQueries = $derived(spaceQueries.length - shownQueries.length);

	// The selection belongs to the view it was made in: another folder, scope or
	// search starts empty, and "select all" is only what is shown.
	const viewKey = $derived(
		[spaceId, currentFolder ?? '', scope, search.trim().toLowerCase()].join('|')
	);
	let selection = $state.raw<{ view: string; ids: string[] }>({ view: '', ids: [] });
	const selectedQueries = $derived(
		selection.view === viewKey
			? shownQueries.filter((query) => selection.ids.includes(query.id))
			: []
	);

	// What was picked in one view is dropped when the view changes, so coming back
	// to an earlier search, folder or scope does not bring the old picks back.
	$effect(() => {
		const key = viewKey;
		untrack(() => {
			if (selection.view !== key) selection = { view: key, ids: [] };
		});
	});

	function toggleRow(id: string, on: boolean) {
		const current = selectedQueries.map((query) => query.id);
		selection = {
			view: viewKey,
			ids: on
				? [...current.filter((item) => item !== id), id]
				: current.filter((item) => item !== id)
		};
	}

	function toggleAll(on: boolean) {
		selection = { view: viewKey, ids: on ? shownQueries.map((query) => query.id) : [] };
	}

	function dropFromSelection(done: string[]) {
		selection = {
			view: viewKey,
			ids: selectedQueries.map((query) => query.id).filter((id) => !done.includes(id))
		};
	}

	let folderOpen = $state(false);
	let folderName = $state('');
	let folderSaving = $state(false);
	let folderError = $state('');

	let renameFolder = $state<QueryFolder | null>(null);
	let renameFolderOpen = $state(false);
	let renameFolderName = $state('');
	let moveFolder = $state<QueryFolder | null>(null);
	let moveFolderOpen = $state(false);
	let moveFolderTarget = $state('');
	let folderBusy = $state(false);
	// Spaces the folder can move to: another one the caller can edit.
	const moveDestinations = $derived(
		savedQueries.spaces
			.filter((item) => item.id !== spaceId && savedQueries.canEdit(item.id))
			.map((item) => ({ value: item.id, label: item.name }))
	);

	let renameQuery = $state<SavedQuery | null>(null);
	let renameQueryOpen = $state(false);
	let renameQueryName = $state('');

	// Moving and deleting several queries share one dialog (#1268); a single row
	// uses it with one item.
	let bulkOpen = $state(false);
	let bulkMode = $state<'move' | 'delete'>('move');
	let bulkItems = $state.raw<SavedQuery[]>([]);

	function openBulk(mode: 'move' | 'delete', items: SavedQuery[]) {
		bulkMode = mode;
		bulkItems = items;
		bulkOpen = true;
	}

	let accessOpen = $state(false);
	let editOpen = $state(false);
	let deleteOpen = $state(false);
	let pending = $state<{ kind: 'query' | 'folder' | 'space'; id: string; name: string } | null>(
		null
	);

	let historyOpen = $state(false);
	let historyKind = $state<'saved_query' | 'semantic_metric' | 'semantic_model'>('saved_query');
	let historyId = $state('');
	let exportBusy = $state(false);
	let importOpen = $state(false);
	let importError = $state('');
	let importName = $state('');
	let importBundle = $state<unknown>(null);
	let importReport = $state<ImportReport | null>(null);
	let importBusy = $state(false);
	let importApplying = $state(false);

	// True once the spaces of the workspace were read: before that, a space that
	// is not in the store yet is not "missing" (#1243).
	let settled = $state(false);

	async function load() {
		await workspaceStore.load();
		if (!workspaceId) return;
		await savedQueries.reload(workspaceId);
		settled = true;
		// A space that is not there has no metrics or models to read.
		if (!space) return;
		await loadSemantic();
	}

	async function loadSemantic() {
		metricsError = '';
		modelsError = '';
		const [metricRows, modelRows] = await Promise.allSettled([
			listMetrics(workspaceId),
			listModels(workspaceId, spaceId)
		]);
		if (metricRows.status === 'fulfilled') metrics = metricRows.value;
		else metricsError = errorText(metricRows.reason);
		if (modelRows.status === 'fulfilled') models = modelRows.value;
		else modelsError = errorText(modelRows.reason);
		semanticLoaded = true;
	}

	function errorText(e: unknown): string {
		return apiErrorMessage(e);
	}

	function openQuery(query: SavedQuery) {
		void goto(resolve(`sql/q/${query.id}`));
	}

	function selectFolder(id: string | null) {
		const url = new URL(page.url.href);
		if (id) url.searchParams.set('folder', id);
		else url.searchParams.delete('folder');
		if (url.href === page.url.href) return;
		// Preserve the other query parameters. The pathname is dynamic, so
		// resolve() cannot type it.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(`${url.pathname}${url.search}`, {
			replace: true,
			reset: false
		});
	}

	async function submitFolder() {
		if (!folderName.trim() || !workspaceId) return;
		folderSaving = true;
		folderError = '';
		try {
			await createFolder(workspaceId, {
				name: folderName.trim(),
				space_id: spaceId,
				parent_id: currentFolder ?? null
			});
			folderOpen = false;
			await savedQueries.reload(workspaceId);
		} catch (e) {
			folderError = apiErrorMessage(e);
		} finally {
			folderSaving = false;
		}
	}

	async function submitRenameFolder() {
		if (!renameFolder || !renameFolderName.trim() || !workspaceId) return;
		folderBusy = true;
		try {
			await updateFolder(workspaceId, renameFolder.id, { name: renameFolderName.trim() });
			renameFolder = null;
			renameFolderOpen = false;
			await savedQueries.reload(workspaceId);
		} catch (e) {
			folderError = apiErrorMessage(e);
		} finally {
			folderBusy = false;
		}
	}

	async function submitMoveFolder() {
		if (!moveFolder || !moveFolderTarget || !workspaceId) return;
		folderBusy = true;
		try {
			await updateFolder(workspaceId, moveFolder.id, {
				space_id: moveFolderTarget,
				parent_id: null
			});
			moveFolder = null;
			moveFolderOpen = false;
			await savedQueries.reload(workspaceId);
		} catch (e) {
			folderError = apiErrorMessage(e);
		} finally {
			folderBusy = false;
		}
	}

	async function submitRenameQuery() {
		if (!renameQuery || !renameQueryName.trim()) return;
		folderBusy = true;
		const res = await savedQueries.renameQuery(renameQuery, renameQueryName.trim());
		folderBusy = false;
		if (res.error) folderError = res.error;
		else {
			renameQuery = null;
			renameQueryOpen = false;
		}
	}

	async function confirmDelete() {
		const target = pending;
		if (!target || !workspaceId) return;
		if (target.kind === 'space') {
			const res = await savedQueries.deleteSpace(target.id, true);
			if (res.error) throw new Error(res.error);
			void goto(resolve('content'));
			return;
		}
		if (target.kind === 'query') {
			const query = savedQueries.list.find((item) => item.id === target.id);
			if (query) {
				const res = await savedQueries.deleteQuery(query);
				if (res.error) throw new Error(res.error);
			}
			return;
		}
		await deleteFolder(workspaceId, target.id);
		await savedQueries.reload(workspaceId);
	}

	function ask(kind: 'query' | 'folder' | 'space', id: string, name: string) {
		pending = { kind, id, name };
		deleteOpen = true;
	}

	function openHistory(kind: 'saved_query' | 'semantic_metric' | 'semantic_model', id: string) {
		historyKind = kind;
		historyId = id;
		historyOpen = true;
	}

	async function doExport() {
		if (!workspaceId || !space) return;
		exportBusy = true;
		folderError = '';
		try {
			const bundle = await exportSpace(workspaceId, spaceId);
			const blob = new Blob([JSON.stringify(bundle, null, 2)], { type: 'application/json' });
			const url = URL.createObjectURL(blob);
			const anchor = document.createElement('a');
			anchor.href = url;
			anchor.download = `${space.slug}.baleia.json`;
			anchor.click();
			URL.revokeObjectURL(url);
		} catch (e) {
			folderError = apiErrorMessage(e);
		} finally {
			exportBusy = false;
		}
	}

	function openImport() {
		importError = '';
		importReport = null;
		importBundle = null;
		importName = '';
		importOpen = true;
	}

	async function readImport(event: Event) {
		const input = event.target as HTMLInputElement;
		const file = input.files?.[0];
		if (!file) return;
		importError = '';
		importReport = null;
		importBundle = null;
		importName = file.name;
		if (file.size > 10 * 1024 * 1024) {
			importError = m.content_spaces_the_bundle_is_larger_than_10_mib();
			return;
		}
		try {
			const parsed = JSON.parse(await file.text());
			if (parsed.format !== 'baleia.bundle' || parsed.format_version !== 1) {
				importError = m.content_spaces_unsupported_bundle_format_or_version();
				return;
			}
			importBundle = parsed;
			await dryRun();
		} catch (e) {
			importError = apiErrorMessage(e);
		}
	}

	async function dryRun() {
		if (!importBundle) return;
		importBusy = true;
		importError = '';
		try {
			const { report } = await importSpace(workspaceId, spaceId, 'dry_run', importBundle);
			importReport = report ?? null;
		} catch (e) {
			importError = apiErrorMessage(e);
		} finally {
			importBusy = false;
		}
	}

	// An import can add queries, metrics and models: all of them are read again.
	// The import itself already succeeded, so a failed refresh says only that
	// what is on screen may be stale, and offers to try again.
	let refreshFailed = $state(false);

	async function refreshAfterImport() {
		refreshFailed = false;
		try {
			await savedQueries.reload(workspaceId);
			await loadSemantic();
			refreshFailed = !!(savedQueries.error || metricsError || modelsError);
		} catch {
			// A rejected request (the network) reaches the page-level alert too.
			refreshFailed = true;
		}
	}

	async function applyImport() {
		if (!importBundle || !importReport?.ok) return;
		importApplying = true;
		importError = '';
		try {
			const { report } = await importSpace(workspaceId, spaceId, 'apply', importBundle);
			importReport = report ?? null;
			if (report?.ok) {
				importOpen = false;
				await refreshAfterImport();
			}
		} catch (e) {
			importError = apiErrorMessage(e);
		} finally {
			importApplying = false;
		}
	}

	onMount(load);

	// Reload the space-scoped metrics/models when the URL space changes (#739).
	let lastSpace = $state(page.params.space_id ?? '');
	$effect(() => {
		if (spaceId === lastSpace) return;
		lastSpace = spaceId;
		if (!workspaceId || !spaceId) return;
		void loadSemantic();
	});

	// A folder removed by a delete, a move or a stale link leaves the URL
	// pointing at nothing: fall back to the space root (#1169).
	$effect(() => {
		const id = currentFolder;
		if (!id || loading || !space) return;
		if (folders.some((folder) => folder.id === id)) return;
		selectFolder(null);
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	{#if loading && !space}
		<Skeleton class="h-24 w-full" />
	{:else if error && !space}
		<ErrorState
			title={m.content_spaces_detail_could_not_load_the_space()}
			message={error}
			onretry={load}
		/>
	{:else if space}
		<div class="mb-4 flex flex-wrap items-start justify-between gap-3">
			<div>
				<p class="text-[11px] text-slate-600 dark:text-slate-300">
					{m.content_spaces_detail_content()} <span class="font-semibold">{space.name}</span>
					{#if currentFolder && folders.find((f) => f.id === currentFolder)}› {folders.find(
							(f) => f.id === currentFolder
						)?.name}{/if}
				</p>
				<h1 class="text-xl font-semibold tracking-[-0.3px]">{space.name}</h1>
				<p class="mt-1 text-[12px] text-slate-600 dark:text-slate-300">
					{space.description ?? m.content_no_description()} · {space.visibility === 'workspace'
						? m.content_everyone_in_the_workspace()
						: m.content_restricted()} · {spaceRoleLabel(space.my_role)}
				</p>
			</div>
			<div class="flex flex-wrap gap-2">
				{#if canManage}
					<Button onclick={() => (accessOpen = true)}>{m.content_spaces_detail_access()}</Button>
					<Button onclick={() => (editOpen = true)}>{m.content_spaces_detail_edit()}</Button>
				{/if}
				{#if canEdit}
					<Button variant="primary" onclick={() => (folderOpen = true)}>
						{m.content_spaces_detail_new_folder()}
					</Button>
				{/if}
				<Button loading={exportBusy} disabled={exportBusy} onclick={doExport}>
					{m.content_spaces_detail_export()}
				</Button>
				{#if canEdit}
					<Button onclick={openImport}>{m.content_spaces_detail_import()}</Button>
				{/if}
				<Button onclick={() => goto(resolve('content/trash'))}>
					{m.content_spaces_detail_trash()}
				</Button>
				{#if canManage && !space.is_default}
					<Button variant="danger" onclick={() => ask('space', space.id, space.name)}>
						{m.content_spaces_detail_delete()}
					</Button>
				{/if}
			</div>
		</div>

		{#if refreshFailed}
			<div
				class="mb-3 flex flex-wrap items-center gap-3 rounded-md border border-danger/40 bg-danger/5 px-3 py-2 text-[12px] text-danger"
				role="alert"
			>
				<span>{m.content_spaces_import_refresh_failed()}</span>
				<Button size="sm" onclick={refreshAfterImport}>{m.ui_errorstate_try_again()}</Button>
			</div>
		{/if}
		{#if error}
			<p class="mb-2 text-[11px] text-danger" role="alert">{error}</p>
		{/if}
		{#if folderError}
			<p class="mb-2 text-[11px] text-danger" role="alert">{folderError}</p>
		{/if}

		<div class="grid gap-4 lg:grid-cols-[220px_1fr]">
			<nav
				class="rounded-lg border border-border bg-bg-panel p-2 text-[11px]"
				aria-label={m.content_spaces_detail_folders()}
			>
				<button
					type="button"
					class="mb-1 block w-full rounded px-1.5 py-1 text-left {!currentFolder
						? 'bg-bg-toolbar font-semibold'
						: 'hover:bg-bg-toolbar'}"
					onclick={() => selectFolder(null)}
				>
					{m.content_spaces_detail_space_root()}
				</button>
				{#each tree as node (node.folder.id)}
					<div
						class="flex items-center gap-1 rounded px-1.5 py-1 {currentFolder === node.folder.id
							? 'bg-bg-toolbar font-semibold'
							: 'hover:bg-bg-toolbar'}"
						style="padding-left: {6 + node.depth * 12}px"
					>
						<button
							type="button"
							class="min-w-0 flex-1 truncate text-left"
							onclick={() => selectFolder(node.folder.id)}
						>
							{node.folder.name}
						</button>
						{#if canEdit}
							<button
								type="button"
								class="text-slate-500 hover:text-text-main"
								title={m.content_spaces_detail_rename_folder()}
								onclick={() => {
									renameFolder = node.folder;
									renameFolderName = node.folder.name;
									folderError = '';
									renameFolderOpen = true;
								}}
							>
								<PencilIcon class="h-3.5 w-3.5" />
							</button>
							<button
								type="button"
								class="text-slate-500 hover:text-text-main"
								title={m.content_spaces_detail_move_folder()}
								onclick={() => {
									moveFolder = node.folder;
									moveFolderTarget = moveDestinations[0]?.value ?? '';
									moveFolderOpen = true;
								}}
							>
								<ArrowUpRightIcon class="h-3.5 w-3.5" />
							</button>
							<button
								type="button"
								class="text-danger"
								title={m.content_spaces_detail_delete_folder()}
								onclick={() => ask('folder', node.folder.id, node.folder.name)}
							>
								<Trash2Icon class="h-3.5 w-3.5" />
							</button>
						{/if}
					</div>
				{/each}
			</nav>

			<section class="min-w-0">
				{#if metricsError || modelsError}
					<div class="mb-3">
						<ErrorState
							title={metricsError && modelsError
								? m.content_spaces_could_not_load_metrics_and_models()
								: metricsError
									? m.content_spaces_could_not_load_metrics()
									: m.content_spaces_could_not_load_models()}
							message={metricsError || modelsError}
							onretry={loadSemantic}
						/>
					</div>
				{/if}
				{#if semanticLoaded || rows.length > 0}
					<div class="mb-3 flex flex-wrap items-end gap-3">
						<div class="w-56">
							<Input
								label={m.content_find_label()}
								bind:value={search}
								placeholder={m.content_find_placeholder()}
								oninput={() => urlState.commit({ q: search.trim() }, { debounce: 300 })}
							/>
						</div>
						<div class="w-40">
							<Select
								label={m.content_scope_label()}
								bind:value={scope}
								onchange={() => urlState.commit({ scope })}
								options={[
									{ value: 'folder', label: m.content_scope_folder() },
									{ value: 'space', label: m.content_scope_space() }
								]}
							/>
						</div>
						<div class="w-40">
							<Select
								label={m.content_sort_by()}
								bind:value={sortKey}
								onchange={() => urlState.commit({ sort: sortKey })}
								options={[
									{ value: 'kind', label: m.content_sort_kind() },
									{ value: 'name', label: m.content_sort_name() },
									{ value: 'updated', label: m.content_sort_updated() }
								]}
							/>
						</div>
					</div>
				{/if}
				{#if canEdit && selectedQueries.length > 0}
					<div
						class="mb-3 flex flex-wrap items-center gap-2 rounded-md border border-border bg-bg-panel px-3 py-2 text-[12px]"
						role="region"
						aria-label={m.content_bulk_actions_label()}
					>
						<span class="font-semibold" role="status">
							{plural(
								selectedQueries.length,
								m.content_selected_count_one,
								m.content_selected_count_other
							)}
						</span>
						<Button size="sm" onclick={() => openBulk('move', selectedQueries)}>
							{m.common_move()}
						</Button>
						<Button size="sm" variant="danger" onclick={() => openBulk('delete', selectedQueries)}>
							{m.content_spaces_detail_delete()}
						</Button>
						<Button size="sm" onclick={() => toggleAll(false)}>
							{m.content_clear_selection()}
						</Button>
					</div>
				{/if}
				{#if !semanticLoaded && rows.length === 0}
					<Skeleton class="h-24 w-full" />
				{:else if rows.length === 0 && !metricsError && !modelsError}
					{#if search.trim()}
						<EmptyState
							title={m.content_find_no_match({ query: search.trim() })}
							description={scope === 'folder' && spaceQueries.length > 0
								? m.content_find_no_match_folder()
								: m.content_find_no_match_space()}
						/>
					{:else}
						<EmptyState
							title={m.content_spaces_detail_nothing_here()}
							description={canEdit
								? m.content_spaces_create_a_query_in_the_workbench_or_a_metri()
								: m.content_spaces_this_folder_is_empty()}
						/>
					{/if}
				{:else}
					<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
						<table class="w-full text-left text-[11px]">
							<thead
								class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
							>
								<tr>
									{#if canEdit}
										<th class="w-8 px-3 py-2">
											{#if shownQueries.length > 0}
												<input
													type="checkbox"
													class="h-3.5 w-3.5 cursor-pointer accent-primary"
													aria-label={plural(
														shownQueries.length,
														m.content_select_all_one,
														m.content_select_all_other
													)}
													checked={selectedQueries.length === shownQueries.length}
													indeterminate={selectedQueries.length > 0 &&
														selectedQueries.length < shownQueries.length}
													onchange={(event) => toggleAll(event.currentTarget.checked)}
												/>
											{/if}
										</th>
									{/if}
									<th class="px-3 py-2">{m.content_spaces_detail_kind()}</th>
									<th class="px-3 py-2">{m.content_spaces_detail_name()}</th>
									<th class="px-3 py-2">{m.content_spaces_detail_slug()}</th>
									<th class="px-3 py-2">{m.content_spaces_detail_updated()}</th>
									<th class="px-3 py-2 text-right">{m.content_spaces_detail_actions()}</th>
								</tr>
							</thead>
							<tbody>
								{#each rows as row (row.key)}
									<tr class="border-b border-border/60 last:border-b-0">
										{#if canEdit}
											<td class="px-3 py-1.5">
												{#if row.query}
													{@const query = row.query}
													<input
														type="checkbox"
														class="h-3.5 w-3.5 cursor-pointer accent-primary"
														aria-label={m.content_select_row({ name: row.name })}
														checked={selectedQueries.some((item) => item.id === query.id)}
														onchange={(event) => toggleRow(query.id, event.currentTarget.checked)}
													/>
												{/if}
											</td>
										{/if}
										<td class="px-3 py-1.5">
											<Badge tone={kindEntry(row.kind).tone}>
												{row.kind === 'semantic_metric'
													? m.content_spaces_detail_metric()
													: row.kind === 'saved_query'
														? m.content_spaces_detail_query()
														: kindEntry(row.kind).label}
											</Badge>
										</td>
										<td class="px-3 py-1.5">
											{#if row.kind === 'semantic_model'}
												<a class="font-medium hover:underline" href={resolve(`models/${row.id}`)}>
													{row.name}
												</a>
											{:else if row.kind === 'semantic_metric'}
												<a class="font-medium hover:underline" href={resolve(`metrics/${row.id}`)}>
													{row.name}
												</a>
											{:else if row.query}
												{@const query = row.query}
												<button
													type="button"
													class="font-medium hover:underline"
													onclick={() => openQuery(query)}
												>
													{row.name}
												</button>
												<FavoriteButton
													{workspaceId}
													kind="saved_query"
													id={query.id}
													name={query.name}
													class="ml-1 align-middle"
												/>
											{/if}
											{#if row.certified}<Badge tone="success">
													{m.content_spaces_detail_certified()}
												</Badge>{/if}
											{#if scope === 'space' && row.folderName}
												<span class="ml-1 text-text-muted">
													{m.content_in_folder({ folder: row.folderName })}
												</span>
											{/if}
										</td>
										<td class="px-3 py-1.5 font-mono">{row.slug}</td>
										<td class="px-3 py-1.5">
											{#if row.updatedAt}<RelativeTime at={row.updatedAt} />{:else}—{/if}
										</td>
										<td class="px-3 py-1.5 text-right">
											{#if row.kind === 'semantic_model' || row.kind === 'semantic_metric'}
												<a
													class="text-primary hover:underline"
													href={resolve(
														row.kind === 'semantic_model' ? `models/${row.id}` : `metrics/${row.id}`
													)}
												>
													{m.content_spaces_detail_open()}
												</a>
												<button
													type="button"
													class="ml-2 text-primary hover:underline"
													onclick={() =>
														openHistory(row.kind as 'semantic_metric' | 'semantic_model', row.id)}
												>
													{m.content_spaces_detail_history()}
												</button>
											{:else if row.query}
												{@const query = row.query}
												<button
													type="button"
													class="text-primary hover:underline"
													onclick={() => openHistory('saved_query', query.id)}
												>
													{m.content_spaces_detail_history()}
												</button>
												{#if mayCreateRetriever()}
													<button
														type="button"
														class="ml-2 text-primary hover:underline"
														onclick={() => void startRetrieverFromQuery(workspaceId, query)}
													>
														{m.retrievers_create_from_query()}
													</button>
												{/if}
												{#if canEdit}
													<button
														type="button"
														class="ml-2 text-primary hover:underline"
														onclick={() => {
															renameQuery = query;
															renameQueryName = query.name;
															// An error from an earlier action must not greet the dialog (#1227).
															folderError = '';
															renameQueryOpen = true;
														}}
													>
														{m.content_spaces_detail_rename()}
													</button>
													<button
														type="button"
														class="ml-2 text-primary hover:underline"
														onclick={() => openBulk('move', [query])}
													>
														{m.content_spaces_detail_move()}
													</button>
													<button
														type="button"
														class="ml-2 text-danger hover:underline"
														onclick={() => ask('query', query.id, query.name)}
													>
														{m.content_spaces_detail_delete()}
													</button>
												{/if}
											{/if}
										</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
					<p class="mt-2 text-[11px] text-text-muted">
						{#if canEdit && shownQueries.length > 0}
							{hiddenQueries > 0
								? plural(
										shownQueries.length,
										m.content_select_all_note_hidden_one,
										m.content_select_all_note_hidden_other
									)
								: plural(
										shownQueries.length,
										m.content_select_all_note_one,
										m.content_select_all_note_other
									)}
						{/if}
						{m.content_only_queries_note()}
					</p>
				{/if}
			</section>
		</div>
	{:else if settled}
		<!-- The list holds the spaces the caller can see: a deleted space and one
		     without access look the same, and both end here. -->
		<EmptyState
			title={m.content_spaces_detail_space_not_found()}
			description={m.content_spaces_detail_space_not_found_description()}
		>
			<Button onclick={() => goto(resolve('content'))}>
				{m.content_spaces_detail_back_to_content()}
			</Button>
		</EmptyState>
	{/if}
</div>

<Modal bind:open={folderOpen} title={m.content_spaces_new_folder()}>
	<div class="flex flex-col gap-3 text-[12px]">
		<Input label={m.common_name()} bind:value={folderName} />
		{#if folderError}<p class="text-danger" role="alert">{folderError}</p>{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (folderOpen = false)} disabled={folderSaving}>
				{m.common_cancel()}
			</Button>
			<Button
				variant="primary"
				loading={folderSaving}
				disabled={folderSaving}
				onclick={submitFolder}
			>
				{m.content_spaces_create()}
			</Button>
		</div>
	{/snippet}
</Modal>

<Modal
	bind:open={renameFolderOpen}
	title={m.content_spaces_rename_folder()}
	onclose={() => (renameFolder = null)}
>
	<div class="flex flex-col gap-3 text-[12px]">
		<Input label={m.common_name()} bind:value={renameFolderName} />
		{#if folderError}<p class="text-danger" role="alert">{folderError}</p>{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button
				onclick={() => {
					renameFolder = null;
					renameFolderOpen = false;
				}}
				disabled={folderBusy}
			>
				{m.common_cancel()}
			</Button>
			<Button
				variant="primary"
				loading={folderBusy}
				disabled={folderBusy}
				onclick={submitRenameFolder}
			>
				{m.common_save()}
			</Button>
		</div>
	{/snippet}
</Modal>

<Modal
	bind:open={moveFolderOpen}
	title={m.content_spaces_move_folder()}
	onclose={() => (moveFolder = null)}
>
	<div class="flex flex-col gap-3 text-[12px]">
		<p class="text-slate-600 dark:text-slate-300">
			{m.content_spaces_the_folder_and_its_subtree_move_to_the_des()}
		</p>
		{#if moveDestinations.length === 0}
			<p class="text-slate-600 dark:text-slate-300" role="status">
				{m.content_spaces_no_editable_destination()}
			</p>
		{:else}
			<Select
				label={m.content_spaces_destination_space()}
				bind:value={moveFolderTarget}
				options={moveDestinations}
			/>
		{/if}
		{#if folderError}<p class="text-danger" role="alert">{folderError}</p>{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button
				onclick={() => {
					moveFolder = null;
					moveFolderOpen = false;
				}}
				disabled={folderBusy}
			>
				{m.common_cancel()}
			</Button>
			<Button
				variant="primary"
				loading={folderBusy}
				disabled={folderBusy || !moveFolderTarget}
				onclick={submitMoveFolder}
			>
				{m.common_move()}
			</Button>
		</div>
	{/snippet}
</Modal>

<Modal
	bind:open={renameQueryOpen}
	title={m.content_spaces_rename_query()}
	onclose={() => (renameQuery = null)}
>
	<div class="flex flex-col gap-3 text-[12px]">
		<Input label={m.common_name()} bind:value={renameQueryName} />
		{#if folderError}<p class="text-danger" role="alert">{folderError}</p>{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button
				onclick={() => {
					renameQuery = null;
					renameQueryOpen = false;
				}}
				disabled={folderBusy}
			>
				{m.common_cancel()}
			</Button>
			<Button
				variant="primary"
				loading={folderBusy}
				disabled={folderBusy}
				onclick={submitRenameQuery}
			>
				{m.common_save()}
			</Button>
		</div>
	{/snippet}
</Modal>

<BulkQueriesDialog
	bind:open={bulkOpen}
	mode={bulkMode}
	queries={bulkItems}
	{spaceId}
	ondone={dropFromSelection}
/>
<SpaceAccessDialog bind:open={accessOpen} {space} />
<SpaceDialog bind:open={editOpen} {space} ondone={() => savedQueries.reload(workspaceId)} />

<HistoryDrawer
	bind:open={historyOpen}
	kind={historyKind}
	entityId={historyId}
	{workspaceId}
	canRestore={canEdit}
	onrestored={() => {
		void savedQueries.reload(workspaceId);
		void loadSemantic();
	}}
/>

<Modal bind:open={importOpen} title={m.content_spaces_import_space_bundle()}>
	<div class="flex flex-col gap-3 text-[12px]">
		<input
			type="file"
			accept=".json,application/json"
			class="block w-full text-[11px]"
			onchange={readImport}
		/>
		{#if importName}
			<p class="font-mono text-[11px]">{importName}</p>
		{/if}
		{#if importBusy}
			<p class="text-[11px] text-slate-600 dark:text-slate-300">
				{m.content_spaces_running_the_dry_run()}
			</p>
		{/if}
		{#if importError}
			<p class="text-danger" role="alert">{importError}</p>
		{/if}
		{#if importReport}
			<div class="flex flex-wrap gap-1">
				{#each ['CREATE', 'UPDATE', 'NO_CHANGES', 'ERROR'] as action (action)}
					<Badge tone={action === 'ERROR' ? 'danger' : action === 'CREATE' ? 'success' : 'neutral'}>
						{importReport.items.filter((item) => item.action === action).length}
						{importActionLabel(action)}
					</Badge>
				{/each}
			</div>
			<div class="max-h-64 overflow-y-auto rounded border border-border">
				<table class="w-full text-left text-[11px]">
					<thead class="text-[10px] uppercase text-slate-600 dark:text-slate-300">
						<tr>
							<th class="px-2 py-1">{m.common_kind()}</th>
							<th class="px-2 py-1">{m.content_spaces_title()}</th>
							<th class="px-2 py-1">{m.common_action()}</th>
							<th class="px-2 py-1">{m.content_spaces_message()}</th>
						</tr>
					</thead>
					<tbody>
						{#each importReport.items as item (item.kind + item.slug)}
							<tr class="border-t border-border/60">
								<td class="px-2 py-1">
									{contentKinds[item.kind as ContentKind]?.label ?? item.kind}
								</td>
								<td class="px-2 py-1">{item.title ?? item.slug}</td>
								<td class="px-2 py-1">
									<Badge
										tone={item.action === 'ERROR'
											? 'danger'
											: item.action === 'CREATE'
												? 'success'
												: 'neutral'}
									>
										{importActionLabel(item.action)}
									</Badge>
								</td>
								<td class="px-2 py-1">{item.message ?? (item.warnings ?? []).join(', ')}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
			<p class="text-[10px] text-slate-600 dark:text-slate-300">
				{m.content_spaces_items_in_this_space_that_are_not_in_the_fi()}
			</p>
		{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (importOpen = false)} disabled={importApplying}>
				{m.common_cancel()}
			</Button>
			<Button
				variant="primary"
				loading={importApplying}
				disabled={importApplying ||
					!importReport?.ok ||
					importReport.items.some((item) => item.action === 'ERROR')}
				onclick={applyImport}
			>
				{m.common_apply()}
			</Button>
		</div>
	{/snippet}
</Modal>

<ConfirmDialog
	bind:open={deleteOpen}
	title={pending?.kind === 'space'
		? m.components_savedquerieslist_delete_space()
		: pending?.kind === 'folder'
			? m.content_spaces_delete_folder()
			: m.content_spaces_delete_query()}
	resourceName={pending?.name ?? ''}
	confirmLabel={m.content_spaces_detail_delete()}
	consequences={[
		pending?.kind === 'space'
			? m.content_spaces_the_space_content_and_its_access_list_are()
			: pending?.kind === 'folder'
				? m.content_spaces_subfolders_are_deleted_and_their_items_mov()
				: m.content_spaces_deleted_items_can_be_restored_from_trash()
	]}
	onconfirm={confirmDelete}
/>
