<script lang="ts">
	import { bindingModeLabel } from '#lib/i18n/enumLabel.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import InfoIcon from '@lucide/svelte/icons/info';
	import MoreHorizontalIcon from '@lucide/svelte/icons/more-horizontal';
	import Table2Icon from '@lucide/svelte/icons/table-2';
	import { resolve } from '$app/paths';
	import Button from '#lib/ui/Button.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import WorkspaceCatalogs from '#lib/workspaces/WorkspaceCatalogs.svelte';
	import { m } from '#lib/paraglide/messages.js';
	import { SvelteMap, SvelteSet, SvelteURLSearchParams } from 'svelte/reactivity';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { catalogAccessStore } from '#lib/stores/catalogAccess.svelte.js';
	import { untrack } from 'svelte';
	import {
		invalidateCatalogs,
		loadCatalogs,
		loadNamespaces,
		loadTables,
		searchMetadata,
		type MetadataCatalog,
		type MetadataFreshness,
		type MetadataSearchResult,
		type MetadataTablePage,
		type MetadataTableSummary,
		type TableRef
	} from '#lib/metadata/client.js';
	import { parseSearchFilters } from '#lib/metadata/searchFilters.js';
	import { TABLE_DRAG_TYPE } from '#lib/workbench/tableDrag.js';
	import { unsupportedReason } from '#lib/metadata/unsupported.js';
	import { searchTablesAndColumns } from '#lib/search/client.js';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import EngineBadge from '#lib/ui/patterns/EngineBadge.svelte';
	import KindIcon from '#lib/ui/patterns/KindIcon.svelte';
	import ContextMenu from '#lib/ui/ContextMenu.svelte';
	import { goto } from '$app/navigation';
	import { favorites } from '#lib/stores/favorites.svelte.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import { tableMenuItems } from '#lib/table/tableMenu.js';
	import type { TableTab } from '#lib/table/tabs.js';
	import type { DmlKind, GenerateTarget } from '#lib/workbench/sqlTemplates.js';

	let {
		onSelectTable,
		onGenerateSql,
		onSelectRows,
		search = $bindable('')
	}: {
		/** A table was picked; `tab` is the section of its detail to open, when the menu asked for one. */
		onSelectTable?: (t: TableRef | null, tab?: TableTab) => void;
		/** Inserts a SQL template for a table (#1190); absent outside the workbench. */
		onGenerateSql?: (kind: DmlKind, target: GenerateTarget) => void;
		/** Puts the table's first 100 rows query in the editor (#1331); absent outside the workbench. */
		onSelectRows?: (target: GenerateTarget) => void;
		search?: string;
	} = $props();

	let catalogsOpen = $state(false);
	const canManageCatalogs = $derived(
		!!workspaceStore.current?.allowed_actions?.includes('manage_grants')
	);
	const workspaceId = $derived(workspaceStore.current?.id ?? '');

	export function openCatalogs() {
		if (canManageCatalogs) catalogsOpen = true;
	}

	type View = 'catalog' | 'engine';
	let view = $state<View>('catalog');

	type NamespaceNode = {
		status: 'loading' | 'ready' | 'error';
		error: string;
		children: { path: string[] }[];
		tables: MetadataTableSummary[];
		nextCursor: string | null;
		tablesLoading: boolean;
		tablesError: string;
		freshness: MetadataFreshness | null;
	};

	function emptyNode(): NamespaceNode {
		return {
			status: 'loading',
			error: '',
			children: [],
			tables: [],
			nextCursor: null,
			tablesLoading: false,
			tablesError: '',
			freshness: null
		};
	}

	let catalogs = $state<MetadataCatalog[]>([]);
	let loading = $state(true);
	let loadError = $state('');
	let rootsRequest = 0;

	// Every loaded node keyed by rendered ref + namespace path. The ref is the
	// catalog id in "by catalog" and `<engine>:<catalog>` in "by engine", so the
	// same catalog under two engines expands independently.
	let nodes = $state<Record<string, NamespaceNode>>({});
	const expanded = new SvelteSet<string>();
	// Unsupported tables whose reason is shown: the info button toggles it, so the
	// reason is reachable from the keyboard and on touch, where a title is not (#977).
	const reasonOpen = new SvelteSet<string>();
	const inflight = new SvelteMap<string, Promise<void>>();

	let selectedTableId = $state('');

	// ── Table menu (#1190, #1331) ─────────────────────────────────────────
	// The context menu, and the "⋯" button that opens it for keyboards and
	// touch. The workbench has an editor to receive SQL (`onGenerateSql`); the
	// explorer has none, so its menu offers the sections of the table detail.
	type MenuRow = {
		catalog: MetadataCatalog;
		engineId: string | undefined;
		path: string[];
		table: MetadataTableSummary;
	};
	let menuOpen = $state(false);
	let menuX = $state(0);
	let menuY = $state(0);
	let menuRow = $state<MenuRow | null>(null);
	// The control that opened the menu, so Escape can return focus to it (FD11).
	let menuAnchor = $state<HTMLElement | null>(null);

	const hasEditor = $derived(!!onGenerateSql);

	function rowFor(
		catalog: MetadataCatalog,
		engineId: string | undefined,
		path: string[],
		table: MetadataTableSummary
	): MenuRow {
		return { catalog, engineId, path, table };
	}

	/** The selected table, named with the engine catalog the drag path uses
	 *  (#1189), so generated SQL never points at another catalog's table. */
	function targetOf(row: MenuRow): GenerateTarget {
		return {
			tableId: row.table.id,
			tableName: row.table.name,
			namespace: row.path,
			catalogId: row.catalog.id,
			catalog: queryCatalogName(row.catalog, row.engineId)
		};
	}

	/** Opens a section of the table's detail: in place in the explorer, through
	 *  the explorer's URL from the workbench. */
	function openDetail(row: MenuRow, tab: TableTab | null) {
		if (!onGenerateSql) {
			selectTable(row.catalog, row.path, row.table, tab ?? undefined);
			return;
		}
		const params = new SvelteURLSearchParams();
		if (workspaceId) params.set('ws', workspaceId);
		params.set('catalog', row.catalog.id);
		for (const part of row.path) params.append('ns', part);
		params.set('table', row.table.name);
		if (tab) params.set('tab', tab);
		// The query string is dynamic, so resolve() cannot type the whole target.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(`${resolve('/(app)/data')}?${params.toString()}`);
	}

	async function copyText(text: string) {
		try {
			await navigator.clipboard.writeText(text);
			toasts.success(m.components_resultgrid_copied_to_clipboard());
		} catch {
			toasts.error(m.components_resultgrid_could_not_copy_to_the_clipboard());
		}
	}

	async function toggleFavorite(row: MenuRow) {
		if (!workspaceId) return;
		const marked = favorites.has(workspaceId, 'table', row.table.id);
		const { error } = marked
			? await favorites.remove(workspaceId, 'table', row.table.id)
			: await favorites.add(workspaceId, 'table', row.table.id);
		if (error) toasts.error(error);
	}

	/** What the favorite entry can say: only a loaded list tells whether the
	 *  table is in it, so a read in flight or a failed one is not shown as "no". */
	function favoriteState(row: MenuRow): 'on' | 'off' | 'loading' | 'error' | null {
		if (!workspaceId) return null;
		const status = favorites.status(workspaceId);
		if (status === 'error') return 'error';
		if (status !== 'ready') return 'loading';
		return favorites.has(workspaceId, 'table', row.table.id) ? 'on' : 'off';
	}

	async function reloadFavorites() {
		if (!workspaceId) return;
		await favorites.load(workspaceId);
		if (favorites.status(workspaceId) === 'error') toasts.error(favorites.error(workspaceId));
	}

	const menuItems = $derived.by(() => {
		const row = menuRow;
		if (!row) return [];
		const target = targetOf(row);
		return tableMenuItems({
			kind: row.table.kind,
			qualifiedName: tableReference(row.catalog, row.path, row.table.name, row.engineId),
			tableName: row.table.name,
			catalogReadOnly: row.catalog.read_only,
			tableHealth: row.catalog.table_health,
			favorite: favoriteState(row),
			editor: hasEditor,
			on: {
				selectRows: () => (onSelectRows ? onSelectRows(target) : openDetail(row, 'preview')),
				generate: (kind) => onGenerateSql?.(kind, target),
				openTab: (tab) => openDetail(row, tab),
				copy: (text) => void copyText(text),
				toggleFavorite: () => void toggleFavorite(row),
				reloadFavorites: () => void reloadFavorites()
			}
		});
	});

	function show(row: MenuRow, anchor: HTMLElement | null, x: number, y: number) {
		if (workspaceId) favorites.ensure(workspaceId);
		menuRow = row;
		menuAnchor = anchor;
		menuX = x;
		menuY = y;
		menuOpen = true;
	}

	/** Opens the menu at the pointer; a keyboard-fired contextmenu carries no
	 *  coordinates, so it falls back to the row. */
	function openTableMenu(event: MouseEvent, row: MenuRow) {
		event.preventDefault();
		const anchor = event.currentTarget as HTMLElement | null;
		if (event.clientX !== 0 || event.clientY !== 0) {
			show(row, anchor, event.clientX, event.clientY);
		} else {
			const rect = anchor?.getBoundingClientRect();
			show(row, anchor, rect?.left ?? 0, rect?.bottom ?? 0);
		}
	}

	/** The "⋯" button and Shift+F10 open at the row, since they carry no pointer. */
	function openMenuAt(anchor: HTMLElement, row: MenuRow) {
		const rect = anchor.getBoundingClientRect();
		show(row, anchor, rect.left, rect.bottom);
	}

	function onTableKeydown(event: KeyboardEvent, anchor: HTMLElement, row: MenuRow) {
		if (event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10')) {
			event.preventDefault();
			openMenuAt(anchor, row);
		}
	}

	function nodeKey(refKey: string, path: string[]): string {
		return `${refKey}|${path.join('\u0000')}`;
	}

	function resetTree() {
		catalogs = [];
		nodes = {};
		expanded.clear();
		reasonOpen.clear();
		inflight.clear();
		selectedTableId = '';
		searchResults = [];
		searchError = '';
		searchLoading = false;
		activeResult = 0;
	}

	async function loadRoots(wid: string) {
		const request = ++rootsRequest;
		resetTree();
		if (!wid) {
			loading = false;
			return;
		}
		loading = true;
		loadError = '';
		try {
			const loaded = await loadCatalogs(wid);
			if (request !== rootsRequest) return;
			catalogs = loaded;
		} catch (e) {
			if (request !== rootsRequest) return;
			loadError = apiErrorMessage(e);
		} finally {
			if (request === rootsRequest) loading = false;
		}
	}

	$effect(() => {
		void loadRoots(workspaceId);
	});

	/**
	 * Refetches the catalog roots after a grant or revoke, here or in another tab
	 * (#975). The tree keeps what the user has expanded and selected; only the
	 * list of catalogs is replaced. A failed refresh leaves the tree as it is.
	 */
	async function refreshRoots(wid: string) {
		if (!wid) return;
		const request = ++rootsRequest;
		invalidateCatalogs();
		try {
			const loaded = await loadCatalogs(wid);
			if (request !== rootsRequest) return;
			catalogs = loaded;
			// A root error from the first load is stale once a refresh worked.
			loadError = '';
		} catch {
			return;
		} finally {
			if (request === rootsRequest) loading = false;
		}
	}

	// Only a change after the tree mounted refreshes: the mount loads its own roots.
	let seenAccessVersion = catalogAccessStore.version;
	$effect(() => {
		const version = catalogAccessStore.version;
		if (version === seenAccessVersion) return;
		seenAccessVersion = version;
		void refreshRoots(untrack(() => workspaceId));
	});

	function loadNode(node: NamespaceNode, catalog: MetadataCatalog, path: string[]): Promise<void> {
		const wid = workspaceId;
		node.status = 'loading';
		node.error = '';
		return loadNamespaces(wid, catalog.id, path).then((list) => {
			// Only deeper paths are children: a self-referential row would make
			// the recursive tree loop forever.
			node.children = list.items
				.map((item) => ({ path: item.path }))
				.filter((item) => item.path.length > path.length);
			node.freshness = list.freshness;
			// Namespaces render as soon as they arrive; tables load in the
			// background so expanding a level is one round trip, not two (#233).
			node.status = 'ready';
			// A root with namespaces has no tables of its own; an empty root
			// (SQLite) lists its tables without a namespace.
			if (path.length > 0 || node.children.length === 0) {
				void loadInitialTables(node, catalog, path);
			}
		});
	}

	/** Loads the first page of tables for a node, replacing whatever it had. */
	async function loadInitialTables(node: NamespaceNode, catalog: MetadataCatalog, path: string[]) {
		if (node.tablesLoading) return;
		node.tablesLoading = true;
		node.tablesError = '';
		try {
			const page = await loadTables(workspaceId, catalog.id, path);
			node.tables = page.items;
			node.nextCursor = page.next_cursor ?? null;
			node.freshness = page.freshness;
		} catch (e) {
			node.tablesError = apiErrorMessage(e);
		} finally {
			node.tablesLoading = false;
		}
	}

	function ensureLoaded(refKey: string, catalog: MetadataCatalog, path: string[]): Promise<void> {
		const key = nodeKey(refKey, path);
		const running = inflight.get(key);
		if (running) return running;
		if (!nodes[key]) nodes[key] = emptyNode();
		// Read through the state proxy: the assignment expression returns the
		// raw object, whose mutations would not be reactive.
		const node = nodes[key];
		if (node.status === 'ready') return Promise.resolve();
		const pending = loadNode(node, catalog, path)
			.catch((e) => {
				node.status = 'error';
				node.error = apiErrorMessage(e);
			})
			.finally(() => inflight.delete(key));
		inflight.set(key, pending);
		return pending;
	}

	function toggleNode(refKey: string, catalog: MetadataCatalog, path: string[]) {
		const key = nodeKey(refKey, path);
		if (expanded.has(key)) {
			expanded.delete(key);
			return;
		}
		expanded.add(key);
		void ensureLoaded(refKey, catalog, path);
	}

	async function loadMoreTables(refKey: string, catalog: MetadataCatalog, path: string[]) {
		const node = nodes[nodeKey(refKey, path)];
		if (!node || !node.nextCursor || node.tablesLoading) return;
		node.tablesLoading = true;
		node.tablesError = '';
		try {
			const page: MetadataTablePage = await loadTables(
				workspaceId,
				catalog.id,
				path,
				node.nextCursor
			);
			node.tables = [...node.tables, ...page.items];
			node.nextCursor = page.next_cursor ?? null;
		} catch (e) {
			node.tablesError = apiErrorMessage(e);
		} finally {
			node.tablesLoading = false;
		}
	}

	/** Retries the tables for a node: first page when empty, else the next page. */
	function retryTables(refKey: string, catalog: MetadataCatalog, path: string[]) {
		const node = nodes[nodeKey(refKey, path)];
		if (!node || node.tablesLoading) return;
		if (node.tables.length === 0) void loadInitialTables(node, catalog, path);
		else void loadMoreTables(refKey, catalog, path);
	}

	function selectTable(
		catalog: MetadataCatalog,
		path: string[],
		table: MetadataTableSummary,
		tab?: TableTab
	) {
		selectedTableId = table.id;
		const ref: TableRef = {
			tableId: table.id,
			catalogId: catalog.id,
			catalogName: catalog.name,
			namespace: path,
			tableName: table.name,
			bindings: catalog.bindings
		};
		// A plain pick passes the table alone; only the menu names a section.
		if (tab) onSelectTable?.(ref, tab);
		else onSelectTable?.(ref);
	}

	// ── Search ───────────────────────────────────────────────────────────
	let searchResults = $state<MetadataSearchResult[]>([]);
	/** Glossary synonyms the last search also looked for (#943). */
	let expandedWith = $state<string[]>([]);
	let searchLoading = $state(false);
	let searchError = $state('');
	let activeResult = $state(0);
	let retryTick = $state(0);
	let searchSeq = 0;
	const parsedSearch = $derived(parseSearchFilters(search));
	const searchActive = $derived(parsedSearch.text.trim().length >= 2);

	$effect(() => {
		const q = parsedSearch.text.trim();
		const wid = workspaceId;
		// Retry is driven by a tick so re-submitting the same query re-runs it.
		void retryTick;

		if (q.length < 2 || !wid) {
			searchResults = [];
			expandedWith = [];
			searchError = '';
			searchLoading = false;
			return;
		}

		const controller = new AbortController();
		searchLoading = true;
		searchError = '';
		activeResult = 0;
		const timer = setTimeout(async () => {
			const seq = ++searchSeq;
			try {
				const kind = parsedSearch.kind ?? 'all';
				// Tag, certified and namespace filters are the metadata search's;
				// plain text goes through the workspace search, which applies the
				// glossary (#943).
				const filtered =
					parsedSearch.tags?.length ||
					parsedSearch.certified != null ||
					parsedSearch.namespace?.length;
				let results: MetadataSearchResult[];
				let expanded: string[] = [];
				if (filtered) {
					results = await searchMetadata(wid, q, {
						kind,
						tags: parsedSearch.tags,
						certified: parsedSearch.certified,
						namespace: parsedSearch.namespace,
						limit: 50,
						signal: controller.signal
					});
				} else {
					({ results, expandedWith: expanded } = await searchTablesAndColumns(wid, q, {
						kind,
						limit: 50,
						signal: controller.signal
					}));
				}
				if (seq !== searchSeq) return;
				searchResults = results;
				expandedWith = expanded;
			} catch (e) {
				if (seq !== searchSeq || controller.signal.aborted) return;
				searchResults = [];
				searchError = apiErrorMessage(e);
			} finally {
				if (seq === searchSeq) searchLoading = false;
			}
		}, 250);

		return () => {
			clearTimeout(timer);
			controller.abort();
		};
	});

	const tableResults = $derived(searchResults.filter((r) => r.kind === 'table'));
	const columnResults = $derived(searchResults.filter((r) => r.kind === 'column'));
	const flatResults = $derived([...tableResults, ...columnResults]);

	// The search input lives in the page; it is a combobox over this listbox
	// (#472) and spreads these attributes so the option Enter picks is named.
	const uid = $props.id();
	const resultsId = `${uid}-results`;
	const resultId = (index: number) => `${uid}-result-${index}`;

	/** ARIA for the search input that drives this tree's results. */
	export function comboboxAttrs() {
		const open = searchActive && !searchLoading && !searchError && flatResults.length > 0;
		return {
			role: 'combobox' as const,
			'aria-controls': resultsId,
			'aria-expanded': open,
			'aria-autocomplete': 'list' as const,
			'aria-activedescendant': open ? resultId(activeResult) : undefined
		};
	}

	function moveResult(index: number) {
		activeResult = index;
		document.getElementById(resultId(index))?.scrollIntoView?.({ block: 'nearest' });
	}

	/** Keyboard navigation from the sidebar search input (FD11). */
	export function handleSearchKey(event: KeyboardEvent) {
		if (event.key === 'Escape' && search) {
			// Escape clears the search and goes back to the tree.
			event.preventDefault();
			search = '';
			return;
		}
		if (!searchActive) return;
		if (event.key === 'ArrowDown') {
			event.preventDefault();
			moveResult(Math.min(activeResult + 1, flatResults.length - 1));
		} else if (event.key === 'ArrowUp') {
			event.preventDefault();
			moveResult(Math.max(activeResult - 1, 0));
		} else if (event.key === 'Enter') {
			event.preventDefault();
			const hit = flatResults[activeResult];
			if (hit) void reveal(hit);
		}
	}

	/** Expands the tree to a search hit and selects it. */
	async function reveal(hit: MetadataSearchResult) {
		await revealTable(hit.catalog_id, hit.namespace, { id: hit.table_id, name: hit.table });
		search = '';
	}

	/** A granted catalog by id, waiting for the roots when they are still loading. */
	async function catalogById(catalogId: string): Promise<MetadataCatalog | undefined> {
		const list = catalogs.length > 0 ? catalogs : await loadCatalogs(workspaceId);
		return list.find((c) => c.id === catalogId);
	}

	/** Expands a catalog's root, for a link that names only the catalog. */
	export async function revealCatalog(catalogId: string): Promise<boolean> {
		search = '';
		const catalog = await catalogById(catalogId);
		if (!catalog) return false;
		view = 'catalog';
		expanded.add(nodeKey(catalog.id, []));
		await ensureLoaded(catalog.id, catalog, []);
		return true;
	}

	/**
	 * Expands the tree down to a table and selects it, for a search hit or a
	 * deep link. False when the catalog is not granted to the workspace.
	 */
	export async function revealTable(
		catalogId: string,
		namespace: string[],
		table: { id: string; name: string }
	): Promise<boolean> {
		const catalog = await catalogById(catalogId);
		if (!catalog) return false;
		view = 'catalog';
		const refKey = catalog.id;
		expanded.add(nodeKey(refKey, []));
		await ensureLoaded(refKey, catalog, []);
		for (let depth = 1; depth <= namespace.length; depth++) {
			const path = namespace.slice(0, depth);
			expanded.add(nodeKey(refKey, path));
			await ensureLoaded(refKey, catalog, path);
		}
		selectTable(catalog, namespace, { id: table.id, name: table.name, kind: 'table' });
		return true;
	}

	// The name a query uses for a catalog when it differs from the display name.
	// In an engine's group it is that engine's name; in the catalog view, names that
	// differ between engines are listed with the engine they belong to.
	function queryNameText(catalog: MetadataCatalog, engineId?: string): string {
		const bindings = engineId
			? catalog.bindings.filter((b) => b.engine_id === engineId)
			: catalog.bindings;
		// No prototype: a catalog named "constructor" is a name, not a property.
		const byName: Record<string, string[]> = Object.create(null);
		for (const b of bindings) {
			if (!b.engine_catalog_name || b.engine_catalog_name === catalog.name) continue;
			(byName[b.engine_catalog_name] ??= []).push(b.engine_name);
		}
		const namesDiffer = new Set(catalog.bindings.map((b) => b.engine_catalog_name)).size > 1;
		return Object.entries(byName)
			.map(([name, engines]) =>
				engineId || !namesDiffer ? name : `${name} (${engines.join(', ')})`
			)
			.join(', ');
	}

	// A table dragged into the editor inserts the name the engine answers to:
	// catalog, namespace and table, as a query would write them (#1189).
	function queryCatalogName(catalog: MetadataCatalog, engineId?: string): string {
		const binding = engineId
			? catalog.bindings.find((item) => item.engine_id === engineId)
			: catalog.bindings.find((item) => item.engine_catalog_name);
		return binding?.engine_catalog_name || catalog.name;
	}

	function tableReference(
		catalog: MetadataCatalog,
		path: string[],
		table: string,
		engineId?: string
	): string {
		return [queryCatalogName(catalog, engineId), ...path, table].filter(Boolean).join('.');
	}

	function startTableDrag(
		event: DragEvent,
		catalog: MetadataCatalog,
		path: string[],
		table: string,
		engineId?: string
	) {
		if (!event.dataTransfer) return;
		// A dedicated type: only the editor handles it, so dropping elsewhere is a
		// no-op instead of writing into whatever text field is under the pointer.
		event.dataTransfer.effectAllowed = 'copy';
		event.dataTransfer.setData(TABLE_DRAG_TYPE, tableReference(catalog, path, table, engineId));
	}

	// ── Engine grouping ──────────────────────────────────────────────────
	type EngineGroup = { key: string; name: string; kind: string; catalogs: MetadataCatalog[] };
	const engineGroups = $derived.by(() => {
		const groups: Record<string, EngineGroup> = {};
		for (const catalog of catalogs) {
			for (const binding of catalog.bindings) {
				let group = groups[binding.engine_id];
				if (!group) {
					group = {
						key: binding.engine_id,
						name: binding.engine_name,
						kind: binding.engine_kind,
						catalogs: []
					};
					groups[binding.engine_id] = group;
				}
				if (!group.catalogs.includes(catalog)) group.catalogs.push(catalog);
			}
		}
		return Object.values(groups);
	});
