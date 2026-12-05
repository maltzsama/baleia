<script lang="ts">
	// A link that leaves the app (#1260): it opens in a new tab without handing
	// the page its opener, shows an icon, and says so to a screen reader.
	import ExternalLinkIcon from '@lucide/svelte/icons/external-link';
	import { m } from '#lib/paraglide/messages.js';
	import type { Snippet } from 'svelte';

	let {
		href,
		label,
		children,
		class: className = ''
	}: {
		href: string;
		/** A fuller name than the visible text, for a screen reader; it starts with that text. */
		label?: string;
		children: Snippet;
		class?: string;
	} = $props();
</script>

<!-- An address outside the app cannot go through resolve(). -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
<a
	{href}
	aria-label={label ? `${label} (${m.externallink_opens_in_a_new_tab()})` : undefined}
	target="_blank"
	rel="noopener noreferrer"
	class="inline-flex items-center gap-1 text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary {className}"
>
	{@render children()}
	<ExternalLinkIcon class="h-3 w-3 shrink-0" aria-hidden="true" />
	{#if !label}<span class="sr-only">({m.externallink_opens_in_a_new_tab()})</span>{/if}
</a>
<!-- eslint-enable svelte/no-navigation-without-resolve -->
