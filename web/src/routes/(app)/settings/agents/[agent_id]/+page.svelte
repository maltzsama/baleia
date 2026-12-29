<script lang="ts">
	import { agentStatusLabel, outcomeLabel } from '#lib/i18n/enumLabel.js';
	import { m } from '#lib/paraglide/messages.js';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { untrack } from 'svelte';
	import { createLatest } from '#lib/util/latest.js';
	import { withParams } from '#lib/util/urlParams.js';
	import type { components } from '#lib/api/schema.js';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import { noNames, resolveNames, type Names } from '#lib/audit/names.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import OneTimeSecret from '#lib/ui/patterns/OneTimeSecret.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import NamedResource from '#lib/ui/patterns/NamedResource.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';

	type Agent = components['schemas']['Agent'];
	type AgentToken = components['schemas']['AgentToken'];
	type AgentPolicy = components['schemas']['AgentPolicy'];
	type AgentPolicyResponse = components['schemas']['AgentPolicyResponse'];
	type AgentCatalogEligibility = components['schemas']['AgentCatalogEligibility'];
	type AgentsMeta = components['schemas']['AgentsMeta'];
	type AuditEvent = components['schemas']['AuditEvent'];

	type Tab = 'overview' | 'tokens' | 'policy' | 'activity';
	const tabs: { id: Tab; label: string }[] = [
		{
			id: 'overview',
			get label() {
				return m.settings_agents_detail_overview();
			}
		},
		{
			id: 'tokens',
			get label() {
				return m.settings_agents_detail_tokens();
			}
		},
		{
			id: 'policy',
			get label() {
				return m.settings_agents_detail_policy();
			}
		},
		{
			id: 'activity',
			get label() {
				return m.settings_agents_detail_activity();
			}
		}
	];
	const limitFields = [
		['max_rows_returned', m.settings_agents_detail_limit_rows_returned],
		['max_result_bytes', m.settings_agents_detail_limit_result_bytes],
		['max_query_runtime_seconds', m.settings_agents_detail_limit_query_runtime_seconds],
		['max_concurrent_queries', m.settings_agents_detail_limit_concurrent_queries],
		['max_queries_per_hour', m.settings_agents_detail_limit_queries_per_hour],
		['max_tool_calls_per_minute', m.settings_agents_detail_limit_tool_calls_per_minute]
	] as const;

	const agentId = $derived(page.params.agent_id ?? '');
	// The tab lives in the URL, so a direct link, a click and Back all land on
	// the same tab and load what it shows (#1240).
	let tab = $derived<Tab>(
		tabs.find((t) => t.id === page.url.searchParams.get('tab'))?.id ?? 'overview'
	);

	let agent = $state<Agent | null>(null);
	let tokens = $state<AgentToken[]>([]);
	let meta = $state<AgentsMeta | null>(null);
	let eligibility = $state<AgentCatalogEligibility[]>([]);
	let policyResponse = $state<AgentPolicyResponse | null>(null);
	let activity = $state<AuditEvent[]>([]);
	type Remote = 'idle' | 'loading' | 'ready' | 'error';
	let optionsState = $state<Remote>('idle');
	let activityState = $state<Remote>('idle');
	let optionsError = $state('');
	let activityError = $state('');
	const loadLatest = createLatest();
	const optionsLatest = createLatest();
	const activityLatest = createLatest();

	let loading = $state(true);
	let error = $state('');

	let tokenOpen = $state(false);
	let tokenName = $state('');
	let tokenDays = $state('');
	let tokenBusy = $state(false);
	let tokenError = $state('');
	let secret = $state('');
	let secretOpen = $state(false);
	let revokeTarget = $state<AgentToken | null>(null);
	let revokeOpen = $state(false);

	let statusOpen = $state(false);
	let statusError = $state('');
	let deleteOpen = $state(false);
	let deleteName = $state('');
	let deleteError = $state('');

	let policy = $state({
		tools: [] as string[],
		allCatalogs: true,
		catalogs: [] as string[],
		allEngines: true,
		engines: [] as string[],
		limits: {} as Record<string, number | undefined>
	});
	let policyBusy = $state(false);
	let policyError = $state('');
	let policySaved = $state(false);

	// What the policy can name: the catalogs of the agent's workspaces and the
	// engines hosting them. An agent's owner may own none of their connections
	// (#1491), so these do not come from the lists of connections.
	const catalogOptions = $derived(
		withStored(
			new Map(eligibility.map((entry) => [entry.catalog_id, entry.catalog_name])),
			policyResponse?.stored.catalogs
		)
	);
	const engineOptions = $derived(
		withStored(
			new Map(
				eligibility
					.flatMap((entry) => entry.engines)
					.map((engine) => [engine.engine_id, `${engine.engine_name} (${engine.kind})`])
			),
			policyResponse?.stored.engines
		)
	);

	/** The options, and after them what the stored policy names and the agent no longer reaches. */
	function withStored(reachable: Map<string, string>, stored: string[] | null | undefined) {
		const gone = (stored ?? []).filter((id) => !reachable.has(id));
		return [
			...Array.from(reachable, ([id, label]) => ({ id, label })),
			...gone.map((id) => ({ id, label: `${m.resource_unavailable()} (${id})` }))
		];
	}

	const isDisabled = $derived(agent?.status === 'disabled');
	const canManagePolicy = $derived(agent?.allowed_actions?.includes('manage_policy') ?? false);
	const mcpSnippet = $derived(
		meta && secret
			? JSON.stringify(
					{
						mcpServers: {
							baleia: {
								url: meta.mcp_url,
								headers: { Authorization: `Bearer ${secret}` }
							}
						}
					},
					null,
					2
				)
			: ''
	);

	async function load() {
		const current = loadLatest.begin();
		loading = true;
		error = '';
		try {
			const path = { agent_id: agentId };
			const [a, t, metaRes, e, p] = await Promise.all([
				client.GET('/agents/{agent_id}', { params: { path } }),
				client.GET('/agents/{agent_id}/tokens', { params: { path } }),
				client.GET('/agents/meta'),
				client.GET('/agents/{agent_id}/eligibility', { params: { path } }),
				client.GET('/agents/{agent_id}/policy', { params: { path } })
			]);
			// The page may show another agent by now.
			if (!current()) return;
			if (a.error || !a.data) {
				error = apiErrorMessage(a.error, m.settings_agents_could_not_load_the_agent());
				return;
			}
			agent = a.data;
			tokens = t.data ?? [];
			meta = metaRes.data ?? null;
			if (e.data) eligibility = e.data;
			policyResponse = p.data ?? null;
			initPolicy();
		} catch {
			if (current()) error = m.settings_agents_could_not_load_the_agent();
		} finally {
			if (current()) loading = false;
		}
	}

	function initPolicy() {
		if (!policyResponse) return;
		const stored = policyResponse.stored;
		policy = {
			tools: stored.tools ?? policyResponse.policy.tools ?? [],
			allCatalogs: stored.catalogs == null,
			catalogs: stored.catalogs ?? [],
			allEngines: stored.engines == null,
			engines: stored.engines ?? [],
			limits: {
				max_rows_returned: stored.max_rows_returned,
				max_result_bytes: stored.max_result_bytes,
				max_query_runtime_seconds: stored.max_query_runtime_seconds,
				max_concurrent_queries: stored.max_concurrent_queries,
				max_queries_per_hour: stored.max_queries_per_hour,
				max_tool_calls_per_minute: stored.max_tool_calls_per_minute
			}
		};
	}

	// Reload when the URL id changes (#739): SPA navigation between two agents
	// of the same route reuses this component, so onMount alone would keep stale
	// data under the new URL.
	$effect(() => {
		const id = agentId;
		if (!id) return;
		agent = null;
		// Nothing of the previous agent stays on screen or answers late.
		optionsLatest.cancel();
		activityLatest.cancel();
		eligibility = [];
		activity = [];
		optionsState = 'idle';
		activityState = 'idle';
		optionsError = '';
		activityError = '';
		void load();
	});

	// What a tab shows is loaded when the URL names it, whatever opened it.
	$effect(() => {
		const id = agentId;
		const current = tab;
		if (!id) return;
		untrack(() => {
			if (current === 'policy' && optionsState === 'idle') void loadOptions(id);
			if (current === 'activity') void loadActivity(id);
		});
	});

	async function loadOptions(id: string) {
		const current = optionsLatest.begin();
		optionsState = 'loading';
		try {
			const { data, error: err } = await client.GET('/agents/{agent_id}/eligibility', {
				params: { path: { agent_id: id } }
			});
			if (!current()) return;
			if (err || !data) {
				optionsError = apiErrorMessage(err, m.settings_agents_detail_options_failed());
				optionsState = 'error';
				return;
			}
			eligibility = data;
			optionsState = 'ready';
		} catch {
			if (!current()) return;
			optionsError = m.settings_agents_detail_options_failed();
			optionsState = 'error';
		}
	}

	// What the agent touched, by name (#1251): one request for the whole list. A
	// resource the caller cannot see, or that is gone, has no name here and says so.
	let resourceNames = $state<Names>(noNames());
	const NAMED_KINDS = {
		user: 'users',
		workspace: 'workspaces',
		connection: 'connections',
		catalog: 'catalogs'
	} as const;

	function nameOf(type: string, id: string): string | undefined {
		const kind = NAMED_KINDS[type as keyof typeof NAMED_KINDS];
		return kind ? resourceNames[kind][id] : undefined;
	}

	async function nameResources(events: AuditEvent[], current: () => boolean) {
		const ids = (type: string) =>
			events.filter((event) => event.resource_type === type).map((event) => event.resource_id);
		try {
			const names = await resolveNames({
				users: ids('user'),
				workspaces: ids('workspace'),
				connections: ids('connection'),
				catalogs: ids('catalog')
			});
			if (current()) resourceNames = names;
		} catch {
			// Without names the resources are shown by type and id, as before.
		}
	}

	async function loadActivity(id: string) {
		const current = activityLatest.begin();
		activityState = 'loading';
		resourceNames = noNames();
		try {
			const { data, error: err } = await client.GET('/audit/events', {
				params: { query: { actor_id: id, limit: 100 } }
			});
			if (!current()) return;
			if (err || !data) {
				activityError = apiErrorMessage(err, m.settings_agents_detail_activity_failed());
				activityState = 'error';
				return;
			}
			activity = data.items ?? [];
			activityState = 'ready';
			void nameResources(activity, current);
		} catch {
			if (!current()) return;
			activityError = m.settings_agents_detail_activity_failed();
			activityState = 'error';
		}
	}

	function openTab(next: Tab) {
		tab = next;
		// A tab is a history entry, so Back returns to the previous one.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(withParams(page.url, { tab: next === 'overview' ? null : next }), {
			reset: false
		});
	}

	function toggleTool(name: string, checked: boolean) {
		policy.tools = checked ? [...policy.tools, name] : policy.tools.filter((tool) => tool !== name);
	}

	function toggleId(field: 'catalogs' | 'engines', id: string, checked: boolean) {
		const current = policy[field];
		policy[field] = checked ? [...current, id] : current.filter((value) => value !== id);
	}

	async function savePolicy() {
		policyBusy = true;
		policyError = '';
		policySaved = false;
		try {
			const body = {
				version: 1,
				tools: policy.tools,
				catalogs: policy.allCatalogs ? null : policy.catalogs,
				engines: policy.allEngines ? null : policy.engines,
				max_rows_returned: policy.limits.max_rows_returned,
				max_result_bytes: policy.limits.max_result_bytes,
				max_query_runtime_seconds: policy.limits.max_query_runtime_seconds,
				max_concurrent_queries: policy.limits.max_concurrent_queries,
				max_queries_per_hour: policy.limits.max_queries_per_hour,
				max_tool_calls_per_minute: policy.limits.max_tool_calls_per_minute
			} as AgentPolicy;
			const { data, error: err } = await client.PUT('/agents/{agent_id}/policy', {
				params: { path: { agent_id: agentId } },
				body
			});
			if (err || !data) {
				policyError = apiErrorMessage(err, m.settings_agents_could_not_save_the_policy());
				return;
			}
			policyResponse = data;
			initPolicy();
			policySaved = true;
			toasts.success(m.settings_agents_detail_policy_saved());
		} finally {
			policyBusy = false;
		}
	}

	async function createToken() {
		tokenBusy = true;
		tokenError = '';
		try {
			const { data, error: err } = await client.POST('/agents/{agent_id}/tokens', {
				params: { path: { agent_id: agentId } },
				body: { name: tokenName, expires_in_days: tokenDays ? Number(tokenDays) : undefined }
			});
			if (err || !data) {
				tokenError = apiErrorMessage(err, m.settings_agents_could_not_create_the_token());
				return;
			}
			tokenOpen = false;
			tokenName = '';
			tokenDays = '';
			secret = data.token;
			secretOpen = true;
			await load();
		} finally {
			tokenBusy = false;
		}
	}

	async function confirmRevoke() {
		if (!revokeTarget) return;
		const { error: err } = await client.DELETE('/agents/{agent_id}/tokens/{token_id}', {
			params: { path: { agent_id: agentId, token_id: revokeTarget.id } }
		});
		if (err)
			throw new Error(apiErrorMessage(err, m.settings_agents_detail_could_not_revoke_the_token()));
		toasts.success(m.settings_agents_detail_token_revoked());
		await load();
	}

	async function setStatus(status: 'active' | 'disabled') {
		statusError = '';
		const { error: err } = await client.PATCH('/agents/{agent_id}', {
			params: { path: { agent_id: agentId } },
			body: { status }
		});
		if (err) {
			statusError = apiErrorMessage(err, m.settings_agents_could_not_change_the_status());
			return;
		}
		statusOpen = false;
		toasts.success(
			status === 'disabled'
				? m.settings_agents_detail_agent_disabled()
				: m.settings_agents_detail_agent_enabled()
		);
		await load();
	}

	async function confirmDelete() {
		deleteError = '';
		const { error: err } = await client.DELETE('/agents/{agent_id}', {
			params: { path: { agent_id: agentId } }
		});
		if (err) {
			deleteError = apiErrorMessage(err, m.settings_agents_could_not_delete_the_agent());
			return;
		}
		toasts.success(m.settings_agents_detail_agent_deleted());
		await goto(resolve('settings/agents'));
	}

	function displayLimit(field: string): number | undefined {
		return (
			policy.limits[field] ??
			(policyResponse?.policy[field as keyof AgentPolicy] as number | undefined)
		);
	}

	function ceiling(field: string): number | undefined {
		return policyResponse?.ceilings[field as keyof typeof policyResponse.ceilings] as
			number | undefined;
	}
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="max-w-4xl">
		{#if loading}
			<div class="flex flex-col gap-3">
				<Skeleton height="2rem" />
				<Skeleton height="8rem" />
			</div>
		{:else if error}
			<ErrorState
				title={m.settings_agents_detail_could_not_load_the_agent()}
				message={error}
				onretry={load}
			/>
		{:else if agent}
			<div class="flex flex-wrap items-start justify-between gap-3">
				<div>
					<div class="flex items-center gap-2">
						<h1 class="text-xl font-semibold tracking-[-0.3px]">{agent.name}</h1>
						<Badge tone={isDisabled ? 'neutral' : 'success'}>
							{agentStatusLabel(agent.status)}
						</Badge>
					</div>
					{#if agent.description}
						<p class="mt-1 text-[13px] text-text-muted">{agent.description}</p>
					{/if}
					<p class="mt-1 text-[11px] text-text-muted">
						{m.settings_agents_detail_created()}
						<RelativeTime at={agent.created_at} /> ·
						{agent.allowed_actions?.includes('manage_tokens')
							? m.settings_agents_you_own_this_agent()
							: m.settings_agents_admin_view()}
					</p>
				</div>
				<div class="flex gap-2">
					{#if agent.allowed_actions?.includes('update')}
						<Button size="sm" onclick={() => (statusOpen = true)}>
							{isDisabled ? m.settings_agents_detail_enable() : m.settings_agents_detail_disable()}
						</Button>
					{/if}
					{#if agent.allowed_actions?.includes('delete')}
						<Button size="sm" variant="danger" onclick={() => (deleteOpen = true)}>
							{m.settings_agents_detail_delete()}
						</Button>
					{/if}
				</div>
			</div>

			<nav
				class="mt-5 flex gap-1 border-b border-border"
				aria-label={m.settings_agents_detail_agent_sections()}
			>
				{#each tabs as item (item.id)}
					<button
						type="button"
						class="-mb-px border-b-2 px-3 py-2 text-[13px] font-medium {tab === item.id
							? 'border-primary text-text-main'
							: 'border-transparent text-text-muted hover:text-text-main'}"
						aria-current={tab === item.id ? 'page' : undefined}
						onclick={() => openTab(item.id)}
					>
						{item.label}
					</button>
				{/each}
			</nav>

			{#if tab === 'overview'}
				<section class="mt-5 flex flex-col gap-4">
					<div class="rounded-lg border border-border bg-bg-panel p-4">
						<h2 class="text-[13px] font-semibold">{m.settings_agents_detail_workspaces()}</h2>
						<p class="mt-1 text-[13px] text-text-muted">
							{agent.workspaces.map((ws) => ws.name).join(', ') ||
								m.settings_agents_no_workspace_bound()}
						</p>
					</div>
					<div class="rounded-lg border border-border bg-bg-panel p-4">
						<h2 class="text-[13px] font-semibold">{m.settings_agents_detail_where_it_can_run()}</h2>
						{#if eligibility.length === 0}
							<p class="mt-1 text-[13px] text-text-muted">
								{m.settings_agents_detail_no_catalog_is_granted_to_the()}
							</p>
						{:else}
							<div class="mt-3 flex flex-col gap-3">
								{#each eligibility as entry (entry.catalog_id)}
									<div>
										<div class="text-[12px] font-medium">{entry.catalog_name}</div>
										<ul class="mt-1 flex flex-col gap-1">
											{#each entry.engines as engine (engine.engine_id)}
												<li class="flex flex-wrap items-center gap-2 text-[12px]">
													<span>{engine.engine_name}</span>
													<span class="text-text-muted">({engine.kind})</span>
													{#if engine.status === 'ok'}
														<Badge tone="success">{m.settings_agents_detail_ok()}</Badge>
													{:else if engine.status === 'read_only_not_enforced'}
														<Badge tone="warning">
															{m.settings_agents_detail_read_only_not_enforced()}
														</Badge>
														<span class="text-text-muted">
															{m.settings_agents_detail_agents_cannot_query_it_until_an()}
														</span>
													{:else if engine.status === 'engine_not_supported'}
														<Badge tone="neutral">
															{m.settings_agents_detail_engine_not_supported()}
														</Badge>
													{:else}
														<Badge tone="neutral">
															{m.settings_agents_detail_excluded_by_policy()}
														</Badge>
													{/if}
												</li>
											{/each}
											{#if entry.engines.length === 0}
												<li class="text-[12px] text-text-muted">
													{m.settings_agents_detail_no_engine_hosts_this_catalog()}
												</li>
											{/if}
										</ul>
									</div>
								{/each}
							</div>
						{/if}
					</div>
				</section>
			{:else if tab === 'tokens'}
				<section class="mt-5">
					<div class="flex items-center justify-between gap-3">
						<p class="text-[13px] text-text-muted">
							{m.settings_agents_detail_tokens_are_shown_once_baleia_stores()}
						</p>
						{#if agent.allowed_actions?.includes('manage_tokens')}
							<Button variant="primary" size="sm" onclick={() => (tokenOpen = true)}>
								{m.settings_agents_detail_create_token()}
							</Button>
						{/if}
					</div>
					{#if tokens.length === 0}
						<p
							class="mt-4 rounded-lg border border-border bg-bg-panel p-4 text-[13px] text-text-muted"
						>
							{m.settings_agents_detail_no_tokens_yet()}
						</p>
					{:else}
						<ul class="mt-4 flex flex-col gap-2">
							{#each tokens as token (token.id)}
								<li
									class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-bg-panel p-3 text-[13px]"
								>
									<div>
										<span class="font-medium">{token.name}</span>
										<span class="ml-2 font-mono text-[11px] text-text-muted">{token.prefix}</span>
										<div class="text-[11px] text-text-muted">
											{m.settings_agents_detail_created()}
											<RelativeTime at={token.created_at} />
											{m.settings_agents_detail_expires()}
											<RelativeTime at={token.expires_at} />
											{#if token.last_used_at}
												{m.settings_agents_detail_last_used()}
												<RelativeTime at={token.last_used_at} />
											{/if}
										</div>
									</div>
									{#if !token.revoked_at && agent.allowed_actions?.includes('manage_tokens')}
										<Button
											size="sm"
											variant="ghost"
											onclick={() => {
												revokeTarget = token;
												revokeOpen = true;
											}}
										>
											{m.settings_agents_detail_revoke()}
										</Button>
									{:else if token.revoked_at}
										<Badge tone="neutral">{m.settings_agents_detail_revoked()}</Badge>
									{/if}
								</li>
							{/each}
						</ul>
					{/if}
				</section>
			{:else if tab === 'policy'}
				<section class="mt-5 flex flex-col gap-4">
					{#if policyError}
						<p
							class="rounded-md border border-danger/40 bg-danger/5 px-3 py-2 text-[12px] text-danger"
						>
							{policyError}
						</p>
					{/if}
					<div class="rounded-lg border border-border bg-bg-panel p-4">
						<h2 class="text-[13px] font-semibold">{m.settings_agents_detail_tools()}</h2>
						<p class="mt-1 text-[12px] text-text-muted">
							{m.settings_agents_detail_agents_are_always_read_only_can()}
						</p>
						<div class="mt-3 grid gap-2 sm:grid-cols-2">
							{#each meta?.tools ?? [] as tool (tool.name)}
								<div class="flex items-start gap-2">
									<Checkbox
										checked={policy.tools.includes(tool.name)}
										label={tool.label}
										onchange={(event) =>
											toggleTool(tool.name, (event.currentTarget as HTMLInputElement).checked)}
									/>
									{#if !tool.read_only}
										<Badge tone="warning">{m.settings_agents_detail_can_change_state()}</Badge>
									{/if}
								</div>
							{/each}
						</div>
					</div>

					<div class="rounded-lg border border-border bg-bg-panel p-4">
						<h2 class="text-[13px] font-semibold">{m.settings_agents_detail_catalogs()}</h2>
						<div class="mt-2 flex flex-col gap-2">
							<Checkbox
								checked={policy.allCatalogs}
								label={m.settings_agents_detail_all_catalogs_granted_to_the_bound()}
								onchange={(event) => {
									policy.allCatalogs = (event.currentTarget as HTMLInputElement).checked;
								}}
							/>
							{#if !policy.allCatalogs}
								{@render optionsStatus(
									catalogOptions.length,
									m.settings_agents_detail_no_catalogs_listed()
								)}
								<div class="ml-5 grid gap-2 sm:grid-cols-2">
									{#each optionsState === 'ready' ? catalogOptions : [] as option (option.id)}
										<Checkbox
											checked={policy.catalogs.includes(option.id)}
											label={option.label}
											onchange={(event) =>
												toggleId(
													'catalogs',
													option.id,
													(event.currentTarget as HTMLInputElement).checked
												)}
										/>
									{/each}
								</div>
							{/if}
						</div>
					</div>

					<div class="rounded-lg border border-border bg-bg-panel p-4">
						<h2 class="text-[13px] font-semibold">{m.settings_agents_detail_engines()}</h2>
						<div class="mt-2 flex flex-col gap-2">
							<Checkbox
								checked={policy.allEngines}
								label={m.settings_agents_detail_any_engine_hosting_those_catalogs()}
								onchange={(event) => {
									policy.allEngines = (event.currentTarget as HTMLInputElement).checked;
								}}
							/>
							{#if !policy.allEngines}
								{@render optionsStatus(
									engineOptions.length,
									m.settings_agents_detail_no_engines_listed()
								)}
								<div class="ml-5 grid gap-2 sm:grid-cols-2">
									{#each optionsState === 'ready' ? engineOptions : [] as option (option.id)}
										<Checkbox
											checked={policy.engines.includes(option.id)}
											label={option.label}
											onchange={(event) =>
												toggleId(
													'engines',
													option.id,
													(event.currentTarget as HTMLInputElement).checked
												)}
										/>
									{/each}
								</div>
							{/if}
						</div>
					</div>

					<div class="rounded-lg border border-border bg-bg-panel p-4">
						<h2 class="text-[13px] font-semibold">{m.settings_agents_detail_limits()}</h2>
						<p class="mt-1 text-[12px] text-text-muted">
							{m.settings_agents_detail_empty_keeps_the_default_the_server()}
						</p>
						<div class="mt-3 grid gap-3 sm:grid-cols-2">
							{#each limitFields as [field, label] (field)}
								<Input
									label={m.settings_agents_detail_max({
										label: label(),
										value: ceiling(field) ?? '—'
									})}
									type="number"
									placeholder={displayLimit(field)?.toString() ??
										m.connections_providerform_default()}
									value={policy.limits[field]?.toString() ?? ''}
									oninput={(event) => {
										const value = (event.currentTarget as HTMLInputElement).value;
										policy.limits[field] = value === '' ? undefined : Number(value);
									}}
								/>
							{/each}
						</div>
						<p class="mt-2 text-[11px] text-text-muted">
							{m.settings_agents_detail_tool_calls_are_a_burst_limit()}
						</p>
					</div>

					<div class="flex items-center gap-2">
						<Button
							variant="primary"
							loading={policyBusy}
							disabled={!canManagePolicy}
							onclick={savePolicy}
						>
							{m.settings_agents_detail_save_policy()}
						</Button>
						{#if policySaved}<span class="text-[12px] text-text-muted">
								{m.settings_agents_detail_saved()}
							</span>{/if}
					</div>
				</section>
			{:else if tab === 'activity'}
				<section class="mt-5">
					{#if activityState === 'loading' || activityState === 'idle'}
						<div role="status" aria-label={m.settings_agents_detail_activity_loading()}>
							<Skeleton class="h-16 w-full" />
						</div>
					{:else if activityState === 'error'}
						<ErrorState
							title={m.settings_agents_detail_activity_failed()}
							message={activityError}
							onretry={() => loadActivity(agentId)}
						/>
					{:else if activity.length === 0}
						<p class="rounded-lg border border-border bg-bg-panel p-4 text-[13px] text-text-muted">
							{m.settings_agents_detail_no_activity_yet()}
						</p>
					{:else}
						<ul class="flex flex-col gap-2">
							{#each activity as event (event.id)}
								<li class="rounded-lg border border-border bg-bg-panel p-3 text-[12px]">
									<div class="flex flex-wrap items-center gap-2">
										<span class="font-mono text-[11px]">{event.action}</span>
										<Badge tone={event.outcome === 'allowed' ? 'success' : 'warning'}>
											{outcomeLabel(event.outcome)}
										</Badge>
										<span class="text-text-muted"><RelativeTime at={event.occurred_at} /></span>
									</div>
									{#if event.resource_id}
										<div class="mt-1 flex flex-wrap items-center gap-1 text-[11px] text-text-muted">
											<span class="font-mono">{event.resource_type}</span>
											{#if event.resource_type === 'execution'}
												<a
													class="font-mono text-primary hover:underline"
													href={resolve(
														`history?execution=${encodeURIComponent(event.resource_id)}`
													)}
												>
													{event.resource_id}
												</a>
											{:else if event.resource_type in NAMED_KINDS}
												<NamedResource
													id={event.resource_id}
													name={nameOf(event.resource_type, event.resource_id)}
												/>
											{:else}
												<span class="font-mono">{event.resource_id}</span>
											{/if}
										</div>
									{/if}
								</li>
							{/each}
						</ul>
					{/if}
				</section>
			{/if}
		{/if}
	</div>
</div>

{#snippet optionsStatus(count: number, empty: string)}
	{#if optionsState === 'loading' || optionsState === 'idle'}
		<div class="ml-5" role="status" aria-label={m.settings_agents_detail_options_loading()}>
			<Skeleton class="h-5 w-48" />
		</div>
	{:else if optionsState === 'error'}
		<div class="ml-5">
			<ErrorState
				title={m.settings_agents_detail_options_failed()}
				message={optionsError}
				onretry={() => loadOptions(agentId)}
			/>
		</div>
	{:else if count === 0}
		<p class="ml-5 text-[12px] text-text-muted">{empty}</p>
	{/if}
{/snippet}

<Modal bind:open={tokenOpen} title={m.settings_agents_create_token()}>
	<div class="flex flex-col gap-3">
		{#if tokenError}
			<p class="rounded-md border border-danger/40 bg-danger/5 px-3 py-2 text-[12px] text-danger">
				{tokenError}
			</p>
		{/if}
		<Input label={m.common_name()} bind:value={tokenName} placeholder={m.common_ci_pipeline()} />
		<Input
			label={m.settings_agents_expires_in_days()}
			type="number"
			bind:value={tokenDays}
			placeholder={m.settings_agents_detail_default({ value: meta?.token_default_ttl_days ?? 30 })}
		/>
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (tokenOpen = false)}>{m.common_cancel()}</Button>
			<Button variant="primary" loading={tokenBusy} onclick={createToken}>
				{m.settings_agents_create_token()}
			</Button>
		</div>
	{/snippet}
</Modal>

<OneTimeSecret
	bind:open={secretOpen}
	{secret}
	title={m.settings_agents_copy_this_token_now()}
	onacknowledge={() => (secret = '')}
>
	{#snippet details()}
		<div>
			<div class="flex items-center justify-between">
				<span class="text-[12px] font-medium">{m.settings_agents_mcp_client_snippet()}</span>
				<CopyButton value={mcpSnippet} label={m.settings_agents_snippet()} />
			</div>
			<pre
				class="mt-1 overflow-auto rounded-md border border-border bg-bg-toolbar p-3 text-[11px]">{mcpSnippet}</pre>
		</div>
	{/snippet}
</OneTimeSecret>

<ConfirmDialog
	bind:open={revokeOpen}
	title={m.settings_agents_revoke_token()}
	resourceName={revokeTarget?.name ?? ''}
	consequences={[
		m.settings_agents_detail_clients_using_this_token_stop_working(),
		m.settings_agents_the_token_cannot_be_restored_create_a_new()
	]}
	confirmLabel={m.settings_agents_detail_revoke_token()}
	onconfirm={confirmRevoke}
/>

<Modal
	bind:open={statusOpen}
	title={isDisabled ? m.settings_agents_enable_agent() : m.settings_agents_disable_agent()}
>
	<div class="flex flex-col gap-3 text-[13px]">
		{#if statusError}
			<p class="rounded-md border border-danger/40 bg-danger/5 px-3 py-2 text-[12px] text-danger">
				{statusError}
			</p>
		{/if}
		<p class="text-text-muted">
			{isDisabled
				? m.settings_agents_the_agent_and_its_tokens_can_be_used_again()
				: m.settings_agents_every_token_stops_working_immediately_the()}
		</p>
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (statusOpen = false)}>{m.common_cancel()}</Button>
			<Button variant="primary" onclick={() => setStatus(isDisabled ? 'active' : 'disabled')}>
				{isDisabled ? m.settings_agents_detail_enable() : m.settings_agents_detail_disable()}
			</Button>
		</div>
	{/snippet}
</Modal>

<Modal bind:open={deleteOpen} title={m.settings_agents_delete_agent()}>
	<div class="flex flex-col gap-3 text-[13px]">
		{#if deleteError}
			<p class="rounded-md border border-danger/40 bg-danger/5 px-3 py-2 text-[12px] text-danger">
				{deleteError}
			</p>
		{/if}
		<p class="text-text-muted">
			{m.settings_agents_tokens_stop_working_immediately_and_the_ag()}
			<strong>{agent?.name}</strong>
			{m.settings_agents_to_confirm()}
		</p>
		<Input label={m.settings_agents_agent_name()} bind:value={deleteName} />
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (deleteOpen = false)}>{m.common_cancel()}</Button>
			<Button variant="danger" disabled={deleteName !== agent?.name} onclick={confirmDelete}>
				{m.settings_agents_delete_agent()}
			</Button>
		</div>
	{/snippet}
</Modal>