</script>

{#if catalogsOpen && workspaceStore.current}
	<Modal bind:open={catalogsOpen} title={m.workspace_catalogs_title()} size="lg">
		{#key workspaceId}
			<WorkspaceCatalogs workspace={workspaceStore.current} />
		{/key}
		{#snippet footer()}
			<a
				class="text-sm text-primary underline"
				href={resolve(`settings/workspaces/${workspaceId}?tab=catalogs`)}
			>
				{m.workspace_catalogs_manage()}
			</a>
		{/snippet}
	</Modal>
{/if}

<div class="overflow-y-auto flex-1 px-1.5 pb-2 text-[13px]" data-testid="metadata-tree">
	{#if !workspaceStore.current}
		<p class="text-text-muted text-xs px-2 py-4">
			{m.components_datasourcetree_select_a_workspace_to_browse_catalogs()}
		</p>
	{:else if loading}
		<div class="space-y-2 px-2 py-3" role="status" aria-label={m.catalogs_loading_catalogs()}>
			<Skeleton class="h-4 w-3/4" />
			<Skeleton class="h-4 w-2/3" />
			<Skeleton class="h-4 w-4/5" />
		</div>
	{:else if loadError}
		<ErrorState
			title={m.components_datasourcetree_could_not_load_catalogs()}
			message={loadError}
			onretry={() => loadRoots(workspaceId)}
		/>
	{:else if searchActive}
		{#if searchLoading}
			<div class="space-y-2 px-2 py-3" aria-label={m.components_datasourcetree_searching()}>
				<Skeleton class="h-4 w-3/4" />
				<Skeleton class="h-4 w-2/3" />
			</div>
		{:else if searchError}
			<ErrorState
				title={m.components_datasourcetree_search_failed()}
				message={searchError}
				onretry={() => retryTick++}
			/>
		{:else}
			<div id={resultsId} role="listbox" aria-label={m.components_datasourcetree_search_results()}>
				{#if expandedWith.length > 0}
					<p class="px-2 pt-2 text-[10px] text-text-muted">
						{m.search_expanded_with({ terms: expandedWith.join(', ') })}
					</p>
				{/if}
				{#if tableResults.length > 0}
					<p class="px-2 pt-2 pb-1 text-[10px] font-bold uppercase tracking-wide text-text-muted">
						{m.components_datasourcetree_tables()}
					</p>
					{#each tableResults as result (result.table_id + result.table)}
						{@render searchRow(result, flatResults.indexOf(result))}
					{/each}
				{/if}
				{#if columnResults.length > 0}
					<p class="px-2 pt-2 pb-1 text-[10px] font-bold uppercase tracking-wide text-text-muted">
						{m.components_datasourcetree_columns()}
					</p>
					{#each columnResults as result (result.table_id + result.column)}
						{@render searchRow(result, flatResults.indexOf(result))}
					{/each}
				{/if}
				{#if tableResults.length === 0 && columnResults.length === 0}
					<EmptyState
						title={m.components_datasourcetree_no_matches()}
						description={m.components_datasourcetree_no_table_or_column_matches_that()}
					/>
				{/if}
			</div>
		{/if}
	{:else if catalogs.length === 0}
		<EmptyState
			title={m.components_datasourcetree_no_catalogs()}
			description={canManageCatalogs
				? m.workspace_catalogs_empty_explorer()
				: m.workspace_catalogs_ask_admin()}
		>
			{#if canManageCatalogs}
				<Button size="sm" variant="primary" onclick={() => (catalogsOpen = true)}>
					{m.workspace_catalogs_add()}
				</Button>
			{/if}
		</EmptyState>
	{:else}
		<div
			class="flex gap-1 px-1.5 py-2"
			role="group"
			aria-label={m.components_datasourcetree_group_catalogs()}
		>
			<button
				class="flex-1 rounded border px-2 py-1 text-[11px] font-medium {view === 'catalog'
					? 'border-primary bg-bg-panel text-primary'
					: 'border-border bg-transparent text-text-muted hover:text-text-main'}"
				aria-pressed={view === 'catalog'}
				onclick={() => (view = 'catalog')}
			>
				{m.components_datasourcetree_by_catalog()}
			</button>
			<button
				class="flex-1 rounded border px-2 py-1 text-[11px] font-medium {view === 'engine'
					? 'border-primary bg-bg-panel text-primary'
					: 'border-border bg-transparent text-text-muted hover:text-text-main'}"
				aria-pressed={view === 'engine'}
				onclick={() => (view = 'engine')}
			>
				{m.components_datasourcetree_by_engine()}
			</button>
		</div>

		{#if view === 'catalog'}
			{#each catalogs as catalog (catalog.id)}
				{@render catalogNode(catalog.id, catalog, undefined)}
			{/each}
		{:else}
			{#each engineGroups as group (group.key)}
				<div class="flex items-center gap-1.5 px-2 pt-2 pb-1">
					<EngineBadge engine={{ name: group.name, kind: group.kind }} />
				</div>
				{#each group.catalogs as catalog (group.key + ':' + catalog.id)}
					{@render catalogNode(group.key + ':' + catalog.id, catalog, group.key)}
				{/each}
			{/each}
		{/if}
	{/if}
</div>

<ContextMenu
	bind:open={menuOpen}
	x={menuX}
	y={menuY}
	items={menuItems}
	returnTo={menuAnchor}
	label={m.table_menu_label()}
/>

{#snippet searchRow(result: MetadataSearchResult, flatIndex: number)}
	<button
		role="option"
		id={resultId(flatIndex)}
		tabindex="-1"
		aria-selected={activeResult === flatIndex}
		class="flex w-full flex-col gap-0.5 rounded px-2 py-1.5 text-left hover:bg-slate-100 dark:hover:bg-[#1c2128] {activeResult ===
		flatIndex
			? 'bg-primary/10 text-primary'
			: ''}"
		onclick={() => reveal(result)}
	>
		<span class="font-mono text-xs">
			{result.kind === 'column' ? `${result.table}.${result.column}` : result.table}
		</span>
		<span class="text-[10px] text-text-muted">
			{[result.namespace.join('.'), result.native_type].filter(Boolean).join(' · ')}
		</span>
	</button>
{/snippet}

{#snippet catalogNode(refKey: string, catalog: MetadataCatalog, engineId: string | undefined)}
	{@const key = nodeKey(refKey, [])}
	{@const open = expanded.has(key)}
	{@const queryName = queryNameText(catalog, engineId)}
	<button
		class="flex w-full items-center gap-1.5 rounded-[5px] px-1.5 py-[5px] text-left text-[13px] text-inherit hover:bg-slate-100 dark:hover:bg-[#1c2128]"
		onclick={() => toggleNode(refKey, catalog, [])}
		aria-expanded={open}
	>
		<ChevronRightIcon
			class="h-3.5 w-3.5 shrink-0 text-text-muted transition-transform duration-150 {open
				? 'rotate-90'
				: ''}"
		/>
		<KindIcon kind={catalog.provider_kind} family="catalog" size={18} />
		<span class="flex min-w-0 flex-1 flex-col">
			<span class="overflow-hidden text-ellipsis whitespace-nowrap font-medium">
				{catalog.name}&nbsp;
			</span>
			{#if queryName}
				<span
					class="break-all font-mono text-[11px] text-text-muted"
					title="{m.components_datasourcetree_query_name()}: {queryName}"
				>
					{queryName}
				</span>
			{/if}
		</span>
		<span class="flex shrink-0 items-center gap-1">
			{#each catalog.bindings as binding (binding.binding_id)}
				<span
					class="inline-flex items-center gap-1 rounded border border-border px-1 py-px text-[9px] uppercase text-text-muted"
					title={`${binding.engine_name} (${bindingModeLabel(binding.mode)})`}
				>
					<KindIcon kind={binding.engine_kind ?? ''} family="engine" size={11} />
					{binding.engine_name}
				</span>
			{/each}
		</span>
	</button>
	{#if open}
		{@render namespaceNode(refKey, catalog, [], engineId)}
	{/if}
{/snippet}

{#snippet namespaceNode(
	refKey: string,
	catalog: MetadataCatalog,
	path: string[],
	engineId: string | undefined
)}
	{@const node = nodes[nodeKey(refKey, path)]}
	<div class="pl-4">
		{#if !node || node.status === 'loading'}
			<p class="py-1 pl-2 text-[11px] text-text-muted">{m.common_loading_2()}</p>
		{:else if node.status === 'error'}
			<ErrorState
				title={m.components_datasourcetree_could_not_load_this_level()}
				message={node.error}
				onretry={() => {
					expanded.add(nodeKey(refKey, path));
					void ensureLoaded(refKey, catalog, path);
				}}
			/>
		{:else}
			{#each node.children as child (child.path.join('\u0000'))}
				{@const childKey = nodeKey(refKey, child.path)}
				{@const childOpen = expanded.has(childKey)}
				<button
					class="flex w-full items-center gap-1.5 rounded-[5px] px-1.5 py-[5px] text-left text-[13px] text-inherit hover:bg-slate-100 dark:hover:bg-[#1c2128]"
					onclick={() => toggleNode(refKey, catalog, child.path)}
					aria-expanded={childOpen}
				>
					<ChevronRightIcon
						class="h-3.5 w-3.5 shrink-0 text-text-muted transition-transform duration-150 {childOpen
							? 'rotate-90'
							: ''}"
					/>
					<FolderIcon class="h-3.5 w-3.5 shrink-0 stroke-slate-400" />
					<span
						class="min-w-0 flex-1 overflow-hidden text-ellipsis whitespace-nowrap text-text-muted"
					>
						{child.path[child.path.length - 1]}
					</span>
				</button>
				{#if childOpen}
					{@render namespaceNode(refKey, catalog, child.path, engineId)}
				{/if}
			{/each}

			{#each node.tables as table (table.id)}
				{#if table.unsupported}
					<!-- Listed by the source but unreadable: shown disabled, with why (#977). -->
					{@const reason = unsupportedReason(table.unsupported)}
					<div
						class="flex w-full items-center gap-1.5 rounded-[5px] px-1.5 py-[5px] text-[13px] text-text-muted opacity-60"
						data-unsupported-table
					>
						<Table2Icon class="h-3.5 w-3.5 shrink-0 stroke-text-muted" />
						<span class="min-w-0 flex-1 overflow-hidden text-ellipsis whitespace-nowrap">
							{table.name}
						</span>
						<button
							type="button"
							class="shrink-0 cursor-help rounded-full p-0.5 text-text-muted"
							title={reason}
							aria-label="{m.metadata_unsupported_table()}: {reason}"
							aria-expanded={reasonOpen.has(table.id)}
							onclick={() => {
								if (reasonOpen.has(table.id)) reasonOpen.delete(table.id);
								else reasonOpen.add(table.id);
							}}
						>
							<InfoIcon class="h-3.5 w-3.5 stroke-current" aria-hidden="true" />
						</button>
					</div>
					{#if reasonOpen.has(table.id)}
						<p class="mb-1 ml-6 whitespace-pre-line text-[11px] text-text-muted" role="note">
							{reason}
						</p>
					{/if}
				{:else}
					<div class="group flex items-center">
						<button
							draggable="true"
							ondragstart={(event) => startTableDrag(event, catalog, path, table.name, engineId)}
							oncontextmenu={(event) =>
								openTableMenu(event, rowFor(catalog, engineId, path, table))}
							onkeydown={(event) =>
								onTableKeydown(
									event,
									event.currentTarget as HTMLElement,
									rowFor(catalog, engineId, path, table)
								)}
							class="flex min-w-0 flex-1 cursor-grab items-center gap-1.5 rounded-[5px] px-1.5 py-[5px] text-left text-[13px] text-inherit hover:bg-slate-100 active:cursor-grabbing dark:hover:bg-[#1c2128] {selectedTableId ===
							table.id
								? 'bg-primary/10 font-medium text-primary'
								: ''}"
							onclick={() => selectTable(catalog, path, table)}
							aria-current={selectedTableId === table.id}
							aria-haspopup="menu"
						>
							<Table2Icon
								class="h-3.5 w-3.5 shrink-0 {selectedTableId === table.id
									? 'stroke-primary'
									: 'stroke-text-muted'}"
							/>
							<span class="min-w-0 flex-1 overflow-hidden text-ellipsis whitespace-nowrap">
								{table.name}
							</span>
							{#if table.kind !== 'table'}
								<span
									class="rounded border border-border px-1 text-[9px] uppercase text-text-muted"
								>
									{table.kind}
								</span>
							{/if}
						</button>
						<button
							type="button"
							class="shrink-0 rounded-[4px] p-0.5 text-text-muted opacity-0 transition-opacity hover:bg-border focus-visible:opacity-100 group-hover:opacity-100 group-focus-within:opacity-100"
							title={m.table_menu_label()}
							aria-label={m.table_menu_for({ table: table.name })}
							onclick={(event) =>
								openMenuAt(
									event.currentTarget as HTMLElement,
									rowFor(catalog, engineId, path, table)
								)}
						>
							<MoreHorizontalIcon class="h-3.5 w-3.5" aria-hidden="true" />
						</button>
					</div>
				{/if}
			{/each}

			{#if node.tablesError}
				<ErrorState
					title={m.components_datasourcetree_could_not_load_tables()}
					message={node.tablesError}
					onretry={() => retryTables(refKey, catalog, path)}
				/>
			{:else if node.nextCursor}
				<button
					class="flex w-full items-center gap-1.5 rounded-[5px] px-1.5 py-[5px] pl-2 text-left text-[11px] font-medium text-primary hover:bg-slate-100 dark:hover:bg-[#1c2128] disabled:opacity-50"
					disabled={node.tablesLoading}
					onclick={() => loadMoreTables(refKey, catalog, path)}
				>
					{node.tablesLoading ? m.common_loading_2() : m.datatable_load_more()}
				</button>
			{/if}

			{#if node.tablesLoading && node.tables.length === 0}
				<p class="py-1 pl-2 text-[11px] text-text-muted">
					{m.components_datasourcetree_loading_tables()}
				</p>
			{:else if node.children.length === 0 && node.tables.length === 0 && !node.nextCursor}
				<p class="py-1 pl-2 text-[11px] text-text-muted">
					{m.components_datasourcetree_no_tables_or_namespaces()}
				</p>
			{/if}
		{/if}
	</div>
{/snippet}
