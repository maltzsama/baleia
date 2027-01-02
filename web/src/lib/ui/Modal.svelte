<script lang="ts">
	import XIcon from '@lucide/svelte/icons/x';
	import { m } from '#lib/paraglide/messages.js';
	import type { Snippet } from 'svelte';
	import DiscardPrompt from './DiscardPrompt.svelte';

	let {
		open = $bindable(false),
		title,
		size = 'md',
		flush = false,
		dirty = false,
		locked = false,
		discard,
		onclose,
		children,
		footer
	}: {
		open?: boolean;
		title: string;
		/** md for forms; lg and xl for content such as previews and results. */
		size?: 'md' | 'lg' | 'xl';
		/** The body fills a fixed height with no padding (a results panel). */
		flush?: boolean;
		/**
		 * There is something to lose. Esc, the close button and requestClose() then
		 * ask first; every other way of closing is the caller's own decision (#1236).
		 */
		dirty?: boolean;
		/** A request is in flight: Esc and the close button do nothing until it ends. */
		locked?: boolean;
		/** The words of that question; the defaults speak of unsaved changes. */
		discard?: { title: string; message: string; keep: string; confirm: string };
		onclose?: () => void;
		children: Snippet<[{ requestClose: () => void }]>;
		footer?: Snippet<[{ requestClose: () => void }]>;
	} = $props();

	// The dialog is named by its title.
	const uid = $props.id();
	const titleId = `${uid}-title`;
	const widths = { md: 'max-w-[480px]', lg: 'max-w-[900px]', xl: 'max-w-[1100px]' };

	let dialogEl: HTMLDialogElement | undefined = $state();
	let previouslyFocused: HTMLElement | null = null;

	// The native <dialog> owns the focus trap and Esc handling; this effect only
	// mirrors the `open` prop onto showModal()/close().
	$effect(() => {
		if (!dialogEl) return;
		if (open && !dialogEl.open) {
			previouslyFocused = document.activeElement as HTMLElement | null;
			dialogEl.showModal();
		} else if (!open && dialogEl.open) {
			dialogEl.close();
		}
	});

	let confirming = $state(false);

	function close() {
		confirming = false;
		dialogEl?.close();
	}

	// Closes at once, or asks first while there is something to lose.
	function requestClose() {
		if (locked) return;
		if (dirty) confirming = true;
		else close();
	}

	// Esc: ask instead of closing; Esc on the question goes back to editing.
	function onCancel(event: Event) {
		if (locked) {
			event.preventDefault();
			return;
		}
		if (!dirty) return;
		event.preventDefault();
		confirming = !confirming;
	}

	function handleClose() {
		confirming = false;
		// Chromium can stop honoring preventDefault on cancel after repeated Esc:
		// reopen the dialog when it closes while a request is in flight.
		if (open && locked) {
			if (dialogEl && !dialogEl.open) dialogEl.showModal();
			return;
		}
		open = false;
		previouslyFocused?.focus();
		previouslyFocused = null;
		onclose?.();
	}
</script>

<dialog
	bind:this={dialogEl}
	onclose={handleClose}
	oncancel={onCancel}
	aria-labelledby={titleId}
	class="m-auto w-full {widths[
		size
	]} rounded-xl border border-border bg-bg-panel p-0 text-text-main shadow-[0_24px_64px_rgba(0,0,0,.2)] backdrop:bg-black/40"
>
	{#if open}
		<div class="flex flex-col {flush ? 'h-[80vh]' : 'max-h-[85vh]'}">
			<header class="flex items-center border-b border-border px-5 py-[18px]">
				<h2 id={titleId} class="flex-1 text-sm font-semibold">{title}</h2>
				<button
					type="button"
					class="flex h-[26px] w-[26px] items-center justify-center rounded-md text-text-muted hover:bg-bg-toolbar hover:text-text-main disabled:opacity-50"
					disabled={locked}
					onclick={requestClose}
					aria-label={m.common_close()}
				>
					<XIcon class="h-4 w-4" />
				</button>
			</header>
			<div class={flush ? 'flex min-h-0 flex-1 flex-col' : 'overflow-y-auto p-5'}>
				{@render children({ requestClose })}
			</div>
			{#if footer}
				<footer class="border-t border-border px-5 py-3.5">
					{@render footer({ requestClose })}
				</footer>
			{/if}
			{#if confirming}
				<DiscardPrompt
					title={discard?.title}
					message={discard?.message}
					keepLabel={discard?.keep}
					discardLabel={discard?.confirm}
					onkeep={() => (confirming = false)}
					ondiscard={close}
				/>
			{/if}
		</div>
	{/if}
</dialog>
