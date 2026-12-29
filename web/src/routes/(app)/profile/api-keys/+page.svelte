<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import type { components } from '#lib/api/schema.js';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import ApiKeyUsage from '#lib/ui/patterns/ApiKeyUsage.svelte';
	import OneTimeSecret from '#lib/ui/patterns/OneTimeSecret.svelte';
	import CredentialReplaceGuide from '#lib/ui/patterns/CredentialReplaceGuide.svelte';
	import CredentialUsage from '#lib/ui/patterns/CredentialUsage.svelte';
	import { usedRecently } from '#lib/ui/patterns/credentialState.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';

	type ApiKey = components['schemas']['ApiKey'];

	let keys = $state<ApiKey[]>([]);
	let loading = $state(true);
	let error = $state('');

	let createOpen = $state(false);
	let name = $state('');
	let expires = $state('');
	let creating = $state(false);
	let createError = $state('');

	let secret = $state<string | null>(null);
	let secretOpen = $state(false);

	let revokeTarget = $state<ApiKey | null>(null);
	let revokeOpen = $state(false);

	async function load() {
		loading = true;
		error = '';
		try {
			const { data, error: err } = await client.GET('/api-keys');
			if (err || !data) {
				error = apiErrorMessage(err, m.settings_api_keys_could_not_load_api_keys());
				return;
			}
			keys = data;
		} catch {
			error = m.settings_api_keys_could_not_load_api_keys();
		} finally {
			loading = false;
		}
	}

	onMount(load);

	async function createKey() {
		creating = true;
		createError = '';
		try {
			const expiresAt = expires ? new Date(`${expires}T23:59:59Z`).toISOString() : undefined;
			const { data, error: err } = await client.POST('/api-keys', {
				body: { name, expires_at: expiresAt ?? null }
			});
			if (err || !data) {
				createError = apiErrorMessage(err, m.settings_api_keys_could_not_create_the_key());
				return;
			}
			createOpen = false;
			name = '';
			expires = '';
			// The secret lives only in this modal until it is acknowledged (#287).
			secret = data.secret;
			secretOpen = true;
			await load();
		} finally {
			creating = false;
		}
	}

	function askRevoke(key: ApiKey) {
		revokeTarget = key;
		revokeOpen = true;
	}

	async function confirmRevoke() {
		if (!revokeTarget) return;
		const { error: err } = await client.DELETE('/api-keys/{id}', {
			params: { path: { id: revokeTarget.id } }
		});
		if (err) throw new Error(apiErrorMessage(err, m.settings_api_keys_could_not_revoke_the_key()));
		toasts.success(m.settings_api_keys_api_key_revoked());
		await load();
	}
</script>

<div class="flex-1 overflow-y-auto p-7">
	<!-- Lists and tables use the full width (#468). -->
	<div class="w-full">
		<div class="flex flex-wrap items-end justify-between gap-3">
			<div>
				<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.settings_api_keys_api_keys()}</h1>
				<p class="mt-1 text-[13px] text-text-muted">
					{m.settings_api_keys_keys_authenticate_scripts_and_agents_as_yo()}
				</p>
			</div>
			<Button variant="primary" onclick={() => (createOpen = true)}>
				{m.settings_api_keys_create_key()}
			</Button>
		</div>

		{#if loading}
			<div class="mt-6 flex flex-col gap-2">
				<Skeleton height="3rem" />
				<Skeleton height="3rem" />
			</div>
		{:else if error}
			<div class="mt-6">
				<ErrorState
					title={m.settings_api_keys_could_not_load_api_keys_2()}
					message={error}
					onretry={load}
				/>
			</div>
		{:else if keys.length === 0}
			<div class="mt-6">
				<EmptyState
					title={m.settings_api_keys_no_api_keys()}
					description={m.settings_api_keys_create_a_key_to_call_the()}
				/>
			</div>
		{:else}
			<div class="mt-6"><CredentialReplaceGuide /></div>
			<div class="mt-3 overflow-hidden rounded-lg border border-border bg-bg-panel">
				{#each keys as key (key.id)}
					<div
						class="flex flex-wrap items-center justify-between gap-3 border-b border-border p-3 last:border-0"
					>
						<div>
							<div class="font-medium">{key.name}</div>
							<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
								<code class="text-[11px] text-text-muted">{key.key_prefix}…</code>
								<CredentialUsage credential={key} />
							</div>
						</div>
						<Button size="sm" variant="danger" onclick={() => askRevoke(key)}>
							{m.settings_api_keys_revoke()}
						</Button>
					</div>
				{/each}
			</div>
		{/if}
	</div>
</div>

<Modal bind:open={createOpen} title={m.settings_api_keys_create_api_key()}>
	<div class="flex flex-col gap-3">
		{#if createError}
			<p class="rounded-md border border-danger/40 bg-danger/5 px-3 py-2 text-[12px] text-danger">
				{createError}
			</p>
		{/if}
		<Input label={m.common_name()} bind:value={name} placeholder={m.common_ci_pipeline()} />
		<Input label={m.settings_api_keys_expires_optional()} type="date" bind:value={expires} />
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (createOpen = false)}>{m.common_cancel()}</Button>
			<Button variant="primary" loading={creating} onclick={createKey}>
				{m.settings_api_keys_create_key()}
			</Button>
		</div>
	{/snippet}
</Modal>

<OneTimeSecret
	bind:open={secretOpen}
	secret={secret ?? ''}
	title={m.settings_api_keys_copy_this_api_key_now()}
	onacknowledge={() => (secret = null)}
>
	{#snippet details()}
		<ApiKeyUsage secret={secret ?? ''} />
	{/snippet}
</OneTimeSecret>

<ConfirmDialog
	bind:open={revokeOpen}
	title={m.settings_api_keys_revoke_api_key()}
	resourceName={revokeTarget?.name ?? ''}
	consequences={[
		m.settings_api_keys_any_script_or_agent_using_this(),
		...(usedRecently(revokeTarget?.last_used_at) ? [m.credential_revoke_recently_used()] : []),
		m.settings_api_keys_the_key_cannot_be_recovered_create_a_new_o()
	]}
	confirmLabel={m.settings_api_keys_revoke_key()}
	onconfirm={confirmRevoke}
/>
