<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import { withParams } from '#lib/util/urlParams.js';
	import { page } from '$app/state';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import ActivityPanel from '#lib/audit/ActivityPanel.svelte';
	import { resolveNames } from '#lib/audit/names.js';
	import WorkspaceBIAccess from '#lib/workspaces/WorkspaceBIAccess.svelte';
	import WorkspaceCatalogs from '#lib/workspaces/WorkspaceCatalogs.svelte';
	import WorkspaceMembers from '#lib/workspaces/WorkspaceMembers.svelte';
	import { workspaceStore, type Workspace } from '#lib/stores/workspace.svelte.js';
	import { catalogAccessStore } from '#lib/stores/catalogAccess.svelte.js';
	import type { components } from '#lib/api/schema.js';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import NamedResource from '#lib/ui/patterns/NamedResource.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	type Tab = 'general' | 'target' | 'catalogs' | 'members' | 'bi' | 'activity';
	type Target = components['schemas']['WorkspaceTarget'];
	type Access = components['schemas']['WorkspaceCatalogAccess'];

	const workspaceId = $derived(page.params.workspace_id ?? '');

	// The tab follows the URL, so a reload, Back and Forward show what it names;
	// a click sets it at once and the navigation then confirms it.
	const TABS: readonly string[] = ['general', 'target', 'catalogs', 'members', 'bi', 'activity'];
	let tab = $derived<Tab>(
		TABS.includes(page.url.searchParams.get('tab') ?? '')
			? (page.url.searchParams.get('tab') as Tab)
			: 'general'
	);
	let ws = $state<Workspace | null>(null);
	let loading = $state(true);
	let error = $state('');
	let targets = $state<Target[]>([]);
	let grants = $state<Access[]>([]);

	let name = $state('');
	let description = $state('');
	let saving = $state(false);
	let editError = $state('');

	let targetBindingId = $state('');
	let targetSchema = $state('');
	let targetSaving = $state(false);
	let targetError = $state('');

	let catalogsOpen = $state(false);
	let pending = $state<components['schemas']['CatalogGrantItem'][]>([]);
	let acting = $state(false);

	let refreshError = $state('');
	let deleteOpen = $state(false);
	let revokeOpen = $state(false);
	let revokeCatalog = $state<Access | null>(null);

	const canEdit = $derived(!!ws?.allowed_actions?.includes('update'));
	const canDelete = $derived(!!ws?.allowed_actions?.includes('delete'));
	const canSetDefaults = $derived(!!ws?.allowed_actions?.includes('set_defaults'));
	const canManageGrants = $derived(!!ws?.allowed_actions?.includes('manage_grants'));
	const currentTarget = $derived(targets.find((target) => target.is_default));

	// The owner by name (#1251): a team from the teams list, a person from the
	// names the caller may see. Without a name the page says it is unavailable.
	let ownerName = $state<string | undefined>(undefined);

	async function loadOwner(shown: Workspace) {
		ownerName = undefined;
		try {
			if (shown.owner_team_id) {
				const { data } = await client.GET('/teams');
				if (ws?.id !== shown.id) return;
				ownerName = data?.find((team) => team.id === shown.owner_team_id)?.name;
			} else if (shown.owner_user_id) {
				const names = await resolveNames({ users: [shown.owner_user_id] });
				if (ws?.id !== shown.id) return;
				ownerName = names.users[shown.owner_user_id];
			}
		} catch {
			// The owner stays unavailable; the rest of the page works.
		}
	}

	async function load() {
		if (!workspaceId) return;
		loading = true;
		error = '';
		try {
			await workspaceStore.load();
			ws = workspaceStore.workspaces.find((item) => item.id === workspaceId) ?? null;
			if (!ws) {
				const { data } = await client.GET('/workspaces/{id}', {
					params: { path: { id: workspaceId } }
				});
				ws = data ?? null;
			}
			if (!ws) {
				error = m.settings_workspaces_workspace_not_found();
				return;
			}
			name = ws.name;
			description = ws.description ?? '';
			void loadOwner(ws);
			const [targetRes, grantRes, pendingRes] = await Promise.all([
				client.GET('/workspaces/{id}/targets', { params: { path: { id: workspaceId } } }),
				client.GET('/workspaces/{id}/catalog-access', { params: { path: { id: workspaceId } } }),
				client.GET('/catalog-grants', { params: { query: { workspace_id: workspaceId } } })
			]);
			targets = targetRes.data ?? [];
			grants = grantRes.data ?? [];
			pending = (pendingRes.data ?? []).filter((item) => item.state === 'pending');
			targetBindingId = currentTarget?.binding_id ?? '';
			targetSchema = currentTarget ? '' : (ws.default_schema ?? '');
		} catch (e) {
			error = apiErrorMessage(e);
		} finally {
			loading = false;
		}
	}

	// A member change may change the caller's own role and actions.
	// Removing their own share can end the caller's access (404): the page then
	// shows "not found". Any other failure keeps the page and offers a retry.
	async function refreshWorkspace() {
		refreshError = '';
		try {
			const {
				data,
				error: failed,
				response
			} = await client.GET('/workspaces/{id}', {
				params: { path: { id: workspaceId } }
			});
			if (response.status === 404) {
				ws = null;
				error = m.settings_workspaces_workspace_not_found();
			} else if (data) {
				ws = data;
			} else {
				// The API's own reason, when it gave one, is more useful than ours.
				refreshError = apiErrorMessage(failed, m.settings_workspaces_refresh_failed());
			}
			await workspaceStore.load();
		} catch {
			refreshError = m.settings_workspaces_refresh_failed();
		}
	}

	function selectTab(next: Tab) {
		tab = next;
		// SvelteKit navigation keeps its history state and the other parameters (#1235).
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(withParams(page.url, { tab: next }), {
			replace: true,
			reset: false
		});
	}

	async function saveGeneral() {
		if (!ws) return;
		saving = true;
		editError = '';
		const sentName = name;
		const sentDescription = description;
		try {
			const { data, error: err } = await client.PATCH('/workspaces/{id}', {
				params: { path: { id: ws.id } },
				// An empty string clears the description; leaving it out would keep the old one (#1247).
				body: { name: sentName.trim(), description: sentDescription.trim() }
			});
			if (err)
				throw new Error(
					apiErrorMessage(err, m.settings_workspaces_detail_could_not_save_the_workspace())
				);
			if (data) {
				ws = data;
				// Normalize a draft that was not edited while the request ran; a newer
				// edit stays.
				if (name === sentName) name = data.name;
				if (description === sentDescription) description = data.description ?? '';
			}
			await workspaceStore.load();
		} catch (e) {
			editError = apiErrorMessage(e);
		} finally {
			saving = false;
		}
	}

	async function saveTarget() {
		if (!ws) return;
		targetSaving = true;
		targetError = '';
		try {
			const { data, error: err } = await client.PATCH('/workspaces/{id}', {
				params: { path: { id: ws.id } },
				body: {
					default_target: {
						binding_id: targetBindingId || null,
						schema: targetSchema.trim() || null
					}
				}
			});
			if (err)
				throw new Error(
					apiErrorMessage(err, m.settings_workspaces_detail_could_not_set_the_default_target())
				);
			if (data) ws = data;
			await load();
		} catch (e) {
			targetError = apiErrorMessage(e);
		} finally {
			targetSaving = false;
		}
	}

	function openRevoke(grant: Access) {
		revokeCatalog = grant;
		revokeOpen = true;
	}

	// The dialogs read the impact when they open, and confirmation waits for it:
	// a missing or failed answer is never shown as zero (#1232).
	async function loadRevokeConsequences(): Promise<string[]> {
		const target = ws && revokeCatalog ? { ws: ws.id, catalog: revokeCatalog.catalog_id } : null;
		if (!target) return [];
		const { data, error: err } = await client.GET(
			'/workspaces/{id}/catalog-access/{catalog_id}/impact',
			{ params: { path: { id: target.ws, catalog_id: target.catalog } } }
		);
		if (err || !data) throw new Error(apiErrorMessage(err));
		return [
			m.settings_workspaces_detail_saved_quer_ies_target_this_catalog({
				value: data.saved_queries
			}),
			m.settings_workspaces_detail_metric_s_use_it({ value: data.metrics }),
			data.default_target_affected
				? m.settings_workspaces_detail_the_workspace_default_target_uses_this()
				: m.settings_workspaces_detail_the_workspace_default_target_is_not(),
			m.settings_workspaces_detail_execution_s_are_running_and_continue({
				value: data.running_executions
			})
		];
	}

	async function loadDeleteConsequences(): Promise<string[]> {
		const { data, error: err } = await client.GET('/workspaces/{id}/impact', {
			params: { path: { id: workspaceId } }
		});
		if (err || !data) throw new Error(apiErrorMessage(err));
		return [
			m.settings_workspaces_detail_space_s_saved_quer_ies_and({
				value: data.spaces,
				value2: data.saved_queries,
				value3: data.metrics
			}),
			m.settings_workspaces_detail_execution_s_must_finish_first({
				value: data.running_executions
			}),
			m.settings_workspaces_detail_grants_and_defaults_are_removed_with()
		];
	}

	async function confirmRevoke() {
		if (!ws || !revokeCatalog) return;
		const { error: err } = await client.DELETE('/workspaces/{id}/catalog-access/{catalog_id}', {
			params: { path: { id: ws.id, catalog_id: revokeCatalog.catalog_id } }
		});
		if (err)
			throw new Error(apiErrorMessage(err, m.settings_workspaces_detail_could_not_revoke_access()));
		catalogAccessStore.changed();
		await load();
	}

	async function actOnPending(item: components['schemas']['CatalogGrantItem'], approve: boolean) {
		acting = true;
		try {
			const { error: err } = approve
				? await client.POST('/catalog-grants/{workspace_id}/{catalog_id}/approve', {
						params: { path: { workspace_id: item.workspace_id, catalog_id: item.catalog_id } }
					})
				: await client.DELETE('/catalog-grants/{workspace_id}/{catalog_id}', {
						params: { path: { workspace_id: item.workspace_id, catalog_id: item.catalog_id } }
					});
			if (err) {
				toasts.error(apiErrorMessage(err));
				return;
			}
			// An approval activates the catalog for this workspace.
			if (approve) catalogAccessStore.changed();
			await load();
		} finally {
			acting = false;
		}
	}

	async function confirmDelete() {
		if (!ws) return;
		const { error: err } = await client.DELETE('/workspaces/{id}', {
			params: { path: { id: ws.id } }
		});
		if (err)
			throw new Error(
				apiErrorMessage(err, m.settings_workspaces_detail_could_not_delete_the_workspace())
			);
		await workspaceStore.load();
		void goto(resolve('sql'));
	}

	// Reload when the URL id changes (#739): SPA navigation between two
	// workspaces of the same route reuses this component, so onMount alone
	// would keep stale data under the new URL.
	$effect(() => {
		const id = workspaceId;
		if (!id) return;
		ws = null;
		void load();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	{#if loading && !ws}
		<Skeleton class="h-24 w-full" />
	{:else if error && !ws}
		<ErrorState
			title={m.settings_workspaces_detail_could_not_load_the_workspace()}
			message={error}
			onretry={load}
		/>
	{:else if ws}
		<div class="mb-4">
			<h1 class="text-xl font-semibold tracking-[-0.3px]">{ws.name}</h1>
			<p class="mt-1 text-[12px] text-slate-600 dark:text-slate-300">
				{m.settings_workspaces_detail_created({
					value:
						ws.type === 'personal'
							? m.settings_workspaces_personal_workspace()
							: m.settings_workspaces_shared_workspace()
				})}
				<RelativeTime at={ws.created_at} />
			</p>
		</div>

		<div
			class="mb-4 flex gap-1 border-b border-border"
			role="tablist"
			aria-label={m.settings_workspaces_detail_workspace_tabs()}
		>
			{#each [['general', m.settings_workspaces_detail_general()], ['target', m.settings_workspaces_default_target()], ['catalogs', m.settings_workspaces_detail_catalogs()], ['members', m.settings_workspaces_detail_members()], ['bi', m.settings_workspaces_detail_bi()], ['activity', m.settings_workspaces_detail_activity()]] as [value, label] (value)}
				<button
					type="button"
					role="tab"
					aria-selected={tab === value}
					class="-mb-px border-b-2 px-3 py-1.5 text-[12px] font-semibold {tab === value
						? 'border-primary text-primary'
						: 'border-transparent text-slate-600 hover:text-text-main dark:text-slate-300'}"
					onclick={() => selectTab(value as Tab)}
				>
					{label}
				</button>
			{/each}
		</div>

		{#if tab === 'general'}
			<div class="max-w-xl rounded-lg border border-border bg-bg-panel p-4">
				<div class="flex flex-col gap-3 text-[12px]">
					<Input
						label={m.settings_workspaces_detail_name()}
						bind:value={name}
						disabled={!canEdit}
					/>
					<Input
						label={m.settings_workspaces_detail_description()}
						bind:value={description}
						disabled={!canEdit}
					/>
					<dl class="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-[11px]">
						<dt class="text-slate-600 dark:text-slate-300">
							{m.settings_workspaces_detail_type()}
						</dt>
						<dd>{ws.type}</dd>
						<dt class="text-slate-600 dark:text-slate-300">
							{m.settings_workspaces_detail_owner()}
						</dt>
						<dd>
							{#if ws.owner_team_id ?? ws.owner_user_id}
								<NamedResource id={(ws.owner_team_id ?? ws.owner_user_id)!} name={ownerName} />
							{:else}
								—
							{/if}
						</dd>
						<dt class="text-slate-600 dark:text-slate-300">
							{m.settings_workspaces_detail_updated()}
						</dt>
						<dd>{ws.updated_at ? new Date(ws.updated_at).toLocaleString() : '—'}</dd>
					</dl>
					{#if editError}<p class="text-danger" role="alert">{editError}</p>{/if}
					{#if canEdit}
						<div class="flex justify-end">
							<Button variant="primary" loading={saving} disabled={saving} onclick={saveGeneral}>
								{m.settings_workspaces_detail_save()}
							</Button>
						</div>
					{/if}
				</div>
			</div>
			{#if canDelete && ws.type === 'shared'}
				<div class="mt-4 max-w-xl rounded-lg border border-danger/40 bg-bg-panel p-4">
					<h2 class="text-[13px] font-semibold text-danger">
						{m.settings_workspaces_detail_danger_zone()}
					</h2>
					<p class="mt-1 text-[11px] text-slate-600 dark:text-slate-300">
						{m.settings_workspaces_detail_deleting_removes_the_workspace_s_spaces()}
					</p>
					<div class="mt-2">
						<Button variant="danger" onclick={() => (deleteOpen = true)}>
							{m.settings_workspaces_detail_delete_workspace()}
						</Button>
					</div>
				</div>
			{/if}
		{:else if tab === 'target'}
			<div class="max-w-xl rounded-lg border border-border bg-bg-panel p-4 text-[12px]">
				<p class="text-[11px] text-slate-600 dark:text-slate-300">
					{m.settings_workspaces_detail_current_default()}
					{#if currentTarget}
						<span class="font-mono">
							{currentTarget.catalog_name} · {currentTarget.engine_name}
						</span>
					{:else}
						{m.settings_workspaces_detail_none()}
					{/if}
				</p>
				<div class="mt-3 flex flex-col gap-3">
					<Select
						label={m.settings_workspaces_detail_default_target()}
						bind:value={targetBindingId}
						disabled={!canSetDefaults}
						options={[
							{ value: '', label: m.settings_workspaces_no_default_the_only_target_applies() },
							...targets.map((target) => ({
								value: target.binding_id,
								label: `${target.catalog_name} · ${target.engine_name}`
							}))
						]}
					/>
					<Input
						label={m.settings_workspaces_detail_default_schema()}
						bind:value={targetSchema}
						disabled={!canSetDefaults}
						class="font-mono"
					/>
					{#if targetError}<p class="text-danger" role="alert">{targetError}</p>{/if}
					{#if canSetDefaults}
						<div class="flex justify-end gap-2">
							<Button
								onclick={() => {
									targetBindingId = '';
									targetSchema = '';
									void saveTarget();
								}}
								disabled={targetSaving}
							>
								{m.settings_workspaces_detail_clear()}
							</Button>
							<Button
								variant="primary"
								loading={targetSaving}
								disabled={targetSaving}
								onclick={saveTarget}
							>
								{m.settings_workspaces_detail_save()}
							</Button>
						</div>
					{/if}
				</div>
			</div>
		{:else if tab === 'catalogs'}
			<div class="mb-3 flex items-center justify-between">
				<p class="text-[12px] text-slate-600 dark:text-slate-300">
					{m.settings_workspaces_detail_catalogs_granted_to_this_workspace_revoking()}
				</p>
				{#if canManageGrants}
					<Button variant="primary" onclick={() => (catalogsOpen = true)}>
						{m.workspace_catalogs_title()}
					</Button>
				{/if}
			</div>
			{#if pending.length > 0}
				<h2 class="mb-2 text-[12px] font-semibold">{m.settings_workspaces_detail_pending()}</h2>
				<div class="mb-3 overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<tbody>
							{#each pending as item (item.catalog_id)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-3 py-1.5">{item.catalog_name ?? item.catalog_id}</td>
									<td class="px-3 py-1.5 text-right">
										<button
											type="button"
											class="mr-3 hover:underline disabled:opacity-50"
											disabled={acting}
											onclick={() => actOnPending(item, true)}
										>
											{m.settings_workspaces_detail_approve()}
										</button>
										<button
											type="button"
											class="text-danger hover:underline disabled:opacity-50"
											disabled={acting}
											onclick={() => actOnPending(item, false)}
										>
											{m.settings_workspaces_detail_decline()}
										</button>
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
			{#if grants.length === 0 && pending.length === 0}
				<EmptyState
					title={m.settings_workspaces_detail_no_catalog_grants()}
					description={m.settings_workspaces_detail_grant_a_catalog_so_the_workspace()}
				/>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.settings_workspaces_detail_catalog()}</th>
								<th class="px-3 py-2">{m.settings_workspaces_detail_granted()}</th>
								<th class="px-3 py-2 text-right">{m.settings_workspaces_detail_actions()}</th>
							</tr>
						</thead>
						<tbody>
							{#each grants as grant (grant.catalog_id)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-3 py-1.5">{grant.catalog_name ?? grant.catalog_id}</td>
									<td class="px-3 py-1.5"><RelativeTime at={grant.granted_at} /></td>
									<td class="px-3 py-1.5 text-right">
										{#if canManageGrants}
											<button
												type="button"
												class="text-danger hover:underline"
												onclick={() => openRevoke(grant)}
											>
												{m.settings_workspaces_detail_revoke()}
											</button>
										{/if}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{:else if tab === 'members'}
			{#if refreshError}
				<div class="mb-2 flex items-center gap-2 text-[12px]">
					<p class="text-danger" role="alert">{refreshError}</p>
					<Button size="sm" onclick={refreshWorkspace}>{m.common_retry()}</Button>
				</div>
			{/if}
			<WorkspaceMembers
				workspaceId={ws.id}
				personal={ws.type === 'personal'}
				canManage={!!ws.allowed_actions?.includes('manage_members')}
				onchange={refreshWorkspace}
			/>
		{:else if tab === 'bi'}
			<WorkspaceBIAccess workspaceId={ws.id} {canEdit} onchange={refreshWorkspace} />
		{:else if tab === 'activity'}
			<ActivityPanel
				resourceType="workspace"
				resourceId={workspaceId}
				title={m.settings_workspaces_detail_workspace_activity()}
			/>
		{/if}
	{/if}
</div>

{#if catalogsOpen && ws}
	<Modal bind:open={catalogsOpen} title={m.workspace_catalogs_title()} size="lg">
		{#key workspaceId}
			<WorkspaceCatalogs workspace={ws} onchange={() => void load()} />
		{/key}
	</Modal>
{/if}

<ConfirmDialog
	bind:open={revokeOpen}
	title={m.common_revoke_catalog_access()}
	resourceName={revokeCatalog?.catalog_name ?? ''}
	confirmLabel={m.settings_workspaces_detail_revoke()}
	loadConsequences={loadRevokeConsequences}
	onconfirm={confirmRevoke}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title={m.settings_workspaces_delete_workspace()}
	resourceName={ws?.name ?? ''}
	confirmLabel={m.settings_workspaces_detail_delete_workspace()}
	typeToConfirm
	loadConsequences={loadDeleteConsequences}
	onconfirm={confirmDelete}
/>
