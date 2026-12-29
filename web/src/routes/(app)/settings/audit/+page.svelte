<script lang="ts">
	import { outcomeLabel } from '#lib/i18n/enumLabel.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { withParams } from '#lib/util/urlParams.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { canGlobal } from '#lib/authz/can.js';
	import {
		downloadAuditCsv,
		listAuditActions,
		listAuditEvents,
		resolveAudit,
		type AuditEvent,
		type AuditFilters
	} from '#lib/audit/client.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import ResourcePicker from '#lib/ui/patterns/ResourcePicker.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	type Names = {
		users: Record<string, { name: string; email?: string }>;
		workspaces: Record<string, { name: string }>;
		connections: Record<string, { name: string }>;
		catalogs: Record<string, { name: string }>;
	};

	const ranges = [
		{ value: '1h', label: m.monitoring_last_hour() },
		{ value: '24h', label: m.monitoring_last_24_hours() },
		{ value: '7d', label: m.settings_audit_last_7_days() },
		{ value: '30d', label: m.settings_audit_last_30_days() }
	];

	const DEFAULT_RANGE = '7d';
	// A window the page does not offer reads as the default.
	const rangeFrom = (value: string | null) =>
		ranges.some((option) => option.value === value) ? (value as string) : DEFAULT_RANGE;
	// Bounded, so a link cannot carry a novel in an identifier: one longer than
	// this is not written to the URL and reads as none from it.
	const ID_MAX = 128;
	const idFrom = (value: string | null) => (value && value.length <= ID_MAX ? value : '');

	let range = $state(DEFAULT_RANGE);
	let actorId = $state('');
	let action = $state('');
	let resourceType = $state('');
	let resourceId = $state('');
	let outcome = $state('');
	let requestId = $state('');
	let actions = $state<string[]>([]);
	let events = $state<AuditEvent[]>([]);
	let names = $state<Names>({ users: {}, workspaces: {}, connections: {}, catalogs: {} });
	let nextCursor = $state<string | null>(null);
	let loading = $state(true);
	let loadingMore = $state(false);
	let error = $state('');
	let selected = $state<AuditEvent | null>(null);
	let drawerOpen = $state(false);

	const isAdmin = $derived(canGlobal(authStore.user, 'view_all_audit'));

	function rangeMs(value: string): number {
		switch (value) {
			case '1h':
				return 3600_000;
			case '24h':
				return 24 * 3600_000;
			case '30d':
				return 30 * 24 * 3600_000;
			default:
				return 7 * 24 * 3600_000;
		}
	}

	function filters(cursor?: string): AuditFilters {
		return {
			from: new Date(Date.now() - rangeMs(range)).toISOString(),
			actorId: actorId.trim() || undefined,
			action: action || undefined,
			resourceType: resourceType.trim() || undefined,
			resourceId: resourceId.trim() || undefined,
			outcome: outcome || undefined,
			requestId: requestId.trim() || undefined,
			limit: 50,
			cursor
		};
	}

	// The filters in the URL; the other parameters (such as ws) stay (#1235).
	// It writes what the table on screen was loaded with, never what is being
	// typed since.
	function syncUrl() {
		const target = withParams(page.url, {
			// The default window is not written, so a bare URL stays bare.
			range: applied.range === DEFAULT_RANGE ? '' : applied.range,
			actor_id: isAdmin ? applied.actorId : '',
			request_id: applied.requestId,
			resource_type: applied.resourceType,
			resource_id: applied.resourceId,
			action: applied.action,
			outcome: applied.outcome
		});
		// The pathname is the current one, so resolve() cannot type it.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(target, { replace: true, reset: false });
	}

	async function resolveNames(items: AuditEvent[]) {
		const unique = (values: (string | null | undefined)[]) => [
			...new Set(values.filter((value): value is string => !!value))
		];
		const users = unique(items.map((item) => item.actor_id));
		const workspaces = unique(items.map((item) => item.workspace_id));
		const connections = unique(
			items.filter((item) => item.resource_type === 'connection').map((item) => item.resource_id)
		);
		const catalogs = unique(
			items.filter((item) => item.resource_type === 'catalog').map((item) => item.resource_id)
		);
		if (!users.length && !workspaces.length && !connections.length && !catalogs.length) return;
		try {
			const resolved = await resolveAudit({ users, workspaces, connections, catalogs });
			names = {
				users: { ...names.users, ...(resolved.users ?? {}) },
				workspaces: { ...names.workspaces, ...(resolved.workspaces ?? {}) },
				connections: { ...names.connections, ...(resolved.connections ?? {}) },
				catalogs: { ...names.catalogs, ...(resolved.catalogs ?? {}) }
			};
		} catch {
			// Names are a convenience; raw ids remain visible.
		}
	}

	// The filters the table on screen was loaded with. The URL is compared with
	// these, not with the fields, which may hold edits nobody submitted.
	let applied = {
		range: DEFAULT_RANGE,
		actorId: '',
		requestId: '',
		resourceType: '',
		resourceId: '',
		action: '',
		outcome: ''
	};
	// A load or a page of more results answers only for the filters that asked.
	const loadLatest = createLatest();
	const moreLatest = createLatest();

	async function load() {
		const current = loadLatest.begin();
		moreLatest.cancel();
		applied = {
			range,
			actorId: idFrom(actorId.trim()),
			requestId: idFrom(requestId.trim()),
			resourceType,
			resourceId,
			action,
			outcome
		};
		loading = true;
		loadingMore = false;
		error = '';
		try {
			const result = await listAuditEvents(filters());
			if (!current()) return;
			events = result.items;
			nextCursor = result.next_cursor ?? null;
			syncUrl();
			await resolveNames(result.items);
		} catch (e) {
			if (current()) error = apiErrorMessage(e);
		} finally {
			if (current()) loading = false;
		}
	}

	async function loadMore() {
		if (!nextCursor) return;
		const current = moreLatest.begin();
		loadingMore = true;
		try {
			const result = await listAuditEvents(filters(nextCursor));
			if (!current()) return;
			events = [...events, ...result.items];
			nextCursor = result.next_cursor ?? null;
			await resolveNames(result.items);
		} catch (e) {
			if (current()) toasts.error(apiErrorMessage(e));
		} finally {
			if (current()) loadingMore = false;
		}
	}

	async function exportCsv() {
		try {
			const blob = await downloadAuditCsv(filters());
			const url = URL.createObjectURL(blob);
			const link = document.createElement('a');
			link.href = url;
			link.download = 'audit-events.csv';
			link.click();
			URL.revokeObjectURL(url);
		} catch (e) {
			toasts.error(apiErrorMessage(e));
		}
	}

	function openEvent(event: AuditEvent) {
		selected = event;
		drawerOpen = true;
	}

	// The actor filter takes an id, so an admin sees the id of every actor whose
	// name is shown; where only the id is shown there is nothing more to add.
	function showActorId(event: AuditEvent): boolean {
		return isAdmin && !!event.actor_id && !!names.users[event.actor_id];
	}

	function actorLabel(event: AuditEvent): string {
		if (event.actor_id && names.users[event.actor_id]) return names.users[event.actor_id].name;
		return event.actor_id ?? event.actor_kind;
	}

	function workspaceLabel(event: AuditEvent): string {
		if (event.workspace_id && names.workspaces[event.workspace_id]) {
			return names.workspaces[event.workspace_id].name;
		}
		return event.workspace_id ?? '';
	}

	function resourceLabel(event: AuditEvent): string {
		if (!event.resource_id) return event.resource_type;
		const map =
			event.resource_type === 'connection'
				? names.connections
				: event.resource_type === 'catalog'
					? names.catalogs
					: {};
		const name = map[event.resource_id]?.name;
		return name
			? `${event.resource_type} · ${name}`
			: `${event.resource_type} · ${event.resource_id}`;
	}

	function outcomeTone(value: string): 'success' | 'danger' | 'warning' {
		return value === 'allowed' ? 'success' : value === 'denied' ? 'danger' : 'warning';
	}

	// The filters follow the URL after the first load: a link or Back to another
	// audit URL shows that URL's filters and events (#1235). The URL a search
	// writes already matches the filters, so it starts nothing.
	let mounted = false;
	$effect(() => {
		const params = page.url.searchParams;
		const next = {
			range: rangeFrom(params.get('range')),
			actorId: isAdmin ? idFrom(params.get('actor_id')) : '',
			requestId: idFrom(params.get('request_id')),
			resourceType: params.get('resource_type') ?? '',
			resourceId: params.get('resource_id') ?? '',
			action: params.get('action') ?? '',
			outcome: params.get('outcome') ?? ''
		};
		untrack(() => {
			if (!mounted) return;
			if (
				next.range === applied.range &&
				next.actorId === applied.actorId &&
				next.requestId === applied.requestId &&
				next.resourceType === applied.resourceType &&
				next.resourceId === applied.resourceId &&
				next.action === applied.action &&
				next.outcome === applied.outcome
			)
				return;
			range = next.range;
			actorId = next.actorId;
			requestId = next.requestId;
			resourceType = next.resourceType;
			resourceId = next.resourceId;
			action = next.action;
			outcome = next.outcome;
			void load();
		});
	});

	onMount(async () => {
		mounted = true;
		const params = page.url.searchParams;
		range = rangeFrom(params.get('range'));
		actorId = isAdmin ? idFrom(params.get('actor_id')) : '';
		requestId = idFrom(params.get('request_id'));
		resourceType = params.get('resource_type') ?? '';
		resourceId = params.get('resource_id') ?? '';
		action = params.get('action') ?? '';
		outcome = params.get('outcome') ?? '';
		try {
			actions = await listAuditActions();
		} catch {
			actions = [];
		}
		await load();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4 flex flex-wrap items-end justify-between gap-3">
		<div>
			<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.settings_audit_audit()}</h1>
			<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
				{isAdmin
					? m.settings_audit_every_security_and_data_operation_on_this()
					: m.settings_audit_your_events_and_the_events_of_workspaces_y()}
			</p>
		</div>
		{#if isAdmin}
			<Button onclick={exportCsv}>{m.settings_audit_export_csv()}</Button>
		{/if}
	</div>

	<form
		class="mb-4 flex flex-wrap items-end gap-2 rounded-lg border border-border bg-bg-panel p-3"
		onsubmit={(event) => {
			event.preventDefault();
			void load();
		}}
	>
		<div class="w-40">
			<Select
				label={m.settings_audit_window()}
				bind:value={range}
				options={ranges}
				onchange={() => load()}
			/>
		</div>
		<div class="w-52">
			<Select
				label={m.common_action()}
				bind:value={action}
				options={[
					{ value: '', label: m.monitoring_any() },
					...actions.map((item) => ({ value: item, label: item }))
				]}
			/>
		</div>
		<div class="w-40">
			<Select
				label={m.settings_audit_outcome()}
				bind:value={outcome}
				options={[
					{ value: '', label: m.monitoring_any() },
					{ value: 'allowed', label: m.settings_audit_allowed() },
					{ value: 'denied', label: m.settings_audit_denied() },
					{
						value: 'error',
						get label() {
							return m.settings_audit_error();
						}
					}
				]}
			/>
		</div>
		<div class="w-44">
			<Input
				label={m.settings_audit_resource_type()}
				bind:value={resourceType}
				placeholder={m.common_connection()}
				class="font-mono"
			/>
		</div>
		{#if isAdmin}
			<div class="min-w-64 flex-1">
				<ResourcePicker kind="user" label={m.settings_audit_actor()} bind:value={actorId} allowId />
			</div>
		{/if}
		<div class="min-w-64 flex-1">
			<Input
				label={m.settings_audit_request_id()}
				bind:value={requestId}
				placeholder={m.common_request_id()}
				class="font-mono"
			/>
		</div>
		<div class="ml-auto flex items-center gap-2">
			<Button
				onclick={() => {
					actorId = '';
					action = '';
					resourceType = '';
					resourceId = '';
					outcome = '';
					requestId = '';
					void load();
				}}
			>
				{m.common_clear()}
			</Button>
			<Button type="submit" variant="primary" {loading}>{m.common_search()}</Button>
		</div>
	</form>

	{#if loading}
		<div
			class="flex flex-col gap-2"
			role="status"
			aria-label={m.settings_audit_loading_audit_events()}
		>
			{#each [0, 1, 2, 3, 4] as item (item)}
				<Skeleton class="h-9 w-full" />
			{/each}
		</div>
	{:else if error}
		<ErrorState
			title={m.settings_audit_could_not_load_the_audit_trail()}
			message={error}
			onretry={load}
		/>
	{:else if events.length === 0}
		<EmptyState
			title={m.settings_audit_no_events()}
			description={m.settings_audit_no_audit_event_matches_these_filters()}
		/>
	{:else}
		<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
			<table class="w-full text-left text-[11px]">
				<thead
					class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
				>
					<tr>
						<th scope="col" class="px-3 py-2">{m.settings_audit_time()}</th>
						<th scope="col" class="px-3 py-2">{m.settings_audit_actor()}</th>
						<th scope="col" class="px-3 py-2">{m.settings_audit_action()}</th>
						<th scope="col" class="px-3 py-2">{m.settings_audit_resource()}</th>
						<th scope="col" class="px-3 py-2">{m.settings_audit_workspace()}</th>
						<th scope="col" class="px-3 py-2">{m.settings_audit_outcome()}</th>
						<th scope="col" class="px-3 py-2">{m.settings_audit_reason()}</th>
					</tr>
				</thead>
				<tbody>
					{#each events as event (event.id)}
						<!-- The action cell holds the keyboard control (#485); a click anywhere
						     on the row is a mouse shortcut to the same drawer. -->
						<tr
							class="cursor-pointer border-b border-border/60 last:border-b-0 hover:bg-bg-toolbar"
							onclick={() => openEvent(event)}
						>
							<td class="whitespace-nowrap px-3 py-1.5"><RelativeTime at={event.occurred_at} /></td>
							<td class="px-3 py-1.5">
								{actorLabel(event)}
								{#if showActorId(event)}
									<div class="font-mono text-[10px] text-text-muted">{event.actor_id}</div>
								{/if}
							</td>
							<td class="px-3 py-1.5 font-mono">
								<button
									type="button"
									class="text-left font-mono text-primary hover:underline"
									aria-label={m.settings_audit_open_event({
										action: event.action,
										actor: actorLabel(event)
									})}
									onclick={(e) => {
										e.stopPropagation();
										openEvent(event);
									}}
								>
									{event.action}
								</button>
							</td>
							<td class="px-3 py-1.5">{resourceLabel(event)}</td>
							<td class="px-3 py-1.5">{workspaceLabel(event)}</td>
							<td class="px-3 py-1.5">
								<Badge tone={outcomeTone(event.outcome)}>{outcomeLabel(event.outcome)}</Badge>
							</td>
							<td class="px-3 py-1.5 text-slate-600 dark:text-slate-300">{event.reason ?? ''}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
		{#if nextCursor}
			<div class="mt-3 flex justify-center">
				<Button loading={loadingMore} onclick={loadMore}>{m.settings_audit_load_more()}</Button>
			</div>
		{/if}
	{/if}
</div>

<Drawer size="lg" bind:open={drawerOpen} title={m.settings_audit_audit_event()}>
	{#if selected}
		<dl class="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-[11px]">
			<dt class="text-slate-600 dark:text-slate-300">{m.common_time()}</dt>
			<dd><RelativeTime at={selected.occurred_at} live /></dd>
			<dt class="text-slate-600 dark:text-slate-300">{m.settings_audit_outcome()}</dt>
			<dd><Badge tone={outcomeTone(selected.outcome)}>{outcomeLabel(selected.outcome)}</Badge></dd>
			<dt class="text-slate-600 dark:text-slate-300">{m.common_action()}</dt>
			<dd class="font-mono">{selected.action}</dd>
			<dt class="text-slate-600 dark:text-slate-300">{m.settings_audit_actor()}</dt>
			<dd>
				{actorLabel(selected)}
				<span class="text-slate-600 dark:text-slate-300">({selected.actor_kind})</span>
			</dd>
			{#if showActorId(selected) && selected.actor_id}
				<dt class="text-slate-600 dark:text-slate-300">{m.settings_audit_actor_id()}</dt>
				<dd class="flex items-center gap-1 break-all font-mono">
					{selected.actor_id}<CopyButton
						value={selected.actor_id}
						label={m.settings_audit_actor_id()}
					/>
				</dd>
			{/if}
			<dt class="text-slate-600 dark:text-slate-300">{m.settings_audit_resource()}</dt>
			<dd>{resourceLabel(selected)}</dd>
			<dt class="text-slate-600 dark:text-slate-300">{m.common_workspace()}</dt>
			<dd>{workspaceLabel(selected)}</dd>
			{#if selected.reason}
				<dt class="text-slate-600 dark:text-slate-300">{m.common_reason()}</dt>
				<dd>{selected.reason}</dd>
			{/if}
			{#if selected.client_ip}
				<dt class="text-slate-600 dark:text-slate-300">{m.settings_audit_client_ip()}</dt>
				<dd class="font-mono">{selected.client_ip}</dd>
			{/if}
			{#if selected.user_agent}
				<dt class="text-slate-600 dark:text-slate-300">{m.settings_audit_user_agent()}</dt>
				<dd class="break-all">{selected.user_agent}</dd>
			{/if}
			{#if selected.request_id}
				<dt class="text-slate-600 dark:text-slate-300">{m.settings_audit_request()}</dt>
				<dd class="flex items-center gap-1 break-all font-mono">
					{selected.request_id}<CopyButton
						value={selected.request_id}
						label={m.common_request_id()}
					/>
				</dd>
			{/if}
			{#if selected.trace_id}
				<dt class="text-slate-600 dark:text-slate-300">{m.settings_audit_trace()}</dt>
				<dd class="flex items-center gap-1 break-all font-mono">
					{selected.trace_id}<CopyButton
						value={selected.trace_id}
						label={m.settings_audit_trace_id()}
					/>
				</dd>
			{/if}
		</dl>
		{#if selected.changes && Object.keys(selected.changes).length > 0}
			<h3 class="mt-4 text-[12px] font-semibold">{m.settings_audit_changes()}</h3>
			<table class="mt-1 w-full text-left text-[11px]">
				<thead class="text-[10px] uppercase text-slate-600 dark:text-slate-300">
					<tr>
						<th class="py-1">{m.settings_audit_field()}</th>
						<th class="py-1">{m.common_from()}</th>
						<th class="py-1">{m.common_to()}</th>
					</tr>
				</thead>
				<tbody>
					{#each Object.entries(selected.changes) as [field, change] (field)}
						<tr class="border-t border-border/60">
							<td class="py-1 font-mono">{field}</td>
							<td class="py-1 font-mono">{JSON.stringify(change.from) ?? ''}</td>
							<td class="py-1 font-mono">{JSON.stringify(change.to) ?? ''}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		{/if}
	{/if}
</Drawer>
