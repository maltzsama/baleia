<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import Button from './Button.svelte';

	let {
		title = m.unsaved_title(),
		message = m.unsaved_message(),
		keepLabel = m.unsaved_keep(),
		discardLabel = m.unsaved_discard(),
		onkeep,
		ondiscard
	}: {
		title?: string;
		message?: string;
		keepLabel?: string;
		discardLabel?: string;
		onkeep: () => void;
		ondiscard: () => void;
	} = $props();

	const uid = $props.id();

	// The prompt appears because the user tried to leave, so the safe answer
	// takes focus.
	function focusKeep(el: HTMLElement) {
		el.querySelector('button')?.focus();
	}
</script>

<div
	role="alertdialog"
	aria-labelledby="{uid}-title"
	aria-describedby="{uid}-message"
	class="border-t border-border bg-bg-toolbar px-5 py-3.5"
>
	<p id="{uid}-title" class="text-[13px] font-semibold">{title}</p>
	<p id="{uid}-message" class="mt-1 text-[12px] text-text-muted">{message}</p>
	<div class="mt-3 flex justify-end gap-2" {@attach focusKeep}>
		<Button onclick={onkeep}>{keepLabel}</Button>
		<Button variant="danger" onclick={ondiscard}>{discardLabel}</Button>
	</div>
</div>
