<script lang="ts">
	import { onMount } from 'svelte';
	import { m } from '#lib/paraglide/messages.js';
	import Badge from '#lib/ui/Badge.svelte';
	import RelativeTime from './RelativeTime.svelte';
	import { expiryState, usageState } from './credentialState';

	// When a credential was created, when it ends and when it was last used
	// (#1275). The last use is approximate by design: the server writes it at
	// most once every few minutes, and says so here instead of hiding it.
	let {
		credential
	}: {
		credential: {
			created_at: string;
			expires_at?: string | null;
			last_used_at?: string | null;
			usage_tracked: boolean;
		};
	} = $props();

	// A clock, so a badge follows the credential from "soon" to "expired"
	// while the page stays open.
	let now = $state(Date.now());
	onMount(() => {
		const timer = setInterval(() => (now = Date.now()), 30_000);
		return () => clearInterval(timer);
	});

	const expiry = $derived(expiryState(credential.expires_at, now));
	const usage = $derived(usageState(credential));
</script>

<span class="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-text-muted">
	<span>{m.credential_created()} <RelativeTime at={credential.created_at} /></span>
	<span class="inline-flex items-center gap-1.5">
		{#if credential.expires_at}
			{#if expiry === 'expired'}
				<Badge tone="danger">{m.credential_expired()}</Badge>
			{:else if expiry === 'soon'}
				<Badge tone="warning">{m.credential_expires_soon()}</Badge>
			{/if}
			{expiry === 'expired' ? '' : m.credential_expires()}
			<RelativeTime at={credential.expires_at} />
		{:else}
			{m.credential_never_expires()}
		{/if}
	</span>
	<span
		class="inline-flex items-center gap-1"
		title={usage === 'unknown' ? m.credential_unknown_hint() : m.credential_last_used_hint()}
	>
		{#if usage === 'used' && credential.last_used_at}
			{m.credential_last_used()} <RelativeTime at={credential.last_used_at} />
		{:else if usage === 'never'}
			{m.credential_never_used()}
		{:else}
			{m.credential_use_unknown()}
		{/if}
	</span>
</span>
