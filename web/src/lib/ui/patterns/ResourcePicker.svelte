<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import XIcon from '@lucide/svelte/icons/x';
	import {
		resolveResources,
		searchResources,
		type LookupItem,
		type LookupKind
	} from '#lib/lookup/client.js';
	import { createLatest } from '#lib/util/latest.js';
	import { m } from '#lib/paraglide/messages.js';

	// Picks a workspace, team, user, agent, engine or saved query by name and keeps
	// its id (#1257). The search is paged on the server, never the whole list; an id
	// already stored is shown by name, and one that is gone says so and keeps its id,
	// so the form never silently drops what it was given.
	let {
		kind,
		value = $bindable(''),
		label,
		ariaLabel,
		id,
		disabled = false,
		error,
		allowId = false,
		onchange
	}: {
		kind: LookupKind;
		/** The id picked; empty for none. */
		value?: string;
		label?: string;
		ariaLabel?: string;
		id?: string;
		disabled?: boolean;
		error?: string;
		/**
		 * Lets a pasted id be used as it is, for one that has no row any more (a user
		 * who left still has audit events). The search finds live rows only.
		 */
		allowId?: boolean;
		onchange?: (id: string, item: LookupItem | null) => void;
	} = $props();

	const DEBOUNCE_MS = 250;
	const uid = $props.id();
	const inputId = $derived(id ?? `picker-${uid}`);
	const listId = $derived(`${inputId}-list`);
	const errorId = $derived(`${inputId}-error`);

	const kindLabel = $derived(
		{
			workspace: m.picker_kind_workspace(),
			team: m.picker_kind_team(),
			user: m.picker_kind_user(),
			agent: m.picker_kind_agent(),
			engine: m.picker_kind_engine(),
			saved_query: m.picker_kind_saved_query()
		}[kind]
	);

	let selected = $state<LookupItem | null>(null);
	let gone = $state(false);
	let text = $state('');
	let open = $state(false);
	let items = $state.raw<LookupItem[]>([]);
	let nextCursor = $state<string | null>(null);
	let loading = $state(false);
	let failed = $state(false);
	let active = $state(-1);
	let resolveFailed = $state(false);
	let root: HTMLDivElement | undefined = $state();
	let list: HTMLUListElement | undefined = $state();

	const searches = createLatest();
	const resolves = createLatest();
	let timer: ReturnType<typeof setTimeout> | undefined;
	// What `value` was when it was last resolved or picked here, so a value set by
	// the parent is looked up and one picked here is not looked up again.
	let known: string | null = null;

	const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
	// The id typed, offered as it is when the kind allows it and no row has it.
	const typedId = $derived(
		allowId && UUID.test(text.trim()) && !items.some((i) => i.id === text.trim().toLowerCase())
			? text.trim().toLowerCase()
			: ''
	);

	const shown = $derived(open ? text : (selected?.name ?? ''));

	async function run(query: string, cursor: string | null) {
		const current = searches.begin();
		loading = true;
		failed = false;
		try {
			const page = await searchResources(kind, query, cursor);
			if (!current()) return;
			// A row renamed while paging can come back on a later page: show it once.
			items = cursor
				? [...items, ...page.items.filter((row) => !items.some((item) => item.id === row.id))]
				: page.items;
			nextCursor = page.nextCursor;
			if (!cursor) active = items.length > 0 ? 0 : -1;
		} catch {
			if (!current()) return;
			failed = true;
			if (!cursor) items = [];
			nextCursor = null;
		} finally {
			if (current()) loading = false;
		}
	}

	function schedule(query: string) {
		clearTimeout(timer);
		// An answer for the text before this one must not land after it.
		searches.cancel();
		// The rows of the text before this one must not be selectable meanwhile.
		items = [];
		active = -1;
		nextCursor = null;
		failed = false;
		loading = true;
		timer = setTimeout(() => void run(query, null), DEBOUNCE_MS);
	}

	function openList() {
		if (disabled || open) return;
		open = true;
		text = '';
		void run('', null);
	}

	function close() {
		clearTimeout(timer);
		searches.cancel();
		loading = false;
		open = false;
		text = '';
	}

	function pick(item: LookupItem | null) {
		// An id still being resolved must not overwrite what was just picked.
		resolves.cancel();
		resolveFailed = false;
		selected = item;
		gone = false;
		known = item?.id ?? '';
		value = item?.id ?? '';
		close();
		onchange?.(value, item);
	}

	function onkeydown(event: KeyboardEvent) {
		if (disabled) return;
		if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
			event.preventDefault();
			if (!open) return openList();
			if (items.length === 0) return;
			const step = event.key === 'ArrowDown' ? 1 : -1;
			active = (active + step + items.length) % items.length;
		} else if (event.key === 'Enter' && open && items[active]) {
			event.preventDefault();
			pick(items[active]);
		} else if (event.key === 'Escape' && open) {
			event.preventDefault();
			event.stopPropagation();
			close();
		}
	}

	async function resolveValue(id: string) {
		const current = resolves.begin();
		resolveFailed = false;
		try {
			const found = await resolveResources(kind, [id]);
			if (!current()) return;
			selected = found[id] ?? null;
			gone = !found[id];
		} catch {
			if (!current()) return;
			selected = null;
			gone = false;
			resolveFailed = true;
		}
	}

	// A value set from outside (a stored rule, an edit) is shown by name.
	$effect(() => {
		const id = value;
		untrack(() => {
			if (id === known) return;
			known = id;
			resolves.cancel();
			resolveFailed = false;
			if (!id) {
				selected = null;
				gone = false;
				return;
			}
			void resolveValue(id);
		});
	});

	// The active option stays in view while the arrow keys move through a long list.
	$effect(() => {
		if (!open || active < 0) return;
		const option = list?.querySelector(`#${CSS.escape(`${inputId}-opt-${active}`)}`);
		(option as HTMLElement | null)?.scrollIntoView?.({ block: 'nearest' });
	});

	onDestroy(() => {
		clearTimeout(timer);
		searches.cancel();
		resolves.cancel();
	});
