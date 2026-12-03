<script lang="ts">
	type Tab = { id: string; label: string };

	let {
		tabs,
		active = $bindable(),
		onchange,
		idPrefix = '',
		label,
		compact = false,
		controls = false
	}: {
		tabs: Tab[];
		active: string;
		onchange?: (id: string) => void;
		/** Prefixes the tab and panel ids, so two sets of tabs never share one. */
		idPrefix?: string;
		/** The accessible name of the tab list. */
		label?: string;
		/** Tighter tabs that scroll sideways in a narrow panel. */
		compact?: boolean;
		/** The open tab points at a panel `${idPrefix}panel-${id}` the caller renders. */
		controls?: boolean;
	} = $props();

	function select(id: string) {
		active = id;
		onchange?.(id);
	}

	function onkeydown(event: KeyboardEvent, index: number) {
		const keys = ['ArrowRight', 'ArrowLeft', 'Home', 'End'];
		if (!keys.includes(event.key)) return;
		event.preventDefault();
		let next = index;
		if (event.key === 'ArrowRight') next = (index + 1) % tabs.length;
		if (event.key === 'ArrowLeft') next = (index - 1 + tabs.length) % tabs.length;
		if (event.key === 'Home') next = 0;
		if (event.key === 'End') next = tabs.length - 1;
		select(tabs[next].id);
		const el = document.getElementById(`${idPrefix}tab-${tabs[next].id}`);
		el?.focus();
	}
</script>

<div
	class="flex border-b border-border {compact ? 'overflow-x-auto' : ''}"
	role="tablist"
	aria-label={label}
>
	{#each tabs as tab, index (tab.id)}
		<button
			id={`${idPrefix}tab-${tab.id}`}
			type="button"
			role="tab"
			aria-selected={active === tab.id}
			aria-controls={controls && active === tab.id ? `${idPrefix}panel-${tab.id}` : undefined}
			tabindex={active === tab.id ? 0 : -1}
			class="-mb-px shrink-0 whitespace-nowrap border-b-2 font-semibold transition-colors duration-150 {compact
				? 'px-3 py-2 text-[12px]'
				: 'px-4 py-2.5 text-[13px]'} {active === tab.id
				? 'border-primary text-primary'
				: 'border-transparent text-text-muted hover:text-text-main'}"
			onclick={() => select(tab.id)}
			onkeydown={(event) => onkeydown(event, index)}
		>
			{tab.label}
		</button>
	{/each}
</div>
