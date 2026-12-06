<script lang="ts" module>
	export type ContextMenuItem = {
		id: string;
		label: string;
		/** What the item does; absent on an item that only opens a submenu. */
		onselect?: () => void;
		disabled?: boolean;
		/** Why the item is disabled, shown under its label. */
		reason?: string;
		/** A second level, opened with a click, Enter, Space or the right arrow. */
		submenu?: ContextMenuItem[];
		/** Draws a rule above the item, to group related ones. */
		separated?: boolean;
	};
</script>

<script lang="ts">
	// A menu opened at the pointer (#1190, #1331): the table rows use it for the
	// frequent actions and a "Generate SQL" submenu. It shares MenuButton's
	// keyboard model (arrows, Home/End, Escape, Tab) but is positioned at the
	// click instead of under a trigger, clamps itself inside the viewport once
	// measured, and opens one submenu level beside its parent item.
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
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
		/** Names the menu for assistive tech ("Table actions"). */
		label: string;
	} = $props();

	let menu: HTMLDivElement | undefined = $state();
	let left = $state(0);
	let top = $state(0);
	// The item whose submenu is open, and whether it opens to the left because
	// there is no room on the right.
	let openSub = $state<string | null>(null);
	let flip = $state(false);
	// How far the open submenu moves up so it ends inside the viewport.
	let subShift = $state(0);

	/** The enabled items of one menu level, not those of a submenu inside it. */
	function levelButtons(level: HTMLElement | null | undefined): HTMLButtonElement[] {
		return Array.from(
			level?.querySelectorAll<HTMLButtonElement>(
				':scope > div > button[role="menuitem"]:not(:disabled)'
			) ?? []
		);
	}

	async function place() {
		await tick();
		if (!menu) return;
		const rect = menu.getBoundingClientRect();
		const margin = 8;
		left = Math.max(margin, Math.min(x, window.innerWidth - rect.width - margin));
		top = Math.max(margin, Math.min(y, window.innerHeight - rect.height - margin));
		levelButtons(menu)[0]?.focus({ preventScroll: true });
	}

	// Position and focus whenever the pointer coordinates change while open.
	$effect(() => {
		if (!open) {
			openSub = null;
			return;
		}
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

	async function openSubmenu(item: ContextMenuItem, parent: HTMLElement) {
		if (item.disabled || !item.submenu) return;
		subShift = 0;
		openSub = item.id;
		await tick();
		const nested = parent.parentElement?.querySelector<HTMLElement>(':scope > [role="menu"]');
		if (nested) {
			const rect = nested.getBoundingClientRect();
			flip = parent.getBoundingClientRect().right + rect.width + 8 > window.innerWidth;
			// Lift it when its bottom would fall below the viewport (the page
			// does not scroll), but never above the top edge.
			const overflow = rect.bottom + 8 - window.innerHeight;
			if (overflow > 0) subShift = -Math.min(overflow, Math.max(0, rect.top - 8));
		}
		levelButtons(nested)[0]?.focus({ preventScroll: true });
	}

	function closeSubmenu(parent: HTMLElement | null | undefined) {
		openSub = null;
		parent?.focus({ preventScroll: true });
	}

	function onKeydown(event: KeyboardEvent, item?: ContextMenuItem) {
		const level = (event.currentTarget as HTMLElement) ?? menu;
		const list = levelButtons(level);
		const at = list.indexOf(document.activeElement as HTMLButtonElement);
		const inSub = level !== menu;
		switch (event.key) {
			case 'ArrowDown':
				event.preventDefault();
				event.stopPropagation();
				list[(at + 1) % list.length]?.focus();
				break;
			case 'ArrowUp':
				event.preventDefault();
				event.stopPropagation();
				list[(at - 1 + list.length) % list.length]?.focus();
				break;
			case 'Home':
				event.preventDefault();
				event.stopPropagation();
				list[0]?.focus();
				break;
			case 'End':
				event.preventDefault();
				event.stopPropagation();
				list[list.length - 1]?.focus();
				break;
			case 'ArrowRight': {
				const current = document.activeElement as HTMLElement | null;
				const parentItem = items.find((entry) => entry.id === current?.dataset.itemId);
				if (!inSub && parentItem?.submenu && current) {
					event.preventDefault();
					void openSubmenu(parentItem, current);
				}
				break;
			}
			case 'ArrowLeft':
				if (inSub && item) {
					event.preventDefault();
					event.stopPropagation();
					closeSubmenu(
						menu?.querySelector<HTMLElement>(`[role="menuitem"][data-item-id="${item.id}"]`)
					);
				}
				break;
			case 'Escape':
				event.preventDefault();
				event.stopPropagation();
				if (inSub && item) {
					closeSubmenu(
						menu?.querySelector<HTMLElement>(`[role="menuitem"][data-item-id="${item.id}"]`)
					);
				} else {
					closeOnEscape();
				}
				break;
			case 'Tab':
				open = false;
				break;
		}
	}

	function choose(item: ContextMenuItem, button: HTMLElement) {
		if (item.disabled) return;
		if (item.submenu) {
			if (openSub === item.id) openSub = null;
			else void openSubmenu(item, button);
			return;
		}
		// Closing returns the focus to the opener, as Escape does; an action that
		// needs focus elsewhere (the editor) takes it after this.
		open = false;
		returnTo?.focus?.({ preventScroll: true });
		item.onselect?.();
	}

	function onWindowPointerDown(event: PointerEvent) {
		if (open && menu && !menu.contains(event.target as Node)) open = false;
	}

	function onWindowKeydown(event: KeyboardEvent) {
		if (open && event.key === 'Escape') closeOnEscape();
	}

	const itemClass =
		'flex w-full flex-col items-start px-3 py-1.5 text-left text-xs text-text-main hover:bg-bg-toolbar focus:bg-bg-toolbar focus:outline-none disabled:opacity-50';
</script>

<svelte:window onpointerdown={onWindowPointerDown} onkeydown={onWindowKeydown} />

{#snippet entry(item: ContextMenuItem)}
	{#if item.separated}
		<div role="separator" class="my-1 border-t border-border"></div>
	{/if}
	<div class="relative">
		<button
			type="button"
			role="menuitem"
			data-item-id={item.id}
			disabled={item.disabled}
			title={item.reason}
			aria-haspopup={item.submenu ? 'menu' : undefined}
			aria-expanded={item.submenu ? openSub === item.id : undefined}
			onclick={(event) => choose(item, event.currentTarget as HTMLElement)}
			class={itemClass}
		>
			<span class="flex w-full items-center justify-between gap-3">
				<span>{item.label}</span>
				{#if item.submenu}
					<ChevronRightIcon class="h-3 w-3 shrink-0 text-text-muted" aria-hidden="true" />
				{/if}
			</span>
			{#if item.reason}
				<span class="text-[11px] font-normal text-text-muted">{item.reason}</span>
			{/if}
		</button>
		{#if item.submenu && openSub === item.id}
			<div
				role="menu"
				aria-label={item.label}
				tabindex="-1"
				style:top="{subShift}px"
				class="absolute z-50 max-h-[calc(100vh-16px)] min-w-[160px] overflow-y-auto rounded-md border border-border bg-bg-panel py-1 shadow-lg {flip
					? 'right-full'
					: 'left-full'}"
				onkeydown={(event) => onKeydown(event, item)}
			>
				{#each item.submenu as sub (sub.id)}
					{@render entry(sub)}
				{/each}
			</div>
		{/if}
	</div>
{/snippet}

{#if open}
	<div
		bind:this={menu}
		role="menu"
		aria-label={label}
		tabindex="-1"
		style:left="{left}px"
		style:top="{top}px"
		class="fixed z-50 min-w-[200px] rounded-md border border-border bg-bg-panel py-1 shadow-lg"
		onkeydown={(event) => onKeydown(event)}
	>
		{#each items as item (item.id)}
			{@render entry(item)}
		{/each}
	</div>
{/if}
