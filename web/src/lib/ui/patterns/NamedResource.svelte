<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import CopyButton from './CopyButton.svelte';

	// A resource shown by its name, with its id one click away for support and
	// the API. A resource that is gone, or that the caller may not see, has no
	// name: it says so and shows only the id (#1251).
	let {
		id,
		name,
		href,
		mono = false
	}: {
		id: string;
		name?: string | null;
		/** Where the resource lives, when the caller can open it. */
		href?: string;
		mono?: boolean;
	} = $props();
</script>

<span class="inline-flex flex-wrap items-center gap-1">
	{#if name}
		{#if href}
			<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -- the caller resolves the link -->
			<a class="font-medium text-primary hover:underline" {href}>{name}</a>
		{:else}
			<span class:font-mono={mono}>{name}</span>
		{/if}
	{:else}
		<span class="text-text-muted">{m.resource_unavailable()}</span>
		<span class="font-mono text-[10px] text-text-muted">{id}</span>
	{/if}
	<CopyButton value={id} label={m.resource_id()} />
</span>
