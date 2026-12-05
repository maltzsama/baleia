<script lang="ts">
	// Baleia service accounts (#653): non-human principals agents and other
	// clients sign in as. A global admin manages all of them; a workspace admin
	// those created in their workspace. The server decides; this page follows.
	import { onMount, tick } from 'svelte';
	import { m } from '#lib/paraglide/messages.js';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import { canGlobal } from '#lib/authz/can.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import ApiKeyUsage from '#lib/ui/patterns/ApiKeyUsage.svelte';
	import CredentialReplaceGuide from '#lib/ui/patterns/CredentialReplaceGuide.svelte';
	import CredentialUsage from '#lib/ui/patterns/CredentialUsage.svelte';
	import { usedRecently } from '#lib/ui/patterns/credentialState.js';
	import OneTimeSecret from '#lib/ui/patterns/OneTimeSecret.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	type ServiceAccount = components['schemas']['ServiceAccount'];
	type Token = components['schemas']['ApiKey'];
	type Provider = components['schemas']['AuthProvider'];
	type Role = components['schemas']['WorkspaceRole'];

	let accounts = $state.raw<ServiceAccount[]>([]);
	let providers = $state.raw<Provider[]>([]);
	let loading = $state(true);
	let loadError = $state('');

	let createOpen = $state(false);
	let name = $state('');
	let description = $state('');
	let workspaceId = $state('');
	let role = $state<Role>('viewer');
	let providerId = $state('');
	let clientId = $state('');
	let saving = $state(false);
	let formError = $state('');

	let selected = $state<ServiceAccount | null>(null);
	let tokens = $state.raw<Token[]>([]);
	let tokenName = $state('');
	let tokenError = $state('');
	let secret = $state('');
	let secretOpen = $state(false);
	let revokeOpen = $state(false);
	let revoking = $state<Token | null>(null);
	// The account the token being revoked belongs to: the revoke goes to it, not
	// to whichever account is selected when the dialog is confirmed (#1256).
	let revokingFor = $state('');
	let deleteOpen = $state(false);
	let tokensLoading = $state(false);
	let details = $state<HTMLElement>();
	// Only the answer for the account last chosen may fill the token list.
	const tokenLoads = createLatest();
	// Counts selections: a completion from an earlier visit to the same account
	// must not touch the form of this one.
	let selections = 0;
	// The account a freshly issued secret belongs to, named in its dialog.
	let secretFor = $state('');

	// Global admins manage every service account (users are theirs to manage).
	const isAdmin = $derived(canGlobal(authStore.user, 'manage_users'));
	const adminWorkspaces = $derived(
		workspaceStore.workspaces.filter((w) => w.allowed_actions?.includes('manage_members'))
	);
	const oidcProviders = $derived(providers.filter((p) => p.type === 'oidc'));
	const roleOptions = $derived([
		{ value: 'viewer', label: m.workspace_role_viewer() },
		{ value: 'editor', label: m.workspace_role_editor() },
		{ value: 'admin', label: m.workspace_role_admin() }
	]);

	async function load() {
		loading = true;
		loadError = '';
		try {
			const [list, provs] = await Promise.all([
				client.GET('/service-accounts'),
				client.GET('/auth/providers'),
				workspaceStore.load()
			]);
			if (list.error) throw list.error;
			accounts = list.data ?? [];
			providers = provs.data ?? [];
		} catch (e) {
			loadError = apiErrorMessage(e, m.service_accounts_load_failed());
		} finally {
			loading = false;
		}
	}

	function openCreate() {
		name = '';
		description = '';
		workspaceId = isAdmin ? '' : (adminWorkspaces[0]?.id ?? '');
		role = 'viewer';
		providerId = '';
		clientId = '';
		formError = '';
		createOpen = true;
	}

	async function create(event: SubmitEvent) {
		event.preventDefault();
		if (saving) return;
		saving = true;
		formError = '';
		try {
			const { data, error } = await client.POST('/service-accounts', {
				body: {
					name: name.trim(),
					description: description.trim() || undefined,
					workspace_id: workspaceId || undefined,
					role: workspaceId ? role : undefined,
					identity_provider_id: providerId || undefined,
					client_id: providerId ? clientId.trim() : undefined
				}
			});
			if (error) {
				formError = apiErrorMessage(error, m.service_accounts_save_failed());
				return;
			}
			createOpen = false;
			await load();
			if (data) await select(data);
		} catch (e) {
			formError = apiErrorMessage(e, m.service_accounts_save_failed());
		} finally {
			saving = false;
		}
	}

	// Choosing an account starts its details from nothing: the tokens, forms,
	// errors and pending actions of the previous one never carry over, and the
	// details take focus so the change is announced and reachable (#1256).
	async function select(account: ServiceAccount) {
		tokenLoads.cancel();
		selections++;
		selected = account;
		tokens = [];
		tokenName = '';
		tokenError = '';
		revoking = null;
		revokingFor = '';
		revokeOpen = false;
		deleteOpen = false;
		providerId = account.identity_provider_id ?? '';
		clientId = account.client_id ?? '';
		void tick().then(() => {
			details?.focus();
			details?.scrollIntoView?.({ block: 'nearest' });
		});
		await loadTokens(account);
	}

	async function loadTokens(account: ServiceAccount) {
		const current = tokenLoads.begin();
		tokensLoading = true;
		try {
			const { data, error } = await client.GET('/service-accounts/{id}/tokens', {
				params: { path: { id: account.id } }
			});
			if (error) throw error;
			if (current()) tokens = data ?? [];
		} catch (e) {
			if (current()) tokenError = apiErrorMessage(e, m.service_accounts_load_failed());
		} finally {
			if (current()) tokensLoading = false;
		}
	}

	async function saveLink(event: SubmitEvent) {
		event.preventDefault();
		const account = selected;
		if (!account) return;
		tokenError = '';
		const visit = selections;
		const stillSelected = () => visit === selections;
		const body = {
			name: account.name,
			description: account.description ?? null,
			identity_provider_id: providerId || null,
			client_id: providerId ? clientId.trim() : null
		};
		try {
			const { data, error } = await client.PATCH('/service-accounts/{id}', {
				params: { path: { id: account.id } },
				body
			});
			if (error) {
				if (stillSelected()) tokenError = apiErrorMessage(error, m.service_accounts_save_failed());
				return;
			}
			if (data && stillSelected() && selected?.id === account.id) selected = data;
			// The save went through whichever account is on screen now: refresh the
			// list so reopening this account shows what was saved.
			await load();
		} catch (e) {
			if (stillSelected()) tokenError = apiErrorMessage(e, m.service_accounts_save_failed());
		}
	}

	async function issueToken(event: SubmitEvent) {
		event.preventDefault();
		const account = selected;
		if (!account || !tokenName.trim()) return;
		tokenError = '';
		const visit = selections;
		const stillSelected = () => visit === selections;
		try {
			const { data, error } = await client.POST('/service-accounts/{id}/tokens', {
				params: { path: { id: account.id } },
				body: { name: tokenName.trim() }
			});
			// A secret that was issued is shown whichever account is on screen now
			// (FD8: shown once); the rest of the form follows the selection.
			if (data) {
				secret = data.secret;
				secretFor = account.name;
				secretOpen = true;
			}
			if (stillSelected()) {
				if (error) {
					tokenError = apiErrorMessage(error, m.service_accounts_save_failed());
					return;
				}
				tokenName = '';
			}
			// A token that was issued is in the list of its account whenever that
			// account is the one on screen, even in a later visit to it.
			if (!error && selected?.id === account.id) await loadTokens(account);
		} catch (e) {
			if (stillSelected()) tokenError = apiErrorMessage(e, m.service_accounts_save_failed());
		}
	}

	async function revoke() {
		const token = revoking;
		const accountId = revokingFor;
		if (!token || !accountId) return;
		const { error } = await client.DELETE('/service-accounts/{id}/tokens/{token_id}', {
			params: { path: { id: accountId, token_id: token.id } }
		});
		if (error) throw error;
		if (selected?.id !== accountId) return;
		revoking = null;
		revokingFor = '';
		await loadTokens(selected);
	}

	async function remove() {
		if (!selected) return;
		const { error } = await client.DELETE('/service-accounts/{id}', {
			params: { path: { id: selected.id } }
		});
		if (error) throw error;
		selected = null;
		// A save or token request of the deleted account must not bring it back.
		selections++;
		tokenLoads.cancel();
		await load();
	}

	onMount(() => {
		void load();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="flex flex-col gap-4 text-[12px]">
		<div class="flex items-start justify-between gap-3">
			<div>
				<h1 class="text-xl font-semibold tracking-[-0.3px]">
					{m.settings_sections_service_accounts()}
				</h1>
				<p class="mt-1 max-w-2xl text-[13px] text-text-muted">{m.service_accounts_intro()}</p>
			</div>
			{#if isAdmin || adminWorkspaces.length > 0}
				<Button variant="primary" onclick={openCreate}>{m.service_accounts_new()}</Button>
			{/if}
		</div>

		{#if loading}
			<Skeleton height="6rem" />
		{:else if loadError}
			<ErrorState message={loadError} onretry={load} />
		{:else if accounts.length === 0}
			<EmptyState title={m.service_accounts_none()} description={m.service_accounts_none_hint()} />
		{:else}
			<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
				<table class="w-full text-left text-[11px]">
					<thead
						class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
					>
						<tr>
							<th class="px-3 py-2">{m.service_accounts_name()}</th>
							<th class="px-3 py-2">{m.service_accounts_signs_in_as()}</th>
							<th class="px-3 py-2">{m.service_accounts_created()}</th>
							<th class="px-3 py-2"><span class="sr-only">{m.common_action()}</span></th>
						</tr>
					</thead>
					<tbody>
						{#each accounts as account (account.id)}
							<tr class="border-b border-border/60 last:border-b-0">
								<td class="px-3 py-1.5">
									<div class="font-medium">{account.name}</div>
									<div class="font-mono text-[10px] text-slate-600 dark:text-slate-300">
										{account.email}
									</div>
								</td>
								<td class="px-3 py-1.5">
									{account.client_id
										? m.service_accounts_idp_client({ client: account.client_id })
										: m.service_accounts_baleia_tokens_only()}
								</td>
								<td class="px-3 py-1.5"><RelativeTime at={account.created_at} /></td>
								<td class="px-3 py-1.5 text-right">
									<Button size="sm" variant="primary" onclick={() => select(account)}>
										{m.service_accounts_manage()}
									</Button>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}

		{#if selected}
			<section
				bind:this={details}
				tabindex="-1"
				aria-labelledby="service-account-details-title"
				class="flex flex-col gap-3 rounded-lg border border-border bg-bg-panel p-3 outline-none focus-visible:ring-2 focus-visible:ring-primary"
			>
				<div class="flex items-center justify-between gap-2">
					<h2 id="service-account-details-title" class="text-[14px] font-semibold">
						{selected.name}
					</h2>
					<Button size="sm" variant="danger" onclick={() => (deleteOpen = true)}>
						{m.service_accounts_delete()}
					</Button>
				</div>
				<p class="text-slate-600 dark:text-slate-300">
					{m.service_accounts_membership_hint({ email: selected.email })}
				</p>

				<form class="flex flex-wrap items-end gap-2" onsubmit={saveLink}>
					<Select
						label={m.service_accounts_identity_provider()}
						bind:value={providerId}
						options={[
							{ value: '', label: m.service_accounts_no_identity_provider() },
							...oidcProviders.map((p) => ({ value: p.id, label: p.name }))
						]}
					/>
					{#if providerId}
						<Input label={m.service_accounts_client_id()} bind:value={clientId} required />
					{/if}
					<Button type="submit">{m.common_save()}</Button>
				</form>

				<h3 class="text-[12px] font-semibold">{m.service_accounts_tokens()}</h3>
				<form class="flex flex-wrap items-end gap-2" onsubmit={issueToken}>
					<Input label={m.service_accounts_token_name()} bind:value={tokenName} required />
					<Button type="submit" variant="primary" disabled={!tokenName.trim()}>
						{m.service_accounts_issue_token()}
					</Button>
				</form>
				{#if tokenError}<p class="text-danger" role="alert">{tokenError}</p>{/if}
				{#if tokensLoading && tokens.length === 0}
					<Skeleton height="2rem" />
				{:else if tokens.length === 0}
					<p class="text-slate-600 dark:text-slate-300">{m.service_accounts_no_tokens()}</p>
				{:else}
					<CredentialReplaceGuide />
					<ul class="flex flex-col gap-2">
						{#each tokens as token (token.id)}
							<li class="flex items-center justify-between gap-2">
								<span class="flex flex-col gap-0.5">
									<span>
										{token.name}
										<span class="font-mono text-slate-600 dark:text-slate-300">
											{token.key_prefix}…
										</span>
									</span>
									<CredentialUsage credential={token} />
								</span>
								<Button
									size="sm"
									variant="ghost"
									onclick={() => {
										revoking = token;
										revokingFor = selected?.id ?? '';
										revokeOpen = true;
									}}
								>
									{m.service_accounts_revoke()}
								</Button>
							</li>
						{/each}
					</ul>
				{/if}
			</section>
		{/if}
	</div>
</div>

<Modal bind:open={createOpen} title={m.service_accounts_new()}>
	<form class="flex flex-col gap-3 text-[12px]" onsubmit={create}>
		<Input label={m.service_accounts_name()} bind:value={name} required />
		<Input label={m.service_accounts_description()} bind:value={description} />
		<Select
			label={m.service_accounts_workspace()}
			bind:value={workspaceId}
			options={[
				...(isAdmin ? [{ value: '', label: m.service_accounts_no_workspace() }] : []),
				...adminWorkspaces.map((w) => ({ value: w.id, label: w.name }))
			]}
		/>
		{#if workspaceId}
			<Select label={m.workspace_members_role()} bind:value={role} options={roleOptions} />
		{/if}
		<Select
			label={m.service_accounts_identity_provider()}
			bind:value={providerId}
			options={[
				{ value: '', label: m.service_accounts_no_identity_provider() },
				...oidcProviders.map((p) => ({ value: p.id, label: p.name }))
			]}
		/>
		{#if providerId}
			<Input label={m.service_accounts_client_id()} bind:value={clientId} required />
		{/if}
		{#if formError}<p class="text-danger" role="alert">{formError}</p>{/if}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (createOpen = false)}>{m.common_cancel()}</Button>
			<Button type="submit" variant="primary" disabled={saving || !name.trim()}>
				{m.service_accounts_create()}
			</Button>
		</div>
	</form>
</Modal>

<OneTimeSecret
	bind:open={secretOpen}
	{secret}
	title={secretFor
		? m.service_accounts_secret_title({ account: secretFor })
		: m.onetimesecret_copy_this_secret_now()}
	onacknowledge={() => {
		secret = '';
		secretFor = '';
	}}
>
	{#snippet details()}
		<ApiKeyUsage {secret} />
	{/snippet}
</OneTimeSecret>

<ConfirmDialog
	bind:open={revokeOpen}
	title={m.service_accounts_revoke()}
	resourceName={revoking?.name ?? ''}
	consequences={[
		m.service_accounts_revoke_consequence(),
		...(usedRecently(revoking?.last_used_at) ? [m.credential_revoke_recently_used()] : [])
	]}
	onconfirm={revoke}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title={m.service_accounts_delete()}
	resourceName={selected?.name ?? ''}
	consequences={[m.service_accounts_delete_consequence()]}
	typeToConfirm
	onconfirm={remove}
/>
