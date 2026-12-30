<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { untrack } from 'svelte';
	import { createLatest } from '#lib/util/latest.js';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { editor } from '#lib/stores/editor.svelte.js';
	import {
		activeFilterKeys,
		historyQuery,
		parseHistoryFilters,
		withoutAnyFilter,
		withoutFilters,
		type HistoryFilters
	} from '#lib/history/filters.js';
	import { executionLink } from '#lib/history/link.js';
	import { executionOriginLabel } from '#lib/i18n/enumLabel.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { can, canGlobal } from '#lib/authz/can.js';
	import XIcon from '@lucide/svelte/icons/x';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import type { components } from '#lib/api/schema.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import Duration from '#lib/ui/patterns/Duration.svelte';
	import StatementPlan from '#lib/run/StatementPlan.svelte';
	import EngineBadge from '#lib/ui/patterns/EngineBadge.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import StatusBadge from '#lib/ui/patterns/StatusBadge.svelte';
	import ResultsPanel from '#lib/components/ResultsPanel.svelte';
	import { formatBytes } from '#lib/util/size.js';
	import { hasQueryProfile } from '#lib/ui/patterns/kindIcon.js';

	type Execution = components['schemas']['Execution'];
	type QueryStatement = components['schemas']['QueryStatement'];
	type ExecutionDetails = components['schemas']['ExecutionDetails'];
	type Member = components['schemas']['WorkspaceMember'];
	type Target = components['schemas']['WorkspaceTarget'];

	const workspaceId = $derived(workspaceStore.current?.id ?? '');

	// Filters live in the URL so a reload or a shared link restores the view.
	const filters = $derived(parseHistoryFilters(new URL(page.url.href)));
	const status = $derived(filters.status);
	const queueClass = $derived(filters.queueClass);
	const q = $derived(filters.q);
	const from = $derived(filters.from);
	const to = $derived(filters.to);
	const user = $derived(filters.user);
	const engine = $derived(filters.engine);
	const catalog = $derived(filters.catalog);
	// Custom bounds in the URL without a preset still show their fields.
	const rangeValue = $derived(filters.range || (from || to ? 'custom' : ''));

	let searchTimer: ReturnType<typeof setTimeout> | undefined;

	function navigate(url: URL, push = false) {
		// The URL is dynamic (query string), so resolve() cannot type it (#29).
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(url, { replace: !push, reset: false });
	}

	// Filters replace the entry; opening an execution adds one, so Back closes it.
	function setParams(patch: Record<string, string>, push = false) {
		const url = new URL(page.url.href);
		for (const [key, value] of Object.entries(patch)) {
			if (value) url.searchParams.set(key, value);
			else url.searchParams.delete(key);
		}
		navigate(url, push);
	}

	function setParam(key: string, value: string) {
		setParams({ [key]: value });
	}

	function setRange(value: string) {
		// A preset or no range replaces the custom bounds; custom keeps them.
		if (value === 'custom') setParams({ range: 'custom' });
		else setParams({ range: value, from: '', to: '' });
	}

	function clearFilter(key: keyof HistoryFilters) {
		if (key === 'q' && searchTimer) clearTimeout(searchTimer);
		navigate(withoutFilters(new URL(page.url.href), [key]));
	}

	function clearAllFilters() {
		if (searchTimer) clearTimeout(searchTimer);
		navigate(withoutAnyFilter(new URL(page.url.href)));
	}

	function onSearchInput(value: string) {
		if (searchTimer) clearTimeout(searchTimer);
		searchTimer = setTimeout(() => setParam('q', value.trim()), 300);
	}

	// ── Page data ────────────────────────────────────────────────────────
	let items = $state<Execution[]>([]);
	let nextCursor = $state<string | null>(null);
	let loading = $state(false);
	let loadingMore = $state(false);
	let error = $state('');
	let requestSeq = 0;

	const filterKey = $derived(`${workspaceId}|${JSON.stringify(filters)}`);
	// A preset is relative to now: every page of one listing uses the same instant.
	let anchor = new Date();

	$effect(() => {
		const key = filterKey;
		void key;
		if (!workspaceId) return;
		const seq = ++requestSeq;
		anchor = new Date();
		items = [];
		nextCursor = null;
		loading = true;
		error = '';
		// The filters are read by the request, not followed: only the key above and the
		// workspace restart the listing, so opening a row (a new URL, the same filters)
		// keeps the pages already loaded.
		void untrack(() => fetchPage(undefined, seq));
	});

	async function fetchPage(cursor: string | undefined, seq: number) {
		const query = historyQuery(filters, cursor, 50, anchor);
		try {
			const { data, error: readError } = await client.GET('/workspaces/{id}/executions', {
				params: { path: { id: workspaceId }, query }
			});
			if (seq !== requestSeq) return;
			if (readError || !data) {
				throw new Error(apiErrorMessage(readError, m.history_failed_to_load_the_history()));
			}
			items = cursor ? [...items, ...data.data] : data.data;
			nextCursor = data.next_cursor ?? null;
		} catch (e) {
			if (seq === requestSeq) error = apiErrorMessage(e);
		} finally {
			if (seq === requestSeq) {
				loading = false;
				loadingMore = false;
			}
		}
	}

	async function loadMore() {
		if (!nextCursor || loadingMore) return;
		loadingMore = true;
		await fetchPage(nextCursor, requestSeq);
	}

	// ── Filter options (#1207) ───────────────────────────────────────────
	// Names, not ids. Engines and catalogs come from where this workspace can run
	// queries. Members are listed only for who may see other people's runs: the
	// server shows everyone else their own, so a member list would only mislead.
	let members = $state<Member[]>([]);
	let targets = $state<Target[]>([]);
	let optionsError = $state(false);
	let optionsReady = $state(false);
	const optionsLatest = createLatest();
	const canPickUser = $derived(
		can(workspaceStore.current, 'manage_members') || canGlobal(authStore.user, 'view_all_queries')
	);

	$effect(() => {
		const ws = workspaceId;
		const pick = canPickUser;
		if (!ws) return;
		void loadOptions(ws, pick);
	});

	async function loadOptions(ws: string, pick: boolean) {
		const current = optionsLatest.begin();
		optionsError = false;
		optionsReady = false;
		members = [];
		targets = [];
		try {
			const [targetsRead, membersRead] = await Promise.all([
				client.GET('/workspaces/{id}/targets', { params: { path: { id: ws } } }),
				pick ? client.GET('/workspaces/{id}/members', { params: { path: { id: ws } } }) : null
			]);
			if (!current()) return;
			if (!targetsRead.data || (membersRead && !membersRead.data)) throw new Error('options');
			targets = targetsRead.data;
			members = membersRead?.data ?? [];
			optionsReady = true;
		} catch {
			if (current()) optionsError = true;
		}
	}

	type Option = { value: string; label: string };

	// A filter in the URL that is not among the options (a member who left, an engine
	// that was turned off) stays visible and can be cleared, instead of vanishing.
	function withCurrent(options: Option[], value: string): Option[] {
		if (!value || options.some((option) => option.value === value)) return options;
		// Not "unavailable" until the options are known: a link opens with the names
		// still on their way.
		const label =
			optionsReady || optionsError ? m.history_filter_unavailable() : m.common_loading_2();
		return [...options, { value, label }];
	}

	function distinct(options: Option[]): Option[] {
		return options.filter(
			(option, index) => options.findIndex((other) => other.value === option.value) === index
		);
	}

	const userOptions = $derived(
		withCurrent(
			[
				{ value: 'me', label: m.history_me() },
				...members
					.filter((member) => member.user.id !== authStore.user?.id)
					.map((member) => ({ value: member.user.id, label: member.user.name }))
			],
			user
		)
	);
	const engineOptions = $derived(
		withCurrent(
			distinct(targets.map((target) => ({ value: target.engine_id, label: target.engine_name }))),
			engine
		)
	);
	const catalogOptions = $derived(
		withCurrent(
			distinct(targets.map((target) => ({ value: target.catalog_id, label: target.catalog_name }))),
			catalog
		)
	);

	function statusLabel(value: string): string {
		switch (value) {
			case 'running':
				return m.history_running();
			case 'finished':
				return m.history_finished();
			case 'failed':
				return m.history_failed();
			case 'cancelled':
				return m.history_cancelled();
			default:
				return value;
		}
	}

	function rangeLabel(value: string): string {
		switch (value) {
			case '1h':
				return m.history_last_hour();
			case '24h':
				return m.history_last_24_hours();
			case '7d':
				return m.history_last_7_days();
			case 'custom':
				return m.history_custom_range();
			default:
				return m.history_any_time();
		}
	}

	function optionLabel(options: Option[], value: string): string {
		return (
			options.find((option) => option.value === value)?.label ?? m.history_filter_unavailable()
		);
	}

	// What an active filter says on its chip: the field and the name it was given.
	function chipLabel(key: keyof HistoryFilters): string {
		switch (key) {
			case 'status':
				return `${m.history_status()}: ${statusLabel(status)}`;
			case 'queueClass':
				return `${m.history_class()}: ${classLabel(queueClass)}`;
			case 'user':
				return `${m.history_user()}: ${optionLabel(userOptions, user)}`;
			case 'engine':
				return `${m.history_engine()}: ${optionLabel(engineOptions, engine)}`;
			case 'catalog':
				return `${m.history_catalog()}: ${optionLabel(catalogOptions, catalog)}`;
			case 'range':
				return `${m.history_time_range()}: ${rangeLabel(filters.range)}`;
			case 'from':
				return `${m.common_from()}: ${from}`;
			case 'to':
				return `${m.common_to()}: ${to}`;
			default:
				return `${m.history_sql_contains()}: ${q}`;
		}
	}

	const activeKeys = $derived(activeFilterKeys(filters));

	// ── Detail drawer ────────────────────────────────────────────────────
	let selected = $state<Execution | null>(null);
	let drawerOpen = $state(false);
	let statements = $state<QueryStatement[]>([]);
	let statementsLoading = $state(false);
	let statementsError = $state('');
	let details = $state<ExecutionDetails | null>(null);
	let resultsOpen = $state(false);
	let resultsPosition = $state<number | undefined>(undefined);

	function profileFor(position: number) {
		return details?.statements.find((s) => s.position === position)?.profile ?? null;
	}

	// The id of a statement on its engine: without one it never reached it.
	function engineQueryFor(position: number): string | null {
		return details?.statements.find((s) => s.position === position)?.engine_query_id ?? null;
	}

	function inputKey(input: { catalog?: string; schema?: string; table?: string }): string {
		return `${input.catalog ?? ''}.${input.schema ?? ''}.${input.table ?? ''}`;
	}

	// ?execution=<id> names the execution whose details are open, so a link from
	// Monitoring, a reload and Back all show the same thing (#1233). The run is
	// read by id: it need not be on the first page of the list.
	const executionParam = $derived(page.url.searchParams.get('execution') ?? '');
	let linkState = $state<'idle' | 'loading' | 'missing' | 'error'>('idle');
	let linkError = $state('');
	const linkLatest = createLatest();
	// The requests of the details drawer: only the open execution's may write.
	const drawerLatest = createLatest();

	$effect(() => {
		const id = executionParam;
		const ws = workspaceId;
		if (!id) {
			linkLatest.cancel();
			linkState = 'idle';
			// Back to a URL without an execution closes the details that were open.
			if (untrack(() => drawerOpen)) drawerOpen = false;
			return;
		}
		if (!ws) return;
		// The URL names another execution than the one open: retire that one, so
		// its details never sit above the lookup of the new one.
		if (untrack(() => selected && selected.id !== id)) {
			drawerLatest.cancel();
			selected = null;
			drawerOpen = false;
		}
		// The row that was clicked is already open: only a link needs a lookup.
		if (untrack(() => selected?.id === id)) return;
		void openLinked(id, ws);
	});

	async function openLinked(id: string, ws: string) {
		const current = linkLatest.begin();
		linkState = 'loading';
		linkError = '';
		const known = untrack(() => items.find((item) => item.id === id));
		try {
			let execution = known;
			if (!execution) {
				const {
					data,
					error: readError,
					response
				} = await client.GET('/workspaces/{id}/executions/{execution_id}', {
					params: { path: { id: ws, execution_id: id } }
				});
				if (!current()) return;
				if (response?.status === 404 || response?.status === 403) {
					linkState = 'missing';
					return;
				}
				if (readError || !data) throw new Error(apiErrorMessage(readError, ''));
				execution = data;
			}
			linkState = 'idle';
			void openDetails(execution);
		} catch (e) {
			if (!current()) return;
			linkState = 'error';
			linkError = apiErrorMessage(e);
		}
	}

	function clearLink() {
		linkState = 'idle';
		if (executionParam) setParam('execution', '');
	}

	async function openDetails(execution: Execution) {
		// A row chosen now supersedes a link lookup still in flight, and what the
		// link said (missing, failed) no longer applies to it.
		linkLatest.cancel();
		linkState = 'idle';
		linkError = '';
		const current = drawerLatest.begin();
		// The address names the workspace too, so it can be shared as it is. Opening
		// adds an entry, so Back closes the details.
		if (executionParam !== execution.id) {
			setParams({ ws: workspaceId, execution: execution.id }, true);
		} else if (page.url.searchParams.get('ws') !== workspaceId) {
			setParam('ws', workspaceId);
		}
		selected = execution;
		drawerOpen = true;
		statements = [];
		statementsError = '';
		statementsLoading = true;
		details = null;
		// The profile is best effort: a direct engine, or a Trino query the
		// coordinator already forgot, leaves it null and the list still loads.
		void client
			.GET('/workspaces/{id}/executions/{execution_id}/details', {
				params: { path: { id: workspaceId, execution_id: execution.id } }
			})
			.then(({ data }) => {
				if (data && current()) details = data;
			})
			.catch(() => {});
		try {
			const { data, error: readError } = await client.GET(
				'/workspaces/{id}/executions/{execution_id}/statements',
				{ params: { path: { id: workspaceId, execution_id: execution.id } } }
			);
			if (!current()) return;
			if (readError || !data) {
				throw new Error(apiErrorMessage(readError, m.history_failed_to_load_the_statements()));
			}
			statements = data;
		} catch (e) {
			if (current()) statementsError = apiErrorMessage(e);
		} finally {
			if (current()) statementsLoading = false;
		}
	}

	function firstLine(sql: string): string {
		return sql.trim().split('\n')[0]?.slice(0, 60) || m.history_untitled();
	}

	function classLabel(value?: string | null): string {
		switch (value) {
			case 'interactive':
				return m.workload_class_interactive();
			case 'heavy':
				return m.workload_class_heavy();
			case 'background':
				return m.workload_class_background();
			default:
				return m.workload_no_class();
		}
	}

	function openInEditor(run: boolean) {
		if (!selected) return;
		const target = selected.target;
		const name = `History · ${firstLine(selected.sql)}`;
		if (run) {
			if (!target?.binding_id) {
				toasts.error(m.history_this_execution_has_no_target_to_re_run_on());
				return;
			}
			editor.openExecution({
				name,
				sql: selected.sql,
				bindingId: target.binding_id,
				schema: target.schema ?? ''
			});
		} else {
			editor.addTab({
				name,
				sql: selected.sql,
				bindingId: target?.binding_id ?? '',
				schema: target?.schema ?? ''
			});
		}
		void goto(resolve('sql'));
	}

	// ── Cancel (#405) ────────────────────────────────────────────────────
	// Any workspace member may cancel a running execution, the same request the
	// workbench makes. Only a running one offers it.
	let cancelling = $state<Execution | null>(null);
	let cancelOpen = $state(false);

	function askCancel(execution: Execution) {
		cancelling = execution;
		cancelOpen = true;
	}

	async function cancelExecution() {
		const target = cancelling;
		if (!target) return;
		const { data, error: cancelError } = await client.POST(
			'/workspaces/{id}/executions/{execution_id}/cancel',
			{ params: { path: { id: workspaceId, execution_id: target.id } } }
		);
		// ConfirmDialog renders a thrown API error through the catalog (FD7).
		if (cancelError || !data) throw cancelError ?? new Error(m.error_cancel_failed());
		items = items.map((item) => (item.id === data.id ? data : item));
		if (selected?.id === data.id) selected = data;
		// A run that ended while the dialog was open comes back as it ended.
		if (data.status === 'cancelled') toasts.success(m.history_execution_cancelled());
		else toasts.show(m.history_execution_already_ended());
	}

	function showResults(position: number) {
		resultsPosition = position;
		resultsOpen = true;
	}
