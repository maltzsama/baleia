<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { getLocale } from '#lib/paraglide/runtime.js';
	import { plural } from '#lib/i18n/plural.js';
	import TimeSeriesChart from '#lib/monitoring/TimeSeriesChart.svelte';
	import Sparkline from '#lib/monitoring/Sparkline.svelte';
	import { downloadCsv, toCsv } from '#lib/util/csv.js';
	import { onDestroy, onMount } from 'svelte';
	import { canGlobal } from '#lib/authz/can.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { watchWorkspace } from '#lib/stores/workspaceScope.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import { onEnter } from '#lib/util/onEnter.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { loadCatalogs, type MetadataCatalog } from '#lib/metadata/client.js';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { readUrlState, useUrlState, type UrlSpec } from '#lib/util/urlState.svelte.js';
	import {
		analyzeCatalogTableHealth,
		dryRunTableMaintenance,
		runTableMaintenance,
		type MaintenanceOperation
	} from '#lib/maintenance/client.js';
	import { operationConsequence, possibleConsequences } from '#lib/maintenance/consequences.js';
	import TableMaintenance from '#lib/maintenance/TableMaintenance.svelte';
	import { operationLabel, triggerLabel } from '#lib/maintenance/labels.js';
	import { poll, type PollController } from '#lib/util/poll.js';
	import { streamEvents } from '#lib/assistant/sse.js';
	import { formatDuration } from '#lib/util/time.js';
	import { formatBytes } from '#lib/util/size.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';
	import {
		createMaintenance,
		getCluster,
		getWorkers,
		getQuery,
		killQuery,
		listHealth,
		listMaintenanceRuns,
		listMonitoringEngines,
		listQueries,
		type ClusterPoint,
		type ClusterSeries,
		type ClusterWorkers,
		type MaintenanceRun,
		type MonitoringEngine,
		type MonitoringQuery,
		type MonitoringQueryDetail,
		type MonitoringQueryPage,
		type TableHealth
	} from '#lib/monitoring/client.js';
	import { engineHealth, memoryUsedPercent, type EngineHealth } from '#lib/monitoring/health.js';
	import {
		clusterTimeline,
		cpuRateSeries,
		idle,
		memorySeries,
		rowsRateSeries,
		varies,
		workerSeries
	} from '#lib/monitoring/clusterSeries.js';
	import ClusterWorkersTable from '#lib/monitoring/ClusterWorkers.svelte';
	import { getEngineQueues, type EngineQueue } from '#lib/workload/admin.js';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	// Everyone's queries and the workload settings come from the global actions,
	// never from the role (#1230).
	const mayViewAllQueries = $derived(canGlobal(authStore.user, 'view_all_queries'));
	const mayManageWorkload = $derived(canGlobal(authStore.user, 'manage_workload'));

	// The view in the URL (#1265): engine, tab, time range and the filters each
	// tab has applied, so a reload, a shared link and Back restore it. Typed text
	// that is not applied yet stays out of it.
	const VIEW = {
		engine: { param: 'engine', max: 64 },
		tab: { param: 'tab', fallback: 'cluster', allowed: ['cluster', 'queries', 'tables'] },
		range: { param: 'range', fallback: '1h', allowed: ['5m', '1h', '6h', '24h', 'custom'] },
		window: { param: 'window', max: 20 },
		scope: { param: 'scope', fallback: 'mine', allowed: ['mine', 'all'] },
		state: { param: 'state', allowed: ['running', 'finished', 'failed', 'cancelled'] },
		q: { param: 'q' },
		sort: { param: 'sort', fallback: 'created', allowed: ['created', 'elapsed', 'cpu', 'memory'] },
		catalog: { param: 'catalog_id', max: 64 },
		namespace: { param: 'namespace' },
		needs: {
			param: 'needs',
			allowed: [
				'compaction',
				'snapshot_expiry',
				'optimize',
				'optimize_manifests',
				'expire_snapshots',
				'remove_orphan_files'
			]
		},
		maxScore: { param: 'max_score', max: 5 },
		trigger: { param: 'trigger', allowed: ['automatic', 'manual', 'dry_run'] },
		operation: {
			param: 'operation',
			allowed: ['optimize', 'optimize_manifests', 'expire_snapshots', 'remove_orphan_files']
		}
	} satisfies UrlSpec;
	const initial = readUrlState(page.url, VIEW);
	// Everyone's queries are for those allowed to see them, whatever a link says.
	const scopeFor = (value: string) =>
		value === 'all' && canGlobal(authStore.user, 'view_all_queries') ? 'all' : 'mine';
	const initialScope = scopeFor(initial.scope);

	let engines = $state<MonitoringEngine[]>([]);
	let engineId = $state(initial.engine);
	let tab = $state(initial.tab as 'cluster' | 'queries' | 'tables');
	let loading = $state(true);
	let error = $state('');

	let windowPreset = $state(initial.range);
	let customWindow = $state(initial.window || '90m');
	// The API accepts a Go duration (90m, 36h) or whole days (7d); the presets
	// are shortcuts over the same value.
	const clusterWindow = $derived(
		windowPreset === 'custom' ? customWindow.trim() || '1h' : windowPreset
	);
	let cluster = $state<ClusterSeries | null>(null);
	let clusterLoading = $state(false);
	let clusterError = $state('');
	let workers = $state<ClusterWorkers | null>(null);
	let workersLoading = $state(false);
	let workersError = $state('');
	const workersReq = createLatest();
	// Live updates arrive over SSE (#733) with a slow poll as the fallback;
	// pausing stops both, and Refresh still pulls one snapshot on demand.
	let live = $state(true);

	// One card per engine: its latest snapshot, the health that snapshot
	// implies, its running-query trend, and (for an admin or the owner) its
	// queue classes.
	type EngineOverview = {
		engine: MonitoringEngine;
		latest: ClusterPoint | null;
		history: number[];
		classes: EngineQueue[];
	};
	let overview = $state<EngineOverview[]>([]);
	let overviewLoading = $state(false);
	let overviewSeq = 0;

	async function loadOverview() {
		// The overview is only shown (and fetched) with more than one engine.
		if (engines.length < 2) return;
		const seq = ++overviewSeq;
		overviewLoading = true;
		const rows = await Promise.all(
			engines.map(async (engine) => {
				try {
					const [series, queues] = await Promise.all([
						getCluster(engine.id, clusterWindow),
						// Queue capacities are admin/owner only; a member still gets the card.
						getEngineQueues(engine.id).catch(() => null)
					]);
					return {
						engine,
						latest: series.latest ?? null,
						history: series.series.map((point) => point.running_queries),
						classes: queues?.classes ?? []
					};
				} catch {
					return { engine, latest: null, history: [], classes: [] };
				}
			})
		);
		if (seq !== overviewSeq) return;
		overview = rows;
		overviewLoading = false;
	}

	// Each list keeps only its latest request: an answer for an engine or filter
	// the user already left is dropped (#1234).
	const clusterReq = createLatest();
	const queriesReq = createLatest();
	const catalogsReq = createLatest();
	const healthReq = createLatest();

	// The filters the lists on screen were read with. Text typed in a field and
	// not applied yet is not in the URL: a change of tab or engine writes these.
	const shown = {
		scope: initialScope,
		state: initial.state,
		q: initial.q,
		sort: initial.sort,
		namespace: initial.namespace,
		needs: initial.needs,
		maxScore: initial.maxScore,
		trigger: initial.trigger,
		operation: initial.operation
	};

	// What the page has applied goes into the URL: the engine and the tab add a
	// history entry (Back returns to the previous view); filters replace it.
	function writeUrl(push = false) {
		urlState.commit(
			{
				engine: engineId,
				tab,
				range: windowPreset,
				window: windowPreset === 'custom' ? customWindow.trim() : '',
				...shown,
				catalog: catalogId
			},
			{ push }
		);
	}

	// A link, Back or Forward changed the URL: show its view and read it.
	function applyUrl(next: typeof initial) {
		tab = next.tab as typeof tab;
		windowPreset = next.range;
		customWindow = next.window || '90m';
		scope = scopeFor(next.scope);
		Object.assign(shown, next, { scope });
		queryState = next.state;
		queryText = next.q;
		querySort = next.sort as typeof querySort;
		// The catalog of the link, or the first one, as when the page opens.
		if (catalogs.length === 0) catalogId = next.catalog;
		else catalogId = catalogs.some((c) => c.id === next.catalog) ? next.catalog : catalogs[0].id;
		healthNamespace = next.namespace;
		needs = next.needs;
		maxScore = next.maxScore;
		runTrigger = next.trigger;
		runOperation = next.operation;
		applied = null;
		// The engine of the link, or the first one, as when the page opens.
		const wanted = engines.some((e) => e.id === next.engine) ? next.engine : (engines[0]?.id ?? '');
		if (wanted && wanted !== engineId) selectEngine(wanted);
		else void loadActive();
	}

	const urlState = useUrlState(VIEW, applyUrl);

	// The filters the user applies: read again, and written to the URL.
	function applyQueryFilters() {
		Object.assign(shown, {
			scope,
			state: queryState,
			q: queryText.trim(),
			sort: querySort
		});
		void loadQueries({ reset: true });
		writeUrl();
	}

	function applyHealthFilters() {
		Object.assign(shown, {
			namespace: healthNamespace.trim(),
			needs,
			maxScore: maxScore.trim(),
			trigger: runTrigger,
			operation: runOperation
		});
		void loadHealth();
		writeUrl();
	}

	function selectEngine(id: string) {
		if (id === engineId) return;
		engineId = id;
		// Nothing of the previous engine stays on screen or actionable.
		clusterReq.cancel();
		workersReq.cancel();
		queriesReq.cancel();
		cluster = null;
		workers = null;
		workersError = '';
		workersLoading = false;
		clusterError = '';
		clusterLoading = false;
		queryPage = { items: [] };
		applied = null;
		loadingMoreQueries = false;
		moreQueriesError = '';
		queriesError = '';
		queriesLoading = false;
		selectedQuery = null;
		queryOpening = null;
		queryError = '';
		queryLoading = false;
		queryDrawer = false;
		killing = null;
		killOpen = false;
		void loadActive();
	}

	function healthTone(health: EngineHealth): 'success' | 'warning' | 'danger' {
		return health === 'ok' ? 'success' : health === 'degraded' ? 'warning' : 'danger';
	}

	function healthLabel(health: EngineHealth): string {
		return health === 'ok'
			? m.monitoring_health_ok()
			: health === 'degraded'
				? m.monitoring_health_degraded()
				: m.monitoring_health_critical();
	}

	function classLabel(name: string): string {
		switch (name) {
			case 'interactive':
				return m.workload_class_interactive();
			case 'heavy':
				return m.workload_class_heavy();
			case 'background':
				return m.workload_class_background();
		}
		return name;
	}

	// The chart takes series of `{ t, v }`; the cluster snapshot keeps the
	// capture in `captured_at` (#820). Running, queued and blocked share the
	// same capture, so they read on one axis.
	const clusterSeries = $derived(
		cluster
			? [
					{
						key: 'running',
						label: m.monitoring_running(),
						points: cluster.series.map((point) => ({
							t: point.captured_at,
							v: point.running_queries
						}))
					},
					{
						key: 'queued',
						label: m.monitoring_queued(),
						points: cluster.series.map((point) => ({
							t: point.captured_at,
							v: point.queued_queries
						}))
					},
					{
						key: 'blocked',
						label: m.monitoring_blocked(),
						points: cluster.series.map((point) => ({
							t: point.captured_at,
							v: point.blocked_queries
						}))
					}
				]
			: []
	);

	// Used memory as the card shows it; a full engine (nothing free) is 100%.
	function usedMemoryText(point: ClusterPoint): string {
		const used = memoryUsedPercent(point);
		return used === null ? '—' : `${used}%`;
	}

	const workerUnit = (count: number) =>
		// Only the word: the chart writes the number before it.
		plural(count, m.monitoring_workers_unit_one, m.monitoring_workers_unit_other);

	// Memory and workers have their own value axes and the same instants as the
	// queries chart (#1266).
	const timeline = $derived(cluster ? clusterTimeline(cluster.series) : []);
	const memoryChart = $derived(
		cluster ? [memorySeries(cluster.series, m.monitoring_memory_used())] : []
	);
	const rowsChart = $derived(
		cluster ? rowsRateSeries(cluster.series, m.monitoring_rows_rate()) : null
	);
	const cpuChart = $derived(
		cluster ? cpuRateSeries(cluster.series, m.monitoring_cpu_rate()) : null
	);
	const workersChart = $derived(
		cluster ? [workerSeries(cluster.series, m.monitoring_workers())] : []
	);

	let queryPage = $state<MonitoringQueryPage>({ items: [] });
	let queriesLoading = $state(false);
	let queriesError = $state('');
	let exportingQueries = $state(false);
	let scope = $state(initialScope);
	let queryState = $state(initial.state);
	let queryText = $state(initial.q);
	let querySort = $state(initial.sort as 'created' | 'elapsed' | 'cpu' | 'memory');
	// Top-N by duration, CPU or memory is a sort of the page the API returned.
	const compareQueries = (a: MonitoringQuery, b: MonitoringQuery) => {
		if (querySort === 'elapsed') return (b.elapsed_ms ?? -1) - (a.elapsed_ms ?? -1);
		if (querySort === 'cpu') return (b.cpu_ms ?? -1) - (a.cpu_ms ?? -1);
		if (querySort === 'memory') return (b.peak_memory_bytes ?? -1) - (a.peak_memory_bytes ?? -1);
		return b.created_at.localeCompare(a.created_at);
	};
	// Duration and CPU are ordered by the server across every page; peak memory
	// is not a column, so it orders only what has been loaded.
	const serverSort = $derived(
		querySort === 'elapsed' ? 'elapsed_ms' : querySort === 'cpu' ? 'cpu_ms' : undefined
	);
	const sortedQueries = $derived(
		querySort === 'memory' ? [...queryPage.items].sort(compareQueries) : queryPage.items
	);
	const QUERY_PAGE = 50;
	// What the list on screen was read with. Load more and refreshes continue
	// with these, never with filters typed since: those apply on Search (#1238).
	type AppliedQuery = { scope: string; state?: string; q?: string; sort?: 'elapsed_ms' | 'cpu_ms' };
	let applied: AppliedQuery | null = null;
	let loadingMoreQueries = $state(false);
	let moreQueriesError = $state('');
	let selectedQuery = $state<MonitoringQueryDetail | null>(null);
	let queryDrawer = $state(false);

	let catalogs = $state<MetadataCatalog[]>([]);
	// A failed catalog list is not an empty one: it must not say there is none.
	let catalogsError = $state('');
	// A retry in flight is loading, not an empty list.
	let catalogsLoading = $state(false);
	let catalogId = $state(initial.catalog);
	// Read-only catalogs are analyzed, never maintained (#996).
	const isReadOnly = (id: string) =>
		catalogs.find((catalog) => catalog.id === id)?.read_only ?? false;
	const selectedReadOnly = $derived(isReadOnly(catalogId));
	let health = $state<TableHealth[]>([]);
	let healthLoading = $state(false);
	let healthError = $state('');
	let healthNamespace = $state(initial.namespace);
	let needs = $state(initial.needs);
	let maxScore = $state(initial.maxScore);
	// Whether the rows on screen were read with a filter: an empty list then is
	// "nothing matches", not "nothing was ever analyzed".
	let healthFiltered = $state(false);
	let runs = $state<MaintenanceRun[]>([]);
	let runTrigger = $state(initial.trigger);
	let runOperation = $state(initial.operation);
	let analyzing = $state(false);
	let maintainTarget = $state<TableHealth | null>(null);
	let maintainOpen = $state(false);
	let operations = $state<Record<string, boolean>>({
		optimize: true,
		expire_snapshots: false,
		remove_orphan_files: false
	});
	let retention = $state('7d');
	let maintaining = $state(false);
	let maintainError = $state('');
	// The per-table maintenance editor (#820) opens in a drawer from the
	// health and maintenance tabs; it reuses the full page component.
	let editor = $state<{ catalogId: string; namespace: string; table: string } | null>(null);
	let editorOpen = $state(false);
	// The maintenance form has edits that closing the drawer would lose (#1236).
	let editorDirty = $state(false);

	let polls: PollController<unknown>[] = [];
	// The live SSE subscription (#733): the server pushes a "changed" signal
	// instead of the client polling on a timer.
	let eventsAbort: AbortController | null = null;
	// Tab and engine changes overlap async loads; only the latest one may
	// start its polls and stream.
	let activeSeq = 0;

	function stopPolls() {
		for (const controller of polls) controller.stop();
		polls = [];
	}

	function stopEvents() {
		eventsAbort?.abort();
		eventsAbort = null;
	}

	function startEvents() {
		stopEvents();
		if (!engineId || (tab !== 'cluster' && tab !== 'queries')) return;
		const controller = new AbortController();
		eventsAbort = controller;
		const url = `/engines/${encodeURIComponent(engineId)}/monitoring/events`;
		const refresh = () => {
			if (tab === 'queries') void loadQueries();
			else if (tab === 'cluster') void loadCluster();
		};
		void (async () => {
			let attempts = 0;
			while (!controller.signal.aborted) {
				try {
					await streamEvents(url, {
						signal: controller.signal,
						onOpen: () => {
							attempts = 0;
						},
						onEvent: (frame) => {
							if (frame.event !== 'changed') return;
							let kind: string;
							try {
								kind = (JSON.parse(frame.data) as { kind?: string }).kind ?? '';
							} catch {
								return;
							}
							if (kind === 'queries' && tab === 'queries') void loadQueries();
							else if (kind === 'cluster' && tab === 'cluster') void loadCluster();
						}
					});
				} catch {
					// A rejected connection is retried below.
				}
				if (controller.signal.aborted) return;
				attempts += 1;
				const delay = Math.min(30_000, 500 * 2 ** Math.min(attempts, 6));
				await new Promise((resolve) => setTimeout(resolve, delay));
				if (controller.signal.aborted) return;
				// Catch up on what changed while the stream was down.
				refresh();
			}
		})();
	}

	// Retry runs the page's whole loading sequence, not only the engine list.
	async function retryEngines() {
		await loadEngines();
		if (engines.length > 0) await loadActive();
	}

	async function loadEngines() {
		loading = true;
		error = '';
		try {
			engines = await listMonitoringEngines();
			// The engine in the link, if this user can see it.
			engineId = engines.some((engine) => engine.id === engineId)
				? engineId
				: (engines[0]?.id ?? '');
		} catch (e) {
			error = apiErrorMessage(e);
		} finally {
			loading = false;
		}
	}

	async function loadWorkers() {
		const id = engineId;
		if (!id) return;
		const current = workersReq.begin();
		workersLoading = true;
		workersError = '';
		try {
			const next = await getWorkers(id);
			if (current()) workers = next;
		} catch (e) {
			if (current()) workersError = apiErrorMessage(e);
		} finally {
			if (current()) workersLoading = false;
		}
	}

	async function loadCluster() {
		const id = engineId;
		if (!id) return;
		const current = clusterReq.begin();
		clusterLoading = true;
		clusterError = '';
		// The nodes move with the cluster: the same refresh reads them.
		void loadWorkers();
		try {
			const next = await getCluster(id, clusterWindow);
			if (current()) cluster = next;
		} catch (e) {
			if (current()) clusterError = apiErrorMessage(e);
		} finally {
			if (current()) clusterLoading = false;
		}
	}

	// Reads the queries the user is looking at: the first page, or as many as
	// they have loaded, so a refresh does not drop the pages they asked for.
	// A change of filter or sort starts again from the first page.
	async function loadQueries(opts: { reset?: boolean } = {}): Promise<MonitoringQueryPage> {
		const id = engineId;
		if (!id) return queryPage;
		const current = queriesReq.begin();
		if (opts.reset || !applied) {
			applied = {
				scope,
				state: queryState || undefined,
				q: queryText.trim() || undefined,
				sort: serverSort
			};
		}
		const filters = applied;
		const want = opts.reset ? QUERY_PAGE : Math.max(QUERY_PAGE, queryPage.items.length);
		queriesLoading = true;
		queriesError = '';
		// Reading the list again ends a continuation that was under way.
		loadingMoreQueries = false;
		moreQueriesError = '';
		try {
			const items: MonitoringQuery[] = [];
			let offset = 0;
			let next: number | null = null;
			while (items.length < want) {
				const limit = Math.min(100, want - items.length);
				const page = await listQueries(id, { ...filters, limit, offset });
				// Another read or engine took over: do not fetch the pages left.
				if (!current()) return queryPage;
				// Pages are read one after the other: a running query can move from
				// one to the next between them, so it must not be listed twice.
				const seen = new Set(items.map((query) => query.trino_query_id));
				items.push(...page.items.filter((query) => !seen.has(query.trino_query_id)));
				next = page.next_offset ?? null;
				// A short page is the last one, whatever it says next.
				if (next == null || page.items.length < limit) break;
				offset = next;
			}
			if (current()) queryPage = { items, next_offset: next };
		} catch (e) {
			if (current()) queriesError = apiErrorMessage(e);
		} finally {
			if (current()) queriesLoading = false;
		}
		return queryPage;
	}

	async function loadMoreQueries() {
		const id = engineId;
		const offset = queryPage.next_offset;
		if (!id || !applied || offset == null || loadingMoreQueries || queriesLoading) return;
		const filters = applied;
		const current = queriesReq.begin();
		loadingMoreQueries = true;
		moreQueriesError = '';
		try {
			const page = await listQueries(id, { ...filters, limit: QUERY_PAGE, offset });
			if (!current()) return;
			const seen = new Set(queryPage.items.map((query) => query.trino_query_id));
			queryPage = {
				items: [...queryPage.items, ...page.items.filter((q) => !seen.has(q.trino_query_id))],
				next_offset: page.next_offset ?? null
			};
		} catch (e) {
			if (current()) moreQueriesError = apiErrorMessage(e);
		} finally {
			// Only the continuation that still owns the list clears its flag: a
			// newer read or another engine has already reset it.
			if (current()) loadingMoreQueries = false;
		}
	}

	async function loadCatalogList() {
		const ws = workspaceId;
		if (!ws || catalogs.length > 0) return;
		const current = catalogsReq.begin();
		catalogsError = '';
		catalogsLoading = true;
		try {
			// Table health covers the catalogs the server marks (#500, #996).
			const list = (await loadCatalogs(ws)).filter((catalog) => catalog.table_health);
			if (!current()) return;
			catalogs = list;
			catalogId = list.some((catalog) => catalog.id === catalogId)
				? catalogId
				: (list[0]?.id ?? '');
		} catch (e) {
			if (current()) {
				catalogs = [];
				catalogsError = apiErrorMessage(e);
			}
		} finally {
			if (current()) catalogsLoading = false;
		}
	}

	// The catalog the health rows and runs on screen belong to. Switching
	// catalog clears them, so no row of the old catalog stays actionable,
	// and a late response for a catalog no longer selected is dropped.
	let healthCatalog = '';

	async function loadHealth() {
		const target = catalogId;
		if (!target) return;
		if (healthCatalog !== target) {
			healthCatalog = target;
			health = [];
			runs = [];
		}
		const current = healthReq.begin();
		healthLoading = true;
		healthError = '';
		try {
			const filters = {
				ns: healthNamespace.trim() || undefined,
				needs: needs || undefined,
				maxScore: maxScore ? Number(maxScore) : undefined
			};
			const rows = await listHealth(target, filters);
			const list = await listMaintenanceRuns(target, runFilter());
			// A response for an earlier filter, or another catalog, changes nothing.
			if (!current() || catalogId !== target) return;
			healthFiltered = Object.values(filters).some((value) => value !== undefined);
			health = rows;
			runs = list;
		} catch (e) {
			if (current() && catalogId === target) healthError = apiErrorMessage(e);
		} finally {
			if (current() && catalogId === target) healthLoading = false;
		}
	}

	async function loadActive() {
		const seq = ++activeSeq;
		stopPolls();
		stopEvents();
		if (!engineId && tab !== 'tables') return;
		if (tab === 'cluster') {
			void loadOverview();
			await loadCluster();
			if (seq !== activeSeq || !live) return;
			// Push is the primary path (#733); this slow poll is the safety net.
			polls.push(
				poll(loadCluster, { until: () => false, intervals: [60_000], maxDurationMs: 3_600_000 })
			);
			startEvents();
		} else if (tab === 'queries') {
			await loadQueries();
			if (seq !== activeSeq || !live) return;
			polls.push(
				poll(() => loadQueries(), {
					until: () => false,
					// Fallback only: live updates arrive over SSE. Stay responsive
					// while queries run, back off when the list is idle.
					intervalFor: (page) =>
						page?.items.some((query) => query.state === 'running' || query.state === 'queued')
							? 20_000
							: 60_000,
					maxDurationMs: 3_600_000
				})
			);
			startEvents();
		} else if (tab === 'tables') {
			await loadCatalogList();
			if (seq !== activeSeq) return;
			// The first tick loads the rows and keeps watching for the hourly
			// pass (#750); don't also await loadHealth or it double-fetches.
			polls.push(
				poll(loadHealth, { until: () => false, intervals: [60_000], maxDurationMs: 3_600_000 })
			);
		}
	}

	function setLive(next: boolean) {
		if (next === live) return;
		live = next;
		if (live) void loadActive();
		else {
			stopPolls();
			stopEvents();
		}
	}

	function refreshActive() {
		if (tab === 'cluster') {
			void loadOverview();
			void loadCluster();
		} else if (tab === 'queries') {
			void loadQueries();
		}
	}

	function exportHealth() {
		try {
			downloadCsv(
				'iceberg-health.csv',
				toCsv(
					[
						m.monitoring_schema(),
						m.monitoring_table(),
						m.monitoring_health(),
						m.monitoring_snapshots(),
						m.monitoring_files(),
						m.maintenance_col_delete_files(),
						m.maintenance_col_commits_hour(),
						m.monitoring_size_bytes(),
						m.monitoring_oldest_hours(),
						m.monitoring_needs(),
						m.maintenance_mode(),
						m.monitoring_last_maintenance(),
						`${m.maintenance_op_optimize()} ${m.maintenance_col_last_run()}`,
						`${m.maintenance_op_optimize_manifests()} ${m.maintenance_col_last_run()}`,
						`${m.maintenance_op_expire_snapshots()} ${m.maintenance_col_last_run()}`,
						`${m.maintenance_op_remove_orphan_files()} ${m.maintenance_col_last_run()}`
					],
					health.map((row) => [
						row.namespace,
						row.table_name,
						row.health_score,
						row.snapshot_count,
						row.file_count,
						row.delete_file_count,
						row.commits_last_hour,
						row.total_size_bytes,
						row.oldest_snapshot_age_hours,
						row.due_operations?.join(' ') ?? '',
						row.maintenance_mode ?? '',
						row.last_maintenance_at ?? '',
						row.last_optimize_at ?? '',
						row.last_optimize_manifests_at ?? '',
						row.last_expire_snapshots_at ?? '',
						row.last_remove_orphan_files_at ?? ''
					])
				)
			);
		} catch {
			toasts.error(m.monitoring_export_failed());
		}
	}

	async function exportQueries() {
		const id = engineId;
		if (!id || exportingQueries) return;
		exportingQueries = true;
		try {
			// The visible table is one page; the export walks every page with the
			// current filters, so a stale table cannot truncate it.
			const rows: MonitoringQuery[] = [];
			let offset = 0;
			for (;;) {
				const page = await listQueries(id, {
					state: queryState || undefined,
					scope,
					q: queryText.trim() || undefined,
					limit: 100,
					offset
				});
				rows.push(...page.items);
				if (page.next_offset == null || page.items.length === 0) break;
				offset = page.next_offset;
			}
			downloadCsv(
				'monitoring-queries.csv',
				toCsv(
					[
						m.monitoring_query_id(),
						m.monitoring_state(),
						m.common_user(),
						m.monitoring_class(),
						m.common_catalog(),
						m.monitoring_schema(),
						m.monitoring_started(),
						m.monitoring_elapsed_ms(),
						m.monitoring_cpu_ms(),
						m.monitoring_peak_memory(),
						m.common_sql()
					],
					rows
						.sort(compareQueries)
						.map((query) => [
							query.trino_query_id,
							query.state,
							query.user,
							query.queue_class ?? '',
							query.catalog,
							query.schema ?? '',
							query.created_at,
							query.elapsed_ms,
							query.cpu_ms,
							query.peak_memory_bytes,
							query.sql_first_line
						])
				)
			);
		} catch {
			toasts.error(m.monitoring_export_failed());
		} finally {
			exportingQueries = false;
		}
	}

	function selectTab(next: 'cluster' | 'queries' | 'tables') {
		tab = next;
		writeUrl(true);
		void loadActive();
	}

	// The drawer opens at once on the clicked query (#480): a skeleton while
	// its detail loads, an error with a retry if it fails, and a response
	// for a query that is no longer the selected one is dropped.
	let queryOpening = $state<MonitoringQuery | null>(null);
	let queryLoading = $state(false);
	let queryError = $state('');

	async function openQuery(query: MonitoringQuery) {
		// The detail is read from the engine the list was loaded for.
		const id = engineId;
		if (!id) return;
		queryOpening = query;
		selectedQuery = null;
		queryError = '';
		queryLoading = true;
		queryDrawer = true;
		try {
			const detail = await getQuery(id, query.trino_query_id);
			if (queryOpening === query) selectedQuery = detail;
		} catch (e) {
			if (queryOpening === query) queryError = apiErrorMessage(e);
		} finally {
			if (queryOpening === query) queryLoading = false;
		}
	}

	// Killing a query asks first and names it (FD4).
	let killing = $state<MonitoringQuery | null>(null);
	let killOpen = $state(false);

	// The engine the query was listed under; the kill goes to it, never to
	// whatever engine is selected when the dialog is confirmed.
	let killEngineId = $state('');

	function askKill(query: MonitoringQuery) {
		killing = query;
		killEngineId = engineId;
		killOpen = true;
	}

	async function kill() {
		const target = killing;
		const id = killEngineId;
		if (!id || !target) return;
		// ConfirmDialog shows a thrown error and stays open.
		await killQuery(id, target.trino_query_id);
		toasts.success(m.monitoring_query_killed());
		if (id === engineId) await loadQueries();
	}

	function openEditor(catalogId: string, namespace: string, table: string) {
		editor = { catalogId, namespace, table };
		editorOpen = true;
	}

	function openMaintenance(row: TableHealth) {
		maintainTarget = row;
		operations = {
			optimize: row.needs_compaction,
			expire_snapshots: row.needs_snapshot_expiry,
			remove_orphan_files: false
		};
		if (!operations.optimize && !operations.expire_snapshots && !operations.remove_orphan_files) {
			operations.optimize = true;
		}
		retention = '7d';
		maintainError = '';
		maintainOpen = true;
	}

	async function submitMaintenance() {
		const target = maintainTarget;
		if (!target) return;
		// The row names its own catalog: never pair it with another selection.
		const targetCatalog = target.catalog_id;
		const selected = Object.entries(operations)
			.filter(([, enabled]) => enabled)
			.map(([operation]) => operation);
		if (selected.length === 0) {
			maintainError = m.monitoring_choose_at_least_one_operation();
			return;
		}
		maintaining = true;
		maintainError = '';
		try {
			const run = await createMaintenance(targetCatalog, {
				namespace: target.namespace,
				table: target.table_name,
				operations: selected,
				retention:
					operations.expire_snapshots || operations.remove_orphan_files ? retention : undefined
			});
			// A newer dialog may be open by now: only close the one that asked.
			if (maintainTarget === target) maintainOpen = false;
			if (catalogId === targetCatalog) runs = [run, ...runs];
			const controller = poll(
				async () => {
					const current = await listMaintenanceRuns(targetCatalog);
					if (catalogId === targetCatalog) runs = current;
					return current.find((item) => item.id === run.id);
				},
				{ until: (item) => !!item && item.status !== 'running', intervals: [1000, 2000, 5000] }
			);
			await controller.done;
			await loadHealth();
		} catch (e) {
			if (maintainTarget === target) maintainError = apiErrorMessage(e);
		} finally {
			maintaining = false;
		}
	}

	// A table with maintenance parameters shows what they find due; one
	// without shows the default thresholds' needs (#500).
	function needsLabels(row: TableHealth): string[] {
		if (row.maintenance_mode) return row.due_operations.map(operationLabel);
		const out: string[] = [];
		if (row.needs_compaction) out.push(m.monitoring_compaction());
		if (row.needs_snapshot_expiry) out.push(m.monitoring_snapshot_expiry());
		return out;
	}

	function runFilter() {
		return {
			trigger: (runTrigger || undefined) as 'manual' | 'automatic' | 'dry_run' | undefined,
			operation: (runOperation || undefined) as
				'optimize' | 'optimize_manifests' | 'expire_snapshots' | 'remove_orphan_files' | undefined
		};
	}

	function clearHealthFilters() {
		healthNamespace = '';
		needs = '';
		maxScore = '';
		applyHealthFilters();
	}

	// When the catalog's tables were last analyzed, whatever the filters on
	// screen: a new pass is a later time than this one, whether or not its rows
	// match what the user is looking at.
	async function lastAnalysis(target: string): Promise<number> {
		const rows = await listHealth(target, {});
		return rows.reduce(
			(latest, row) => Math.max(latest, Date.parse(row.captured_at ?? '') || 0),
			0
		);
	}

	async function analyzeNow() {
		const target = catalogId;
		if (!target) return;
		analyzing = true;
		try {
			const before = await lastAnalysis(target);
			await analyzeCatalogTableHealth(target);
			toasts.success(m.maintenance_analysis_started());
			// The pass writes rows asynchronously; watch until a newer one appears
			// and keep the button in-flight so it cannot start a duplicate run (#750).
			const controller = poll(
				async () => {
					// Read the capture time first: the rows loaded after it are at least
					// as new as the pass it announced, so the list never lags behind.
					const captured = await lastAnalysis(target);
					await loadHealth();
					return captured;
				},
				{
					until: (captured) => captured > before,
					intervals: [3000, 5000, 10000],
					maxDurationMs: 5 * 60_000
				}
			);
			polls.push(controller);
			if ((await controller.done) === 'timeout') {
				toasts.error(m.maintenance_analysis_timeout());
			}
		} catch (e) {
			toasts.error(apiErrorMessage(e));
		} finally {
			analyzing = false;
		}
	}

	// Run now starts the next due operation, which can expire snapshots or delete
	// files, so it asks first (#1220). The dialog reads the table's own plan when it
	// opens and names the operation that will run; the run then starts exactly that
	// one. When the plan cannot be read it says so and lists what could start.
	let dueRow = $state<TableHealth | null>(null);
	let dueOpen = $state(false);
	let dueOperation = $state<MaintenanceOperation | null>(null);
	let dueNothing = $state(false);
	/** The latest plan read; the answer to an older one is dropped. */
	let dueRequest = 0;

	function askRunDue(row: TableHealth) {
		dueRow = row;
		dueOperation = null;
		dueNothing = false;
		dueOpen = true;
	}

	function dueTable(row: TableHealth) {
		return { catalogId: row.catalog_id, namespace: row.namespace, table: row.table_name };
	}

	async function loadDueConsequences(): Promise<string[]> {
		const row = dueRow;
		if (!row) return [];
		const request = ++dueRequest;
		dueOperation = null;
		dueNothing = false;
		let plan;
		try {
			plan = await dryRunTableMaintenance(dueTable(row));
		} catch {
			return possibleConsequences();
		}
		// Another table's dialog opened meanwhile: this answer must not choose its
		// operation or lock its confirmation.
		if (request !== dueRequest) return [];
		const next = plan.plan.find((step) => step.would_run);
		if (!next) {
			dueNothing = true;
			return [m.maintenance_consequence_none_due()];
		}
		dueOperation = next.operation;
		return [
			m.maintenance_run_due_starts({ operation: operationLabel(next.operation) }),
			operationConsequence(next.operation)
		];
	}

	// A table with parameters runs what they find due, through its own route. A
	// failure throws, so the dialog stays open with it.
	async function runDue() {
		const row = dueRow;
		if (!row) return;
		await runTableMaintenance(dueTable(row), dueOperation ?? 'next_due');
		toasts.success(
			m.maintenance_run_started({
				operation: dueOperation ? operationLabel(dueOperation) : m.maintenance_run_next_due()
			})
		);
		await loadHealth();
	}

	function modeLabel(mode: string): string {
		return mode === 'managed'
			? m.maintenance_mode_managed()
			: mode === 'off'
				? m.maintenance_mode_off()
				: m.maintenance_mode_elsewhere();
	}

	function scoreTone(score: number): 'success' | 'warning' | 'danger' {
		return score >= 80 ? 'success' : score >= 50 ? 'warning' : 'danger';
	}

	onMount(() => {
		// The awaits must not restart the live streams after the page is gone;
		// the abort signal is the cleanup the async body cannot return itself.
		const controller = new AbortController();
		void (async () => {
			await workspaceStore.load();
			if (controller.signal.aborted) return;
			await loadEngines();
			if (controller.signal.aborted) return;
			if (engines.length > 0) await loadActive();
		})();
		return () => controller.abort();
	});

	onDestroy(() => {
		stopPolls();
		stopEvents();
	});

	// The catalogs of the workspace, their health, runs and the dialogs opened
	// over them belong to it: a switch drops them all so no row of the previous
	// workspace stays actionable (#1226).
	watchWorkspace((id, previous) => {
		if (!previous || previous === id) return;
		catalogsReq.cancel();
		catalogs = [];
		catalogId = '';
		healthCatalog = '';
		health = [];
		runs = [];
		healthError = '';
		healthLoading = false;
		healthNamespace = '';
		shown.namespace = '';
		writeUrl();
		maintainOpen = false;
		maintainTarget = null;
		dueOpen = false;
		dueRow = null;
		dueOperation = null;
		editorOpen = false;
		editor = null;
		if (tab === 'tables') void loadActive();
	});

	// What a query used (#407): the list's figures plus what the engine
	// reported when the detail was opened. Unknown figures are left out.
	function queryUsage(q: MonitoringQueryDetail): { label: string; value: string }[] {
		const r = q.resources;
		const rows = (n: number) => n.toLocaleString();
		const items: [string, number | null | undefined, (n: number) => string][] = [
			[m.monitoring_cpu_time(), q.cpu_ms, formatDuration],
			[m.monitoring_elapsed(), q.elapsed_ms, formatDuration],
			[m.monitoring_queued(), r?.queued_ms, formatDuration],
			[m.monitoring_planning(), r?.planning_ms, formatDuration],
			[m.monitoring_peak_memory(), r?.peak_memory_bytes, formatBytes],
			[m.monitoring_data_read(), q.physical_input_bytes, formatBytes],
			[m.monitoring_rows_processed(), r?.processed_rows, rows],
			[m.monitoring_bytes_processed(), r?.processed_bytes, formatBytes],
			[m.monitoring_rows_returned(), r?.output_rows ?? q.output_rows, rows],
			[m.monitoring_bytes_returned(), r?.output_bytes, formatBytes]
		];
		return items
			.filter((item): item is [string, number, (n: number) => string] => item[1] != null)
			.map(([label, value, format]) => ({ label, value: format(value) }));
	}
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4 flex flex-wrap items-end justify-between gap-3">
		<div>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.common_monitoring()}</h1>
			<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
				{m.monitoring_cluster_load_running_queries_and_iceberg_t()}
			</p>
		</div>
		{#if engines.length > 1}
			<div class="w-56">
				<Select
					label={m.common_engine()}
					value={engineId}
					options={engines.map((engine) => ({ value: engine.id, label: engine.name }))}
					onchange={(event) => {
						selectEngine((event.target as HTMLSelectElement).value);
						writeUrl(true);
					}}
				/>
			</div>
		{/if}
	</div>

	{#if loading}
		<div
			class="flex flex-col gap-2"
			role="status"
			aria-label={m.monitoring_loading_monitoring_engines()}
		>
			{#each [0, 1, 2] as item (item)}
				<Skeleton class="h-14 w-full" />
			{/each}
		</div>
	{:else if error}
		<ErrorState
			title={m.monitoring_could_not_load_monitoring()}
			message={error}
			onretry={retryEngines}
		/>
	{:else if engines.length === 0}
		<EmptyState
			title={m.monitoring_no_engine_with_monitoring_support()}
			description={m.monitoring_only_trino_engines_report_data()}
		/>
	{:else}
		<div class="mb-4 flex flex-wrap items-center justify-between gap-2 border-b border-border">
			<div class="flex gap-1" role="tablist" aria-label={m.monitoring_monitoring_tabs()}>
				{#each [['cluster', m.monitoring_cluster()], ['queries', m.monitoring_queries()], ['tables', m.monitoring_iceberg_health()]] as [value, label] (value)}
					<button
						type="button"
						role="tab"
						aria-selected={tab === value}
						class="-mb-px border-b-2 px-3 py-1.5 text-[12px] font-semibold {tab === value
							? 'border-primary text-primary'
							: 'border-transparent text-slate-600 hover:text-text-main dark:text-slate-300'}"
						onclick={() => selectTab(value as 'cluster' | 'queries' | 'tables')}
					>
						{label}
					</button>
				{/each}
			</div>
			{#if tab === 'cluster' || tab === 'queries'}
				<div class="flex items-center gap-2 pb-1">
					<Button size="sm" onclick={refreshActive}>{m.monitoring_refresh()}</Button>
					<Button size="sm" variant={live ? 'secondary' : 'primary'} onclick={() => setLive(!live)}>
						{live ? m.monitoring_pause_live() : m.monitoring_resume_live()}
					</Button>
				</div>
			{/if}
		</div>

		{#if tab === 'cluster'}
			<div class="mb-3 flex items-center gap-2">
				<div class="w-40">
					<Select
						label={m.monitoring_window()}
						bind:value={windowPreset}
						options={[
							{ value: '5m', label: m.monitoring_last_5_minutes() },
							{ value: '1h', label: m.monitoring_last_hour() },
							{ value: '6h', label: m.monitoring_last_6_hours() },
							{ value: '24h', label: m.monitoring_last_24_hours() },
							{ value: 'custom', label: m.monitoring_custom_window() }
						]}
						onchange={() => {
							void loadOverview();
							void loadCluster();
							writeUrl();
						}}
					/>
				</div>
				{#if windowPreset === 'custom'}
					<div class="w-44">
						<Input
							label={m.monitoring_window_duration()}
							bind:value={customWindow}
							placeholder="90m"
							onkeydown={(event) => {
								if (event.key !== 'Enter') return;
								void loadOverview();
								void loadCluster();
								writeUrl();
							}}
						/>
					</div>
				{/if}
				{#if cluster?.latest}
					<span class="text-[11px] text-slate-600 dark:text-slate-300">
						{m.monitoring_updated()}
						<RelativeTime at={cluster.latest.captured_at} live />
					</span>
				{/if}
			</div>
			{#if engines.length > 1}
				<section class="mb-4" aria-labelledby="engine-overview-heading">
					<div class="mb-2 flex items-center justify-between gap-2">
						<h2
							id="engine-overview-heading"
							class="text-[10px] font-semibold uppercase tracking-wide text-text-muted"
						>
							{m.monitoring_engines()}
						</h2>
						{#if mayManageWorkload}
							<a
								class="text-[11px] font-semibold text-primary hover:underline"
								href={resolve('settings/workload')}
							>
								{m.monitoring_open_workload()}
							</a>
						{/if}
					</div>
					{#if overviewLoading && overview.length === 0}
						<Skeleton class="h-24 w-full" />
					{:else}
						<div class="grid gap-2 sm:grid-cols-2 xl:grid-cols-3">
							{#each overview as row (row.engine.id)}
								{@const health = engineHealth(row.latest)}
								{@const memory = row.latest ? memoryUsedPercent(row.latest) : null}
								<button
									type="button"
									aria-pressed={engineId === row.engine.id}
									onclick={() => selectEngine(row.engine.id)}
									class="rounded-lg border bg-bg-panel p-3 text-left transition-colors {engineId ===
									row.engine.id
										? 'border-primary'
										: 'border-border hover:border-border-hover'}"
								>
									<span class="flex items-center justify-between gap-2">
										<span class="truncate text-[12px] font-semibold">{row.engine.name}</span>
										<Badge tone={healthTone(health)}>{healthLabel(health)}</Badge>
									</span>
									<span class="mt-2 grid grid-cols-4 gap-2">
										{#each [[m.monitoring_workers(), row.latest?.active_workers], [m.monitoring_running(), row.latest?.running_queries], [m.monitoring_queued(), row.latest?.queued_queries], [m.monitoring_blocked(), row.latest?.blocked_queries]] as [label, value] (label)}
											<span class="block">
												<span class="block text-[10px] uppercase tracking-wide text-text-muted">
													{label}
												</span>
												<span class="block text-[12px] font-semibold">{value ?? '—'}</span>
											</span>
										{/each}
									</span>
									<span class="mt-1 block text-[10px] text-text-muted">
										{m.monitoring_memory_used()}:
										<span class="font-semibold text-text-main">
											{memory === null ? '—' : `${memory}%`}
										</span>
									</span>
									{#if row.history.length > 1}
										<span class="mt-1 block">
											<Sparkline points={row.history} />
										</span>
									{/if}
									{#if row.classes.length > 0}
										<span class="mt-1 flex flex-wrap gap-1">
											{#each row.classes as queue (queue.class)}
												<span
													class="rounded-full border border-border bg-bg-toolbar px-1.5 py-px text-[10px] text-text-muted"
												>
													{classLabel(queue.class)}: {m.monitoring_class_load({
														running: queue.running,
														queued: queue.queued
													})}
												</span>
											{/each}
										</span>
									{/if}
								</button>
							{/each}
						</div>
					{/if}
				</section>
			{/if}
			{#if clusterLoading && !cluster}
				<Skeleton class="h-32 w-full" />
			{:else if clusterError}
				<ErrorState
					title={m.monitoring_could_not_load_the_cluster()}
					message={clusterError}
					onretry={loadCluster}
				/>
			{:else if !cluster?.latest}
				<EmptyState
					title={m.monitoring_no_cluster_snapshot()}
					description={m.monitoring_the_poller_has_not_captured_this()}
				/>
			{:else}
				<div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
					{#each [[m.monitoring_workers(), cluster.latest.active_workers], [m.monitoring_running(), cluster.latest.running_queries], [m.monitoring_queued(), cluster.latest.queued_queries], [m.monitoring_blocked(), cluster.latest.blocked_queries]] as [label, value] (label)}
						<div class="rounded-lg border border-border bg-bg-panel p-3">
							<div class="text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300">
								{label}
							</div>
							<div class="mt-1 text-xl font-semibold">{value}</div>
						</div>
					{/each}
					<div class="rounded-lg border border-border bg-bg-panel p-3">
						<div class="text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300">
							{m.monitoring_memory_used()}
						</div>
						<div class="mt-1 text-xl font-semibold">
							{usedMemoryText(cluster.latest)}
						</div>
					</div>
				</div>
				{#if cluster.latest.running_drivers != null || cluster.latest.rows_per_second != null}
					<div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
						{#each [[m.monitoring_drivers(), cluster.latest.running_drivers == null ? '—' : `${cluster.latest.running_drivers}`], [m.monitoring_processors(), cluster.latest.total_processors == null ? '—' : `${cluster.latest.total_processors}`], [m.monitoring_reserved_memory(), cluster.latest.reserved_memory_bytes == null ? '—' : formatBytes(cluster.latest.reserved_memory_bytes)], [m.monitoring_rows_rate(), cluster.latest.rows_per_second == null ? '—' : `${Math.round(cluster.latest.rows_per_second).toLocaleString(getLocale())}`], [m.monitoring_cpu_rate(), cluster.latest.cpu_seconds_per_second == null ? '—' : cluster.latest.cpu_seconds_per_second.toLocaleString( getLocale(), { minimumFractionDigits: 2, maximumFractionDigits: 2 } )]] as [label, value] (label)}
							<div class="rounded-lg border border-border bg-bg-panel p-3">
								<div class="text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300">
									{label}
								</div>
								<div class="mt-1 text-xl font-semibold">{value}</div>
							</div>
						{/each}
					</div>
				{/if}
				{#if rowsChart && cpuChart && (varies(rowsChart) || varies(cpuChart))}
					<TimeSeriesChart
						series={[rowsChart]}
						{timeline}
						title={m.monitoring_rows_chart_title()}
						yLabel={m.monitoring_rows_rate()}
					/>
					<TimeSeriesChart
						series={[cpuChart]}
						{timeline}
						title={m.monitoring_cpu_chart_title()}
						yLabel={m.monitoring_cpu_rate()}
					/>
				{:else if rowsChart && cpuChart && idle(rowsChart, cpuChart)}
					<p class="text-[11px] text-text-muted">{m.monitoring_no_queries_in_window()}</p>
				{/if}
				<TimeSeriesChart
					series={clusterSeries}
					{timeline}
					title={m.monitoring_queries()}
					yLabel={m.monitoring_queries()}
				/>
				<TimeSeriesChart
					series={memoryChart}
					{timeline}
					title={m.monitoring_memory_chart_title()}
					yLabel={m.monitoring_memory_axis()}
					unit={m.monitoring_memory_chart_unit()}
					yMax={100}
					emptyLabel={m.monitoring_memory_chart_empty()}
				/>
				<TimeSeriesChart
					series={workersChart}
					{timeline}
					title={m.monitoring_workers_chart_title()}
					yLabel={m.monitoring_workers_axis()}
					unit={workerUnit}
				/>
				<ClusterWorkersTable
					{workers}
					loading={workersLoading}
					error={workersError}
					onretry={loadWorkers}
				/>
			{/if}
		{:else if tab === 'queries'}
			<div
				class="mb-2 grid gap-2 rounded-lg border border-border bg-bg-panel p-3 sm:grid-cols-2 lg:grid-cols-4"
			>
				<Select
					label={m.monitoring_scope()}
					bind:value={scope}
					options={[
						{
							value: 'mine',
							get label() {
								return m.monitoring_mine();
							}
						},
						...(mayViewAllQueries ? [{ value: 'all', label: m.monitoring_everyone() }] : [])
					]}
					onchange={applyQueryFilters}
				/>
				<Select
					label={m.monitoring_state()}
					bind:value={queryState}
					options={[
						{ value: '', label: m.monitoring_any() },
						{
							value: 'running',
							get label() {
								return m.monitoring_running();
							}
						},
						{
							value: 'finished',
							get label() {
								return m.monitoring_finished();
							}
						},
						{
							value: 'failed',
							get label() {
								return m.monitoring_failed();
							}
						},
						{
							value: 'cancelled',
							get label() {
								return m.monitoring_cancelled();
							}
						}
					]}
					onchange={applyQueryFilters}
				/>
				<Input
					label={m.monitoring_sql_contains()}
					bind:value={queryText}
					placeholder="orders"
					onkeydown={onEnter(applyQueryFilters)}
				/>
				<Select
					label={m.monitoring_sort()}
					bind:value={querySort}
					onchange={applyQueryFilters}
					options={[
						{ value: 'created', label: m.monitoring_sort_created() },
						{ value: 'elapsed', label: m.monitoring_sort_elapsed() },
						{ value: 'cpu', label: m.monitoring_sort_cpu() },
						{ value: 'memory', label: m.monitoring_peak_memory() }
					]}
				/>
			</div>
			<div class="mb-3 flex flex-wrap justify-end gap-2">
				<Button onclick={applyQueryFilters}>{m.monitoring_search()}</Button>
				<Button
					variant="secondary"
					loading={exportingQueries}
					disabled={exportingQueries}
					onclick={exportQueries}
				>
					{m.monitoring_export_csv()}
				</Button>
			</div>
			{#if queriesLoading && queryPage.items.length === 0}
				<Skeleton class="h-32 w-full" />
			{:else if queriesError}
				<ErrorState
					title={m.monitoring_could_not_load_queries()}
					message={queriesError}
					onretry={() => loadQueries()}
				/>
			{:else if queryPage.items.length === 0}
				<EmptyState
					title={m.monitoring_no_queries()}
					description={m.monitoring_no_query_matches_this_engine_state()}
				/>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.monitoring_state()}</th>
								<th class="px-3 py-2">{m.monitoring_user()}</th>
								<th class="px-3 py-2">{m.monitoring_class()}</th>
								<th class="px-3 py-2">SQL</th>
								<th class="px-3 py-2">{m.monitoring_catalog()}</th>
								<th class="px-3 py-2">{m.monitoring_elapsed()}</th>
								<th class="px-3 py-2">{m.monitoring_cpu()}</th>
								<th class="px-3 py-2">{m.monitoring_peak_memory()}</th>
								<th class="px-3 py-2">{m.monitoring_started()}</th>
								<th class="px-3 py-2 text-right">{m.monitoring_actions()}</th>
							</tr>
						</thead>
						<tbody>
							{#each sortedQueries as query (query.trino_query_id)}
								<tr
									class="cursor-pointer border-b border-border/60 last:border-b-0 hover:bg-bg-toolbar"
									onclick={() => openQuery(query)}
									onkeydown={(e) => e.key === 'Enter' && openQuery(query)}
									tabindex="0"
								>
									<td class="px-3 py-1.5">
										<StatusBadge
											kind="execution"
											status={query.state === 'running'
												? 'running'
												: query.state === 'finished'
													? 'finished'
													: query.state === 'failed'
														? 'failed'
														: 'cancelled'}
										/>
									</td>
									<td class="px-3 py-1.5 font-mono">{query.user}</td>
									<td class="px-3 py-1.5">
										{#if query.queue_class}
											<Badge tone="neutral">{classLabel(query.queue_class)}</Badge>
										{:else}
											<span class="text-text-muted">—</span>
										{/if}
									</td>
									<td
										class="max-w-[320px] truncate px-3 py-1.5 font-mono"
										title={query.sql_first_line}
									>
										{query.sql_first_line}
									</td>
									<td class="px-3 py-1.5">{query.catalog}</td>
									<td class="px-3 py-1.5">
										{query.elapsed_ms != null ? formatDuration(query.elapsed_ms) : '—'}
									</td>
									<td class="px-3 py-1.5">
										{query.cpu_ms != null ? formatDuration(query.cpu_ms) : '—'}
									</td>
									<td class="px-3 py-1.5">
										{query.peak_memory_bytes != null ? formatBytes(query.peak_memory_bytes) : '—'}
									</td>
									<td class="px-3 py-1.5"><RelativeTime at={query.created_at} /></td>
									<td class="px-3 py-1.5 text-right">
										{#if query.state === 'running'}
											<Button
												size="sm"
												variant="danger"
												onclick={(event) => {
													event.stopPropagation();
													askKill(query);
												}}
											>
												{m.monitoring_kill()}
											</Button>
										{:else}
											<span class="text-slate-600 dark:text-slate-300">—</span>
										{/if}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
				<div class="mt-2 flex flex-wrap items-center gap-3 text-[11px] text-text-muted">
					<span>
						{plural(
							queryPage.items.length,
							m.monitoring_queries_shown_one,
							m.monitoring_queries_shown_other
						)}
					</span>
					{#if querySort === 'memory'}
						<span>{m.monitoring_sort_memory_loaded_only()}</span>
					{/if}
					{#if moreQueriesError}
						<span class="text-danger" role="alert">
							{m.monitoring_could_not_load_more_queries()}: {moreQueriesError}
						</span>
					{/if}
					{#if queryPage.next_offset != null}
						<Button
							size="sm"
							loading={loadingMoreQueries}
							disabled={loadingMoreQueries || queriesLoading}
							onclick={loadMoreQueries}
						>
							{m.monitoring_load_more_queries()}
						</Button>
					{/if}
				</div>
			{/if}
		{:else if tab === 'tables'}
			<div
				class="mb-2 grid gap-2 rounded-lg border border-border bg-bg-panel p-3 sm:grid-cols-2 lg:grid-cols-4"
			>
				<Select
					label={m.monitoring_catalog()}
					bind:value={catalogId}
					options={catalogs.map((catalog) => ({ value: catalog.id, label: catalog.name }))}
					onchange={applyHealthFilters}
				/>
				<Input
					label={m.monitoring_schema()}
					bind:value={healthNamespace}
					placeholder="sales"
					onkeydown={onEnter(applyHealthFilters)}
				/>
				<Select
					label={m.monitoring_needs()}
					bind:value={needs}
					options={[
						{ value: '', label: m.monitoring_any() },
						{ value: 'compaction', label: m.monitoring_compaction() },
						{ value: 'snapshot_expiry', label: m.monitoring_snapshot_expiry_2() },
						{ value: 'optimize', label: m.maintenance_op_optimize() },
						{ value: 'optimize_manifests', label: m.maintenance_op_optimize_manifests() },
						{ value: 'expire_snapshots', label: m.maintenance_op_expire_snapshots() },
						{ value: 'remove_orphan_files', label: m.maintenance_op_remove_orphan_files() }
					]}
					onchange={applyHealthFilters}
				/>
				<Input
					label={m.monitoring_max_health_score()}
					bind:value={maxScore}
					placeholder="80"
					onkeydown={onEnter(applyHealthFilters)}
				/>
			</div>
			<div class="mb-3 flex flex-wrap justify-end gap-2">
				<Button onclick={applyHealthFilters}>{m.monitoring_refresh()}</Button>
				<Button variant="secondary" onclick={exportHealth}>{m.monitoring_export_csv()}</Button>
				{#if catalogs.length > 0}
					<Button variant="secondary" loading={analyzing} onclick={analyzeNow}>
						{m.maintenance_analyze_now()}
					</Button>
				{/if}
			</div>
			{#if selectedReadOnly}
				<p class="mb-3 flex items-center gap-2 text-[12px] text-text-muted" role="note">
					<Badge tone="neutral">{m.common_read_only()}</Badge>
					{m.maintenance_catalog_read_only()}
				</p>
			{/if}
			{#if catalogsError}
				<ErrorState
					title={m.monitoring_could_not_load_catalogs()}
					message={catalogsError}
					onretry={loadActive}
				/>
			{:else if catalogsLoading && catalogs.length === 0}
				<Skeleton class="h-32 w-full" />
			{:else if catalogs.length === 0}
				<EmptyState
					title={m.monitoring_no_catalogs()}
					description={m.maintenance_no_iceberg_catalog()}
				>
					<a class="text-[12px] font-semibold text-primary" href={resolve('connections')}>
						{m.maintenance_go_to_connections()}
					</a>
				</EmptyState>
			{:else if healthLoading && health.length === 0}
				<Skeleton class="h-32 w-full" />
			{:else if healthError}
				<ErrorState
					title={m.monitoring_could_not_load_table_health()}
					message={healthError}
					onretry={loadHealth}
				/>
			{:else if health.length === 0 && healthFiltered}
				<EmptyState
					title={m.monitoring_no_matching_tables()}
					description={m.common_nothing_matches_filters()}
				>
					<Button size="sm" variant="secondary" onclick={clearHealthFilters}>
						{m.common_clear_filters()}
					</Button>
				</EmptyState>
			{:else if health.length === 0}
				<EmptyState
					title={m.monitoring_no_table_health_rows()}
					description={m.maintenance_no_health_yet()}
				/>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.monitoring_table()}</th>
								<th class="px-3 py-2">{m.monitoring_health()}</th>
								<th class="px-3 py-2">{m.monitoring_snapshots()}</th>
								<th class="px-3 py-2">{m.monitoring_files()}</th>
								<th class="px-3 py-2">{m.maintenance_col_delete_files()}</th>
								<th class="px-3 py-2">{m.maintenance_col_commits_hour()}</th>
								<th class="px-3 py-2">{m.monitoring_size()}</th>
								<th class="px-3 py-2">{m.monitoring_oldest()}</th>
								<th class="px-3 py-2">{m.monitoring_needs()}</th>
								<th class="px-3 py-2">{m.maintenance_mode()}</th>
								<th class="px-3 py-2">{m.monitoring_last_maintenance()}</th>
								<th class="px-3 py-2 text-right">{m.monitoring_actions()}</th>
							</tr>
						</thead>
						<tbody>
							{#each health as row (row.catalog_id + row.namespace + row.table_name)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-3 py-1.5 font-mono">{row.namespace}.{row.table_name}</td>
									<td class="px-3 py-1.5">
										<div class="flex items-center gap-1.5">
											<Badge tone={scoreTone(row.health_score)}>{row.health_score}</Badge>
											<div class="h-1.5 w-16 overflow-hidden rounded bg-border" aria-hidden="true">
												<div
													class="h-full {scoreTone(row.health_score) === 'success'
														? 'bg-success'
														: scoreTone(row.health_score) === 'warning'
															? 'bg-amber-500'
															: 'bg-danger'}"
													style="width: {row.health_score}%"
												></div>
											</div>
										</div>
									</td>
									<td class="px-3 py-1.5">{row.snapshot_count}</td>
									<td class="px-3 py-1.5">{row.file_count ?? '—'}</td>
									<td class="px-3 py-1.5">{row.delete_file_count ?? '—'}</td>
									<td class="px-3 py-1.5">{row.commits_last_hour ?? '—'}</td>
									<td class="px-3 py-1.5">
										{row.total_size_bytes != null
											? m.monitoring_mib({
													value: Math.round(row.total_size_bytes / 1024 / 1024)
												})
											: '—'}
									</td>
									<td class="px-3 py-1.5">
										{row.oldest_snapshot_age_hours != null
											? m.monitoring_hours({ hours: row.oldest_snapshot_age_hours })
											: '—'}
									</td>
									<td class="px-3 py-1.5">
										<div class="flex flex-wrap gap-1">
											{#each needsLabels(row) as label (label)}
												<Badge tone="warning">{label}</Badge>
											{/each}
										</div>
									</td>
									<td class="px-3 py-1.5">
										{#if row.maintenance_mode}
											<Badge tone="neutral">{modeLabel(row.maintenance_mode)}</Badge>
										{:else}
											<span class="text-text-muted">{m.maintenance_not_set()}</span>
										{/if}
									</td>
									<td class="px-3 py-1.5">
										{#if row.last_maintenance_at}
											<RelativeTime at={row.last_maintenance_at} />
										{:else}
											—
										{/if}
										<div class="mt-0.5 flex flex-col text-[10px] text-text-muted">
											{#each [[m.maintenance_op_optimize(), row.last_optimize_at], [m.maintenance_op_optimize_manifests(), row.last_optimize_manifests_at], [m.maintenance_op_expire_snapshots(), row.last_expire_snapshots_at], [m.maintenance_op_remove_orphan_files(), row.last_remove_orphan_files_at]] as [label, at] (label)}
												{#if at}
													<span>{label}: <RelativeTime {at} /></span>
												{/if}
											{/each}
										</div>
									</td>
									<td class="px-3 py-1.5 text-right">
										<div class="flex justify-end gap-1.5">
											<Button
												size="sm"
												onclick={() => openEditor(row.catalog_id, row.namespace, row.table_name)}
											>
												{m.maintenance_configure()}
											</Button>
											{#if row.maintenance_mode === 'managed' || row.maintenance_mode === 'off'}
												<Button
													size="sm"
													disabled={isReadOnly(row.catalog_id)}
													onclick={() => askRunDue(row)}
												>
													{m.maintenance_run_now()}
												</Button>
											{:else if !row.maintenance_mode}
												<Button
													size="sm"
													disabled={isReadOnly(row.catalog_id)}
													onclick={() => openMaintenance(row)}
												>
													{m.monitoring_run_maintenance_2()}
												</Button>
											{/if}
										</div>
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
			{#if catalogs.length > 0 && !healthError && !(healthLoading && health.length === 0)}
				<div class="mt-5 flex flex-wrap items-end justify-between gap-2">
					<h2 class="text-[13px] font-semibold">{m.monitoring_maintenance_runs()}</h2>
					<div class="flex gap-2">
						<div class="w-40">
							<Select
								label={m.maintenance_filter_trigger()}
								bind:value={runTrigger}
								options={[
									{ value: '', label: m.monitoring_any() },
									{ value: 'automatic', label: m.maintenance_trigger_automatic() },
									{ value: 'manual', label: m.maintenance_trigger_manual() },
									{ value: 'dry_run', label: m.maintenance_trigger_dry_run() }
								]}
								onchange={applyHealthFilters}
							/>
						</div>
						<div class="w-44">
							<Select
								label={m.maintenance_filter_operation()}
								bind:value={runOperation}
								options={[
									{ value: '', label: m.monitoring_any() },
									{ value: 'optimize', label: m.maintenance_op_optimize() },
									{ value: 'optimize_manifests', label: m.maintenance_op_optimize_manifests() },
									{ value: 'expire_snapshots', label: m.maintenance_op_expire_snapshots() },
									{ value: 'remove_orphan_files', label: m.maintenance_op_remove_orphan_files() }
								]}
								onchange={applyHealthFilters}
							/>
						</div>
					</div>
				</div>
				<div class="mt-2 overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.monitoring_status()}</th>
								<th class="px-3 py-2">{m.monitoring_table()}</th>
								<th class="px-3 py-2">{m.monitoring_operations()}</th>
								<th class="px-3 py-2">{m.maintenance_col_trigger()}</th>
								<th class="px-3 py-2">{m.monitoring_started()}</th>
								<th class="px-3 py-2">{m.monitoring_finished()}</th>
								<th class="px-3 py-2">{m.monitoring_error()}</th>
							</tr>
						</thead>
						<tbody>
							{#each runs as run (run.id)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-3 py-1.5">
										<StatusBadge kind="maintenance" status={run.status} />
									</td>
									<td class="px-3 py-1.5 font-mono">{run.namespace}.{run.table_name}</td>
									<td class="px-3 py-1.5">
										{run.operations.map(operationLabel).join(', ') || '—'}
										<!-- eslint-disable svelte/no-navigation-without-resolve -- external Temporal UI URL -->
										{#if run.workflow_url}
											<a
												class="ml-1 font-semibold text-primary hover:underline"
												href={run.workflow_url}
												target="_blank"
												rel="noopener noreferrer"
											>
												{m.maintenance_open_temporal()}
											</a>
										{/if}
										<!-- eslint-enable svelte/no-navigation-without-resolve -->
									</td>
									<td class="px-3 py-1.5">{triggerLabel(run.trigger)}</td>
									<td class="px-3 py-1.5"><RelativeTime at={run.started_at} /></td>
									<td class="px-3 py-1.5">
										{#if run.finished_at}
											<RelativeTime at={run.finished_at} />
										{:else}
											—
										{/if}
									</td>
									<td class="px-3 py-1.5">
										{#if run.error_code}
											<span class="font-mono text-danger">{run.error_code}</span>
										{:else}
											—
										{/if}
									</td>
								</tr>
							{:else}
								<tr>
									<td class="px-3 py-3 text-slate-600 dark:text-slate-300" colspan="7">
										{m.monitoring_no_maintenance_runs_yet()}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{/if}
	{/if}
</div>

<Drawer size="lg" bind:open={queryDrawer} title={m.monitoring_query_detail()}>
	{#if queryLoading}
		<div class="flex flex-col gap-2" role="status" aria-label={m.monitoring_loading_query_detail()}>
			<Skeleton class="h-4 w-2/3" />
			<Skeleton class="h-4 w-1/2" />
			<Skeleton class="h-24 w-full" />
		</div>
	{:else if queryError}
		<ErrorState
			title={m.monitoring_could_not_load_the_query()}
			message={queryError}
			onretry={() => queryOpening && openQuery(queryOpening)}
		/>
	{:else if selectedQuery}
		<dl class="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-[11px]">
			<dt class="text-slate-600 dark:text-slate-300">{m.monitoring_state()}</dt>
			<dd>{selectedQuery.state}</dd>
			<dt class="text-slate-600 dark:text-slate-300">{m.common_user()}</dt>
			<dd class="font-mono">{selectedQuery.user}</dd>
			<dt class="text-slate-600 dark:text-slate-300">{m.common_catalog()}</dt>
			<dd class="font-mono">{selectedQuery.catalog}</dd>
			<dt class="text-slate-600 dark:text-slate-300">{m.monitoring_started()}</dt>
			<dd><RelativeTime at={selectedQuery.created_at} live /></dd>
			{#if selectedQuery.execution_id}
				<dt class="text-slate-600 dark:text-slate-300">{m.monitoring_execution()}</dt>
				<dd>
					<button
						type="button"
						class="text-primary hover:underline"
						onclick={() => {
							if (selectedQuery) {
								// The history route is resolve('history') plus the execution query.
								// eslint-disable-next-line svelte/no-navigation-without-resolve
								void goto(`${resolve('history')}?execution=${selectedQuery.execution_id}`);
							}
						}}
					>
						{selectedQuery.execution_id}
					</button>
				</dd>
			{/if}
			<dt class="text-slate-600 dark:text-slate-300">{m.monitoring_query_id()}</dt>
			<dd class="flex items-center gap-1 break-all font-mono">
				{selectedQuery.trino_query_id}<CopyButton
					value={selectedQuery.trino_query_id}
					label={m.monitoring_query_id_2()}
				/>
			</dd>
		</dl>
		{@const usage = queryUsage(selectedQuery)}
		{#if usage.length}
			<h3 class="mt-4 text-[12px] font-semibold">{m.monitoring_resources()}</h3>
			<dl
				class="mt-1 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-[11px]"
				aria-label={m.monitoring_resources()}
			>
				{#each usage as item (item.label)}
					<dt class="text-slate-600 dark:text-slate-300">{item.label}</dt>
					<dd class="font-mono">{item.value}</dd>
				{/each}
			</dl>
		{/if}
		<h3 class="mt-4 text-[12px] font-semibold">{m.common_sql()}</h3>
		<pre
			class="mt-1 overflow-x-auto rounded-lg border border-border bg-bg-toolbar p-3 font-mono text-[11px]">{selectedQuery.sql}</pre>
		{#if selectedQuery.error_message}
			<div class="mt-3">
				<ErrorPanel error={{ code: 'engine_error', message: selectedQuery.error_message }} />
			</div>
		{:else if selectedQuery.state === 'failed'}
			<!-- The engine's text can quote data, so it is not sent for another user's query. -->
			<p class="mt-3 text-[11px] text-slate-600 dark:text-slate-300">
				{m.monitoring_query_failed_message_hidden()}
			</p>
		{/if}
	{/if}
</Drawer>

<Modal bind:open={maintainOpen} title={m.monitoring_run_iceberg_maintenance()}>
	{#if maintainTarget}
		<div class="flex flex-col gap-3 text-[12px]">
			<p class="font-mono">
				{maintainTarget.catalog_name}.{maintainTarget.namespace}.{maintainTarget.table_name}
			</p>
			<Checkbox
				label={m.monitoring_optimize_rewrite_small_files()}
				bind:checked={operations.optimize}
			/>
			<Checkbox
				label={m.monitoring_expire_snapshots_time_travel_to_them_stops()}
				bind:checked={operations.expire_snapshots}
			/>
			<Checkbox
				label={m.monitoring_remove_orphan_files_files_no_snapshot_refe()}
				bind:checked={operations.remove_orphan_files}
			/>
			<!-- Retention only applies to expiry and orphan cleanup (#481); the value
			     is kept while the field is hidden. -->
			{#if operations.expire_snapshots || operations.remove_orphan_files}
				<div class="flex flex-col gap-1">
					<Input
						label={m.monitoring_retention_e_g_7d_30d()}
						bind:value={retention}
						class="font-mono"
					/>
					<p class="text-[11px] text-slate-600 dark:text-slate-300">
						{m.monitoring_retention_applies_to()}
					</p>
				</div>
			{/if}
			{#if maintainError}
				<p class="text-danger" role="alert">{maintainError}</p>
			{/if}
		</div>
	{/if}
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (maintainOpen = false)} disabled={maintaining}>
				{m.common_cancel()}
			</Button>
			<Button
				variant="primary"
				loading={maintaining}
				disabled={maintaining}
				onclick={submitMaintenance}
			>
				{m.monitoring_run_maintenance()}
			</Button>
		</div>
	{/snippet}
</Modal>

<ConfirmDialog
	bind:open={dueOpen}
	title={m.maintenance_run_now()}
	resourceName={dueRow ? `${dueRow.catalog_name}.${dueRow.namespace}.${dueRow.table_name}` : ''}
	loadConsequences={loadDueConsequences}
	blocked={dueNothing}
	confirmLabel={m.maintenance_run_now()}
	danger={false}
	onconfirm={runDue}
/>

{#if killing}
	<ConfirmDialog
		bind:open={killOpen}
		title={m.monitoring_kill_this_query()}
		resourceName={killing.sql_first_line || killing.trino_query_id}
		consequences={[
			m.monitoring_kill_consequence_stop({
				query: killing.sql_first_line || killing.trino_query_id,
				engine: engines.find((engine) => engine.id === killEngineId)?.name ?? killEngineId,
				user: killing.user
			}),
			m.monitoring_kill_consequence_undo()
		]}
		confirmLabel={m.monitoring_kill_query()}
		danger
		onconfirm={kill}
	/>
{/if}

<Drawer
	bind:open={editorOpen}
	title={editor
		? `${m.maintenance_title()} · ${editor.namespace}.${editor.table}`
		: m.maintenance_title()}
	size="lg"
	dirty={editorDirty}
	onclose={() => {
		editorDirty = false;
		void loadHealth();
	}}
>
	{#if editor}
		<TableMaintenance
			catalogId={editor.catalogId}
			namespace={editor.namespace}
			table={editor.table}
			readOnly={isReadOnly(editor.catalogId)}
			ondirty={(dirty) => (editorDirty = dirty)}
		/>
	{/if}
</Drawer>
