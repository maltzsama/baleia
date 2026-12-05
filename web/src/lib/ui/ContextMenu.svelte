<script lang="ts" module>
	export type ContextMenuItem = {
		id: string;
		label: string;
		onselect: () => void;
		disabled?: boolean;
	};
</script>

<script lang="ts">
	// A menu opened at the pointer (#1190): the metadata list uses it for a
	// table's "Generate SQL" actions. It shares MenuButton's keyboard model
	// (arrows, Home/End, Escape, Tab) but is positioned at the click instead of
	// under a trigger, and clamps itself inside the viewport once measured.
	import { tick } from 'svelte';

	let {
		open = $bindable(false),
		x,
		y,
		items,
		returnTo = null,
		label
	}: {
		open?: boolean;
		x: number;
		y: number;
		items: ContextMenuItem[];
		/** The control that opened the menu; Escape returns focus to it. */
		returnTo?: HTMLElement | null;
		/** Names the menu for assistive tech ("Generate SQL"). */
		label: string;
	} = $props();

	let menu: HTMLDivElement | undefined = $state();
	let left = $state(0);
	let top = $state(0);

	function buttons(): HTMLButtonElement[] {
		return Array.from(
			menu?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]:not(:disabled)') ?? []
		);
	}

	async function place() {
		await tick();
		if (!menu) return;
		const rect = menu.getBoundingClientRect();
		const margin = 8;
		left = Math.max(margin, Math.min(x, window.innerWidth - rect.width - margin));
		top = Math.max(margin, Math.min(y, window.innerHeight - rect.height - margin));
		buttons()[0]?.focus({ preventScroll: true });
	}

	// Position and focus whenever the pointer coordinates change while open.
	$effect(() => {
		if (!open) return;
		// Start at the pointer so the first paint is not at the corner, then
		// clamp against the viewport once the menu has a measured size.
		left = x;
		top = y;
		void place();
	});

	/** Escape returns focus to the invoking control; an outside click or an
	 *  action that focuses the editor keeps its own focus. */
	function closeOnEscape() {
		open = false;
		returnTo?.focus?.({ preventScroll: true });
	}

	function onKeydown(event: KeyboardEvent) {
		const list = buttons();
		const at = list.indexOf(document.activeElement as HTMLButtonElement);
		switch (event.key) {
			case 'ArrowDown':
				event.preventDefault();
				list[(at + 1) % list.length]?.focus();
				break;
			case 'ArrowUp':
				event.preventDefault();
				list[(at - 1 + list.length) % list.length]?.focus();
				break;
			case 'Home':
				event.preventDefault();
				list[0]?.focus();
				break;
			case 'End':
				event.preventDefault();
				list[list.length - 1]?.focus();
				break;
			case 'Escape':
				event.preventDefault();
				closeOnEscape();
				break;
			case 'Tab':
				open = false;
				break;
		}
	}

	function choose(item: ContextMenuItem) {
		if (item.disabled) return;
		open = false;
		item.onselect();
	}

	function onWindowPointerDown(event: PointerEvent) {
		if (open && menu && !menu.contains(event.target as Node)) open = false;
	}

	function onWindowKeydown(event: KeyboardEvent) {
		if (open && event.key === 'Escape') closeOnEscape();
	}
</script>

<svelte:window onpointerdown={onWindowPointerDown} onkeydown={onWindowKeydown} />

{#if open}
	<div
		bind:this={menu}
		role="menu"
		aria-label={label}
		tabindex="-1"
		style:left="{left}px"
		style:top="{top}px"
		class="fixed z-50 min-w-[160px] rounded-md border border-border bg-bg-panel py-1 shadow-lg"
		onkeydown={onKeydown}
	>
		{#each items as item (item.id)}
			<button
				type="button"
				role="menuitem"
				disabled={item.disabled}
				onclick={() => choose(item)}
				class="block w-full px-3 py-1.5 text-left text-xs text-text-main hover:bg-bg-toolbar focus:bg-bg-toolbar focus:outline-none disabled:opacity-50"
			>
				{item.label}
			</button>
		{/each}
	</div>
{/if}