</script>

<div class="flex-1 overflow-y-auto p-7">
	<!-- Lists and tables use the full width (#468). -->
	<div class="w-full">
		<div class="mb-5 flex flex-wrap items-end justify-between gap-3">
			<div>
				<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.history_query_history()}</h1>
				<p class="mt-1 text-[13px] text-text-muted">
					{m.history_every_execution_in_this_workspace_searchab()}
				</p>
			</div>
		</div>

		<div
			class="mb-4 flex flex-wrap items-end gap-3 rounded-lg border border-border bg-bg-panel p-3"
		>
			<label class="flex flex-col gap-1 text-[11px] font-medium text-text-muted">
				<span>{m.history_status()}</span>
				<select
					aria-label={m.history_status()}
					value={status}
					onchange={(e) => setParam('status', (e.currentTarget as HTMLSelectElement).value)}
					class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
				>
					<option value="">{m.history_all()}</option>
					<option value="running">{m.history_running()}</option>
					<option value="finished">{m.history_finished()}</option>
					<option value="failed">{m.history_failed()}</option>
					<option value="cancelled">{m.history_cancelled()}</option>
				</select>
			</label>
			<label class="flex flex-col gap-1 text-[11px] font-medium text-text-muted">
				<span>{m.history_class()}</span>
				<select
					aria-label={m.history_class()}
					value={queueClass}
					onchange={(e) => setParam('class', (e.currentTarget as HTMLSelectElement).value)}
					class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
				>
					<option value="">{m.history_all()}</option>
					<option value="interactive">{m.workload_class_interactive()}</option>
					<option value="heavy">{m.workload_class_heavy()}</option>
					<option value="background">{m.workload_class_background()}</option>
				</select>
			</label>
			<label class="flex flex-col gap-1 text-[11px] font-medium text-text-muted">
				<span>{m.history_user()}</span>
				<select
					aria-label={m.history_user()}
					value={user}
					onchange={(e) => setParam('user', (e.currentTarget as HTMLSelectElement).value)}
					class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
				>
					<option value="">{m.history_everyone()}</option>
					{#each userOptions as option (option.value)}
						<option value={option.value}>{option.label}</option>
					{/each}
				</select>
			</label>
			<label class="flex flex-col gap-1 text-[11px] font-medium text-text-muted">
				<span>{m.history_engine()}</span>
				<select
					aria-label={m.history_engine()}
					value={engine}
					onchange={(e) => setParam('engine', (e.currentTarget as HTMLSelectElement).value)}
					class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
				>
					<option value="">{m.history_all()}</option>
					{#each engineOptions as option (option.value)}
						<option value={option.value}>{option.label}</option>
					{/each}
				</select>
			</label>
			<label class="flex flex-col gap-1 text-[11px] font-medium text-text-muted">
				<span>{m.history_catalog()}</span>
				<select
					aria-label={m.history_catalog()}
					value={catalog}
					onchange={(e) => setParam('catalog', (e.currentTarget as HTMLSelectElement).value)}
					class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
				>
					<option value="">{m.history_all()}</option>
					{#each catalogOptions as option (option.value)}
						<option value={option.value}>{option.label}</option>
					{/each}
				</select>
			</label>
			<label class="flex flex-col gap-1 text-[11px] font-medium text-text-muted">
				<span>{m.history_time_range()}</span>
				<select
					aria-label={m.history_time_range()}
					value={rangeValue}
					onchange={(e) => setRange((e.currentTarget as HTMLSelectElement).value)}
					class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
				>
					<option value="">{m.history_any_time()}</option>
					<option value="1h">{m.history_last_hour()}</option>
					<option value="24h">{m.history_last_24_hours()}</option>
					<option value="7d">{m.history_last_7_days()}</option>
					<option value="custom">{m.history_custom_range()}</option>
				</select>
			</label>
			{#if rangeValue === 'custom'}
				<label class="flex flex-col gap-1 text-[11px] font-medium text-text-muted">
					<span>{m.common_from()}</span>
					<input
						type="datetime-local"
						aria-label={m.common_from()}
						value={from}
						onchange={(e) => setParam('from', (e.currentTarget as HTMLInputElement).value)}
						class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
					/>
				</label>
				<label class="flex flex-col gap-1 text-[11px] font-medium text-text-muted">
					<span>{m.common_to()}</span>
					<input
						type="datetime-local"
						aria-label={m.common_to()}
						value={to}
						onchange={(e) => setParam('to', (e.currentTarget as HTMLInputElement).value)}
						class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
					/>
				</label>
			{/if}
			<label
				class="flex min-w-[220px] flex-1 flex-col gap-1 text-[11px] font-medium text-text-muted"
			>
				<span>{m.history_sql_contains()}</span>
				<input
					type="search"
					aria-label={m.history_sql_contains()}
					placeholder={m.history_orders_revenue()}
					value={q}
					oninput={(e) => onSearchInput((e.currentTarget as HTMLInputElement).value)}
					class="rounded border border-border bg-bg-panel px-2 py-1 text-xs text-text-main"
				/>
			</label>
		</div>

		{#if optionsError}
			<p class="mb-3 flex items-center gap-2 text-[11px] text-text-muted" role="status">
				{m.history_filter_options_failed()}
				<button
					type="button"
					class="font-semibold text-primary underline"
					onclick={() => void loadOptions(workspaceId, canPickUser)}
				>
					{m.common_retry()}
				</button>
			</p>
		{/if}

		{#if activeKeys.length > 0}
			<div
				class="mb-4 flex flex-wrap items-center gap-2"
				role="group"
				aria-label={m.history_active_filters()}
			>
				{#each activeKeys as key (key)}
					<span
						class="inline-flex items-center gap-1 rounded-full border border-border bg-bg-toolbar py-0.5 pl-2.5 pr-1 text-[11px] text-text-main"
					>
						{chipLabel(key)}
						<button
							type="button"
							class="rounded-full p-0.5 text-text-muted hover:bg-bg-panel hover:text-text-main"
							aria-label={m.history_remove_filter({ filter: chipLabel(key) })}
							onclick={() => clearFilter(key)}
						>
							<XIcon class="h-3 w-3" aria-hidden="true" />
						</button>
					</span>
				{/each}
				<Button size="sm" variant="secondary" onclick={clearAllFilters}>
					{m.history_clear_filters()}
				</Button>
			</div>
		{/if}

		{#if linkState === 'missing'}
			<div class="mb-4 rounded-lg border border-border bg-bg-panel">
				<EmptyState
					title={m.history_execution_not_found()}
					description={m.history_execution_not_found_description()}
				>
					<Button onclick={clearLink}>{m.history_show_all_executions()}</Button>
				</EmptyState>
			</div>
		{:else if linkState === 'error'}
			<div class="mb-4 rounded-lg border border-border bg-bg-panel">
				<ErrorState
					title={m.history_execution_could_not_load()}
					message={linkError}
					onretry={() => void openLinked(executionParam, workspaceId)}
				/>
			</div>
		{/if}

		<div class="rounded-lg border border-border bg-bg-panel">
			{#if loading}
				<div class="space-y-2 p-4" role="status" aria-label={m.history_loading_history()}>
					<Skeleton class="h-5 w-full" />
					<Skeleton class="h-5 w-5/6" />
					<Skeleton class="h-5 w-4/5" />
				</div>
			{:else if error}
				<ErrorState
					title={m.history_could_not_load_the_history()}
					message={error}
					onretry={() => {
						const seq = ++requestSeq;
						anchor = new Date();
						loading = true;
						void fetchPage(undefined, seq);
					}}
				/>
			{:else if items.length === 0}
				<EmptyState
					title={m.history_no_executions()}
					description={m.history_no_execution_matches_these_filters_run()}
				/>
			{:else}
				<div class="overflow-x-auto">
					<table class="w-full text-left text-xs">
						<thead>
							<tr
								class="border-b border-border bg-bg-toolbar text-[10px] uppercase tracking-wide text-text-muted"
							>
								<th class="px-3 py-2 font-semibold">{m.history_status()}</th>
								<th class="px-3 py-2 font-semibold">{m.history_class()}</th>
								<th class="px-3 py-2 font-semibold">{m.history_started_2()}</th>
								<th class="px-3 py-2 font-semibold">{m.history_duration()}</th>
								<th class="px-3 py-2 font-semibold">{m.history_queue_wait()}</th>
								<th class="px-3 py-2 text-right font-semibold">{m.history_rows()}</th>
								<th class="px-3 py-2 font-semibold">{m.history_user()}</th>
								<th class="px-3 py-2 font-semibold">{m.history_origin()}</th>
								<th class="px-3 py-2 font-semibold">{m.history_engine()}</th>
								<th class="px-3 py-2 font-semibold">SQL</th>
								<th class="px-3 py-2 font-semibold">
									<span class="sr-only">{m.history_actions()}</span>
								</th>
							</tr>
						</thead>
						<tbody>
							{#each items as execution (execution.id)}
								<tr
									class="cursor-pointer border-b border-border last:border-b-0 hover:bg-bg-toolbar"
									tabindex="0"
									onclick={() => openDetails(execution)}
									onkeydown={(e) => {
										if (e.key === 'Enter' || e.key === ' ') {
											e.preventDefault();
											openDetails(execution);
										}
									}}
								>
									<td class="px-3 py-2">
										<StatusBadge kind="execution" status={execution.status} />
									</td>
									<td class="px-3 py-2">
										{#if execution.queue}
											<span class="text-text-muted">{classLabel(execution.queue.class)}</span>
										{:else}
											<span class="text-text-muted">—</span>
										{/if}
									</td>
									<td class="whitespace-nowrap px-3 py-2 text-text-muted">
										{#if execution.started_at}
											<RelativeTime at={execution.started_at} />
										{:else}
											—
										{/if}
									</td>
									<td class="px-3 py-2">
										{#if execution.duration_ms != null}
											<Duration ms={execution.duration_ms} />
										{:else}
											<span class="text-text-muted">—</span>
										{/if}
									</td>
									<td class="whitespace-nowrap px-3 py-2 text-text-muted">
										{#if execution.queue && execution.queue.wait_ms > 0}
											<Duration ms={execution.queue.wait_ms} />
										{:else}
											—
										{/if}
									</td>
									<td class="px-3 py-2 text-right font-mono text-text-muted">
										{execution.rows_returned?.toLocaleString() ?? '—'}
									</td>
									<td class="px-3 py-2 text-text-muted">{execution.user_name ?? '—'}</td>
									<td class="px-3 py-2 text-text-muted">
										{executionOriginLabel(execution.origin) || '—'}
									</td>
									<td class="px-3 py-2">
										{#if execution.target?.engine_name && execution.target.engine_kind}
											<span class="flex flex-col gap-0.5">
												<EngineBadge
													engine={{
														name: execution.target.engine_name,
														kind: execution.target.engine_kind
													}}
												/>
												<span class="text-[10px] text-text-muted">
													{execution.target.catalog_name}{execution.target.schema
														? `.${execution.target.schema}`
														: ''}
												</span>
											</span>
										{:else}
											<span class="text-text-muted">—</span>
										{/if}
									</td>
									<td class="max-w-[360px] px-3 py-2">
										<span
											class="block overflow-hidden text-ellipsis whitespace-nowrap font-mono text-[11px]"
										>
											{firstLine(execution.sql)}
										</span>
									</td>
									<td class="px-3 py-2 text-right">
										{#if execution.status === 'running'}
											<!-- The row opens the details on click, Enter and Space: the
											     action keeps its events to itself. -->
											<button
												type="button"
												class="rounded border border-border px-2 py-0.5 text-[11px] font-semibold text-text-muted hover:border-danger hover:text-danger"
												aria-label={m.history_cancel_execution_named({
													sql: firstLine(execution.sql)
												})}
												onclick={(e) => {
													e.stopPropagation();
													askCancel(execution);
												}}
												onkeydown={(e) => e.stopPropagation()}
											>
												{m.common_cancel()}
											</button>
										{/if}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
				{#if nextCursor}
					<div class="flex justify-center border-t border-border p-3">
						<Button variant="secondary" size="sm" disabled={loadingMore} onclick={loadMore}>
							{loadingMore ? m.common_loading_2() : m.datatable_load_more()}
						</Button>
					</div>
				{/if}
			{/if}
		</div>
	</div>
</div>

<Drawer
	size="lg"
	bind:open={drawerOpen}
	title={m.history_execution_details()}
	onclose={() => {
		// Only the execution that was open takes its parameter with it: the URL
		// may already name another one.
		if (executionParam && executionParam === selected?.id) setParam('execution', '');
		drawerLatest.cancel();
		selected = null;
	}}
>
	{#if selected}
		<div class="flex flex-col gap-4 p-5">
			<div class="flex flex-wrap items-center gap-2 text-xs text-text-muted">
				<StatusBadge kind="execution" status={selected.status} />
				{#if selected.user_name}<span>{m.history_by()} {selected.user_name}</span>{/if}
				{#if selected.origin}
					<span>{m.history_origin()}: {executionOriginLabel(selected.origin)}</span>
				{/if}
				{#if selected.started_at}
					<span>{m.history_started()} <RelativeTime at={selected.started_at} /></span>
				{/if}
				{#if selected.duration_ms != null}
					<Duration ms={selected.duration_ms} />
				{/if}
				{#if selected.rows_returned != null}
					<span>
						{plural(selected.rows_returned, m.history_row_count_one, m.history_row_count_other)}
					</span>
				{/if}
			</div>

			{#if selected.target?.engine_name && selected.target.engine_kind}
				<div
					class="rounded-md border border-border bg-bg-toolbar px-3 py-2 text-[11px] text-text-muted"
				>
					{m.common_ran_on()}
					<span class="font-medium text-text-main">{selected.target.engine_name}</span> ·
					<span class="font-mono">
						{selected.target.catalog_name}{selected.target.schema
							? `.${selected.target.schema}`
							: ''}
					</span>
					{#if selected.target.read_only}<Badge tone="warning">{m.common_read_only()}</Badge>{/if}
				</div>
			{/if}

			{#if details}
				{#if details.timeline.queue_wait_ms != null || details.timeline.engine_queued_ms != null || details.timeline.planning_ms != null || details.timeline.execution_ms != null}
					<div class="rounded-md border border-border bg-bg-toolbar px-3 py-2">
						<h3 class="mb-1 text-[10px] font-bold uppercase tracking-wide text-text-muted">
							{m.execution_details_timeline()}
						</h3>
						<div class="flex flex-wrap gap-x-4 gap-y-1 text-[11px] text-text-muted">
							{#if details.timeline.queue_wait_ms != null}
								<span>
									{m.execution_details_queue_wait()}:
									<span class="font-mono text-text-main">
										<Duration ms={details.timeline.queue_wait_ms} />
									</span>
								</span>
							{/if}
							{#if details.timeline.engine_queued_ms != null}
								<span>
									{m.execution_details_engine_queued()}:
									<span class="font-mono text-text-main">
										<Duration ms={details.timeline.engine_queued_ms} />
									</span>
								</span>
							{/if}
							{#if details.timeline.planning_ms != null}
								<span>
									{m.execution_details_planning()}:
									<span class="font-mono text-text-main">
										<Duration ms={details.timeline.planning_ms} />
									</span>
								</span>
							{/if}
							{#if details.timeline.execution_ms != null}
								<span>
									{m.execution_details_execution()}:
									<span class="font-mono text-text-main">
										<Duration ms={details.timeline.execution_ms} />
									</span>
								</span>
							{/if}
							{#if details.timeline.total_ms != null}
								<span>
									{m.execution_details_total()}:
									<span class="font-mono text-text-main">
										<Duration ms={details.timeline.total_ms} />
									</span>
								</span>
							{/if}
						</div>
					</div>
				{/if}
				{#if !hasQueryProfile(details.engine_kind)}
					<Badge tone="neutral">{m.execution_details_direct_engine()}</Badge>
				{/if}
			{/if}

			<CodeBlock code={selected.sql} language="sql" maxHeight="240px" />

			<div class="flex flex-wrap items-center gap-2">
				<Button variant="secondary" size="sm" onclick={() => openInEditor(false)}>
					{m.history_open_in_editor()}
				</Button>
				<Button
					variant="primary"
					size="sm"
					disabled={!selected.target?.binding_id}
					onclick={() => openInEditor(true)}
				>
					{m.history_re_run()}
				</Button>
				<CopyButton
					value={executionLink(page.url.origin, workspaceId, selected.id)}
					text={m.copybutton_copy({ label: m.history_execution_link() })}
					size="sm"
				/>
				{#if selected.status === 'running'}
					<Button
						variant="danger"
						size="sm"
						class="ml-auto"
						onclick={() => selected && askCancel(selected)}
					>
						{m.history_cancel_execution()}
					</Button>
				{/if}
			</div>

			<div>
				<h3 class="mb-2 text-[10px] font-bold uppercase tracking-wide text-text-muted">
					{m.history_statements()}
				</h3>
				{#if statementsLoading}
					<div class="space-y-2" role="status" aria-label={m.history_loading_statements()}>
						<Skeleton class="h-4 w-full" />
						<Skeleton class="h-4 w-2/3" />
					</div>
				{:else if statementsError}
					<ErrorState title={m.history_could_not_load_statements()} message={statementsError} />
				{:else if statements.length === 0}
					<p class="text-[12px] text-text-muted">{m.history_no_statements_recorded()}</p>
				{:else}
					<div class="flex flex-col gap-2">
						{#each statements as statement (statement.id)}
							{@const profile = profileFor(statement.position)}
							<div class="rounded-md border border-border px-3 py-2">
								<div class="flex flex-wrap items-center gap-2 text-[11px] text-text-muted">
									<span class="font-semibold text-text-main">#{statement.position}</span>
									<StatusBadge kind="statement" status={statement.status} />
									{#if statement.duration_ms != null}
										<Duration ms={statement.duration_ms} />
									{/if}
									{#if statement.rows_returned != null}
										<span>
											{plural(
												statement.rows_returned,
												m.history_row_count_one,
												m.history_row_count_other
											)}
										</span>
									{/if}
									{#if statement.truncated}
										<Badge tone="warning">{m.history_truncated()}</Badge>
									{/if}
									{#if (statement.result_sets?.length ?? 0) > 0}
										<button
											type="button"
											class="ml-auto rounded px-1.5 py-0.5 text-primary hover:bg-bg-toolbar"
											onclick={() => showResults(statement.position)}
										>
											{m.history_results()}
										</button>
									{/if}
								</div>
								{#if statement.error_code || statement.error_message}
									<div class="mt-1">
										<ErrorPanel
											error={{
												code: statement.error_code ?? 'internal',
												message: statement.error_message ?? undefined,
												error_native: statement.error_native ?? undefined
											}}
											scope="statement"
										/>
									</div>
								{/if}
								{#if profile}
									<dl class="mt-1 flex flex-wrap gap-x-4 gap-y-0.5 text-[11px] text-text-muted">
										{#if profile.cpu_ms != null}
											<div>
												{m.execution_details_cpu()}:
												<span class="font-mono text-text-main">
													<Duration ms={profile.cpu_ms} />
												</span>
											</div>
										{/if}
										{#if profile.peak_memory_bytes != null}
											<div>
												{m.execution_details_peak_memory()}:
												<span class="font-mono text-text-main">
													{formatBytes(profile.peak_memory_bytes)}
												</span>
											</div>
										{/if}
										{#if profile.spilled_bytes != null}
											<div>
												{m.execution_details_spilled()}:
												<span class="font-mono text-text-main">
													{formatBytes(profile.spilled_bytes)}
												</span>
											</div>
										{/if}
										{#if profile.input_bytes != null}
											<div>
												{m.execution_details_input()}:
												<span class="font-mono text-text-main">
													{formatBytes(profile.input_bytes)}
													{profile.input_rows != null
														? ` · ${profile.input_rows.toLocaleString()}`
														: ''}
												</span>
											</div>
										{/if}
										{#if profile.output_bytes != null}
											<div>
												{m.execution_details_output()}:
												<span class="font-mono text-text-main">
													{formatBytes(profile.output_bytes)}
													{profile.output_rows != null
														? ` · ${profile.output_rows.toLocaleString()}`
														: ''}
												</span>
											</div>
										{/if}
									</dl>
									{#if profile.inputs?.length}
										<ul class="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] text-text-muted">
											{#each profile.inputs as input (inputKey(input))}
												<li class="font-mono">
													{[input.catalog, input.schema, input.table].filter(Boolean).join('.')}
													{input.input_bytes != null ? ` · ${formatBytes(input.input_bytes)}` : ''}
												</li>
											{/each}
										</ul>
									{/if}
								{/if}
								{#if details && hasQueryProfile(details.engine_kind) && engineQueryFor(statement.position)}
									<StatementPlan
										{workspaceId}
										executionId={selected.id}
										position={statement.position}
									/>
								{/if}
								<p
									class="mt-1 overflow-hidden text-ellipsis whitespace-nowrap font-mono text-[11px] text-text-muted"
								>
									{firstLine(statement.sql)}
								</p>
							</div>
						{/each}
					</div>
				{/if}
			</div>
		</div>
	{/if}
</Drawer>

{#if selected}
	<Modal bind:open={resultsOpen} title={m.common_results()} size="xl" flush>
		<ResultsPanel
			executionId={selected.id}
			execution={selected}
			enabled={true}
			initialPosition={resultsPosition}
			onopen={() => openInEditor(false)}
			onrunagain={selected.target?.binding_id ? () => openInEditor(true) : undefined}
		/>
	</Modal>
{/if}

{#if cancelling}
	<ConfirmDialog
		bind:open={cancelOpen}
		title={m.history_cancel_this_execution()}
		resourceName={firstLine(cancelling.sql)}
		consequences={[m.history_cancel_consequence_engine(), m.history_cancel_consequence_results()]}
		confirmLabel={m.history_cancel_execution()}
		danger
		onconfirm={cancelExecution}
	/>
{/if}
