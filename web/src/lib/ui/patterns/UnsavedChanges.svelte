<script lang="ts">
	// Guards a page with a form (#1236): leaving it in the app asks first, and a
	// reload or closing the tab triggers the browser's own prompt. It asks only
	// while `dirty`; a page that saved calls markClean() before it navigates.
	import { beforeNavigate, goto } from '$app/navigation';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '../Button.svelte';
	import Modal from '../Modal.svelte';

	let { dirty }: { dirty: boolean } = $props();

	let asking = $state(false);
	let target: URL | null = null;
	let leaving = false;

	beforeNavigate(({ cancel, to, willUnload }) => {
		// Leaving the app altogether is the browser's prompt (onbeforeunload).
		if (!dirty || leaving || willUnload || !to) return;
		cancel();
		target = to.url;
		asking = true;
	});

	function onBeforeUnload(event: BeforeUnloadEvent) {
		if (!dirty || leaving) return;
		event.preventDefault();
		// Some browsers only prompt when returnValue is set.
		event.returnValue = '';
	}

	async function discard() {
		const url = target;
		asking = false;
		target = null;
		if (!url) return;
		leaving = true;
		try {
			if (url.origin === window.location.origin) {
				// eslint-disable-next-line svelte/no-navigation-without-resolve
				await goto(url.pathname + url.search + url.hash);
			} else {
				window.location.assign(url.href);
			}
		} finally {
			leaving = false;
		}
	}
</script>

<svelte:window onbeforeunload={onBeforeUnload} />

<Modal bind:open={asking} title={m.unsaved_title()}>
	<p class="text-[13px] text-text-muted">{m.unsaved_message()}</p>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (asking = false)}>{m.unsaved_keep()}</Button>
			<Button variant="danger" onclick={discard}>{m.unsaved_discard()}</Button>
		</div>
	{/snippet}
</Modal>