</script>

<!-- Focus can move from the input to "Load more" inside the popup; only leaving the whole picker closes it. -->
<div
	bind:this={root}
	role="presentation"
	class="relative flex flex-col gap-1"
	onfocusout={(event) => {
		if (!root?.contains(event.relatedTarget as Node | null)) close();
	}}
>
	{#if label}
		<label for={inputId} class="text-[11px] font-semibold text-text-muted">{label}</label>
	{/if}
	<div class="flex items-center gap-1">
		<input
			id={inputId}
			type="text"
			role="combobox"
			autocomplete="off"
			aria-label={label ? undefined : ariaLabel}
			aria-expanded={open}
			aria-controls={listId}
			aria-autocomplete="list"
			aria-activedescendant={open && active >= 0 ? `${inputId}-opt-${active}` : undefined}
			aria-invalid={error ? 'true' : undefined}
			aria-describedby={error ? errorId : undefined}
			{disabled}
			placeholder={value && !selected ? value : m.picker_search()}
			value={shown}
			class="h-9 w-full rounded-md border bg-bg-toolbar px-2.5 text-xs text-text-main outline-none transition-shadow duration-150 placeholder:text-text-muted focus:border-primary focus:bg-bg-panel focus:shadow-[0_0_0_3px_var(--color-focus-ring)] disabled:cursor-not-allowed disabled:opacity-60 {error
				? 'border-danger'
				: 'border-border'}"
			onfocus={openList}
			onclick={openList}
			oninput={(event) => {
				text = event.currentTarget.value;
				open = true;
				schedule(text.trim());
			}}
			{onkeydown}
		/>
		{#if value && !disabled}
			<button
				type="button"
				class="rounded p-1 text-text-muted hover:text-text-main"
				aria-label={m.picker_clear()}
				title={m.picker_clear()}
				onmousedown={(event) => event.preventDefault()}
				onclick={() => pick(null)}
			>
				<XIcon class="h-3.5 w-3.5" aria-hidden="true" />
			</button>
		{/if}
	</div>

	{#if resolveFailed}
		<p class="flex items-center gap-2 text-[11px] text-danger" role="alert">
			{m.picker_failed()}
			<button
				type="button"
				class="text-primary hover:underline"
				onclick={() => void resolveValue(value)}
			>
				{m.common_retry()}
			</button>
		</p>
	{/if}

	{#if gone}
		<p class="text-[11px] text-warning">
			{m.picker_gone()} <span class="font-mono">{value}</span>
		</p>
	{/if}

	{#if open}
		<ul
			bind:this={list}
			id={listId}
			role="listbox"
			aria-label={kindLabel}
			class="absolute top-full right-0 left-0 z-20 mt-1 max-h-64 overflow-auto rounded-md border border-border bg-bg-panel py-1 text-xs shadow-lg"
		>
			{#if typedId}
				<li role="presentation" class="px-1.5 pb-1">
					<button
						type="button"
						class="w-full rounded px-2 py-1 text-left text-primary hover:bg-primary/10"
						onmousedown={(event) => event.preventDefault()}
						onclick={() => pick({ id: typedId, name: typedId })}
					>
						{m.picker_use_id({ id: typedId })}
					</button>
				</li>
			{/if}
			{#each items as item, index (item.id)}
				<!-- The options are driven by the input's keys (aria-activedescendant); the click is the pointer's way. -->
				<!-- svelte-ignore a11y_click_events_have_key_events -->
				<li
					id="{inputId}-opt-{index}"
					role="option"
					aria-selected={item.id === value}
					class="flex cursor-pointer items-baseline justify-between gap-3 px-2.5 py-1.5 {index ===
					active
						? 'bg-primary/10'
						: ''}"
					onmousedown={(event) => event.preventDefault()}
					onclick={() => pick(item)}
					onmouseenter={() => (active = index)}
				>
					<span class="truncate text-text-main">{item.name}</span>
					{#if item.detail}
						<span class="truncate text-[11px] text-text-muted">{item.detail}</span>
					{/if}
				</li>
			{/each}
			{#if loading}
				<li class="px-2.5 py-1.5 text-text-muted" role="presentation">{m.picker_loading()}</li>
			{:else if failed}
				<li class="px-2.5 py-1.5 text-danger" role="presentation">{m.picker_failed()}</li>
			{:else if items.length === 0}
				<li class="px-2.5 py-1.5 text-text-muted" role="presentation">{m.picker_no_results()}</li>
			{/if}
			{#if nextCursor && !loading}
				<li role="presentation" class="px-1.5 pt-1">
					<button
						type="button"
						class="w-full rounded px-2 py-1 text-left text-primary hover:bg-primary/10"
						onmousedown={(event) => event.preventDefault()}
						onclick={() => void run(text.trim(), nextCursor)}
					>
						{m.picker_load_more()}
					</button>
				</li>
			{/if}
		</ul>
	{/if}

	{#if error}
		<p id={errorId} class="text-[11px] text-danger" role="alert">{error}</p>
	{/if}
</div>
