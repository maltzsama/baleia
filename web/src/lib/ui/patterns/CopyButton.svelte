<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '../Button.svelte';
	import { toasts } from '../toasts.svelte.js';

	let {
		value,
		label = 'value',
		text,
		size = 'sm'
	}: {
		value: string;
		label?: string;
		/** Visible text; when set, the control is a labelled secondary button. */
		text?: string;
		/** Size of the labelled button; ignored for the icon-only control. */
		size?: 'sm' | 'md';
	} = $props();

	let copied = $state(false);

	async function copy() {
		try {
			await navigator.clipboard.writeText(value);
			copied = true;
			toasts.success(m.components_resultgrid_copied_to_clipboard());
			setTimeout(() => (copied = false), 1500);
		} catch {
			toasts.error(m.components_resultgrid_could_not_copy_to_the_clipboard());
		}
	}
</script>

{#if text}
	<!-- A copy control next to other copy controls needs visible text (FD17). -->
	<Button variant="secondary" {size} onclick={copy}>
		{#if copied}
			<CheckIcon class="h-3.5 w-3.5" aria-hidden="true" />
		{:else}
			<CopyIcon class="h-3.5 w-3.5" aria-hidden="true" />
		{/if}
		{text}
	</Button>
{:else}
	<button
		type="button"
		class="inline-flex items-center gap-1 rounded px-1 text-text-muted transition-colors hover:text-text-main"
		aria-label={m.copybutton_copy({ label })}
		title={m.copybutton_copy({ label })}
		onclick={copy}
	>
		{#if copied}
			<CheckIcon class="h-3.5 w-3.5" aria-hidden="true" />
		{:else}
			<CopyIcon class="h-3.5 w-3.5" aria-hidden="true" />
		{/if}
	</button>
{/if}
