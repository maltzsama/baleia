<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { describeError } from '#lib/errors/catalog.js';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';

	// Takes the place of rows that are not shown: not a failure to retry, so it
	// says why and offers what the page can do about it.
	let {
		code,
		onopen,
		onrunagain
	}: {
		/** The errors catalog code of the refusal. */
		code: string;
		onopen?: () => void;
		onrunagain?: () => void;
	} = $props();

	const described = $derived(describeError(code, 'results'));
</script>

<div role="status">
	<EmptyState
		title={described.title}
		description={[described.explanation, described.remediation].filter(Boolean).join(' ')}
	>
		{#if onopen}
			<Button size="sm" onclick={onopen}>{m.history_open_in_editor()}</Button>
		{/if}
		{#if onrunagain}
			<Button size="sm" variant="primary" onclick={onrunagain}>{m.explore_run_again()}</Button>
		{/if}
	</EmptyState>
</div>
