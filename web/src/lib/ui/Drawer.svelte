<script lang="ts">
	import XIcon from '@lucide/svelte/icons/x';
	import { m } from '#lib/paraglide/messages.js';
	import type { Snippet } from 'svelte';
	import DiscardPrompt from './DiscardPrompt.svelte';

	let {
		open = $bindable(false),
		title,
		size = 'md',
		dirty = false,
		discard,
		onclose,
		children,
		footer
	}: {
		open?: boolean;
		title: string;
		/** md for short details; lg for SQL, plans, JSON and diffs (#468). */
		size?: 'md' | 'lg';
		/**
		 * There is something to lose. Esc, the backdrop, the close button and
		 * requestClose() then ask first (#1236).
		 */
		dirty?: boolean;
		/** The words of that question; the defaults speak of unsaved changes. */
		discard?: { title: string; message: string; keep: string; confirm: string };
		onclose?: () => void;
		children: Snippet<[{ requestClose: () => void }]>;
		footer?: Snippet<[{ requestClose: () => void }]>;
	} = $props();

	let dialogEl: HTMLDialogElement | undefined = $state();
	let panelEl: HTMLDivElement | undefined = $state();
	let previouslyFocused: HTMLElement | null = null;

	// A native modal <dialog>, like Modal (#483): it keeps Tab inside, makes
	// the page behind inert and closes on Esc. This effect mirrors `open` onto
	// showModal()/close() and starts focus on the panel.
	$effect(() => {
		if (!dialogEl) return;
		if (open && !dialogEl.open) {
			previouslyFocused = document.activeElement as HTMLElement | null;
			dialogEl.showModal();
			panelEl?.focus();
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
		if (dirty) confirming = true;
		else close();
	}

	// Esc: ask instead of closing; Esc on the question goes back to editing.
	function onCancel(event: Event) {
		if (!dirty) return;
		event.preventDefault();
		confirming = !confirming;
	}

	function handleClose() {
		confirming = false;
		open = false;
		previouslyFocused?.focus();
		previouslyFocused = null;
		onclose?.();
	}
</script>

<!-- A click on the backdrop lands on the dialog itself, outside the panel. -->
<dialog
	bind:this={dialogEl}
	onclose={handleClose}
	oncancel={onCancel}
	onclick={(event) => event.target === dialogEl && requestClose()}
	aria-label={title}
	class="fixed inset-y-0 right-0 left-auto m-0 h-dvh max-h-none w-full {size === 'lg'
		? 'max-w-[min(960px,60vw)]'
		: 'max-w-[420px]'} border-0 border-l border-border bg-bg-panel p-0 text-text-main shadow-[0_0_48px_rgba(0,0,0,.18)] backdrop:bg-black/30 backdrop:backdrop-blur-[2px]"
>
	{#if open}
		<div bind:this={panelEl} tabindex="-1" class="flex h-full flex-col outline-none">
			<header class="flex items-center border-b border-border px-5 py-[18px]">
				<h2 class="flex-1 text-sm font-semibold">{title}</h2>
				<button
					type="button"
					class="flex h-[26px] w-[26px] items-center justify-center rounded-md text-text-muted hover:bg-bg-toolbar hover:text-text-main"
					onclick={requestClose}
					aria-label={m.common_close()}
				>
					<XIcon class="h-4 w-4" />
				</button>
			</header>
			<div class="flex-1 overflow-y-auto p-5">{@render children({ requestClose })}</div>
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
