<script lang="ts">
	// The values of one Explore filter (#1272): typed entry, one value per chip for
	// a list, and a lookup of the values the field has. The lookup is only ever
	// started by the user, runs as an ordinary query with their own access, can be
	// cancelled, and never stands in the way of typing a value by hand.
	import { m } from '#lib/paraglide/messages.js';
	import { plural } from '#lib/i18n/plural.js';
	import { describeError } from '#lib/errors/catalog.js';
	import Button from '#lib/ui/Button.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import type { FieldNode, FilterOp } from './explore';
	import {
		addValue,
		entryText,
		isListOp,
		kindOf,
		labelOf,
		nullOp,
		parseEntry,
		removeValue,
		valueKey,
		type ValueKind
	} from './filterValues';
	import {
		suggestValues,
		SuggestError,
		SUGGEST_LIMIT,
		type Lookup,
		type Suggestions
	} from './suggest';

	let {
		field,
		op,
		values,
		workspaceId,
		model,
		bindingId,
		onchange
	}: {
		field: FieldNode | undefined;
		op: FilterOp;
		values: unknown[];
		workspaceId: string;
		model: string;
		/** The engine the lookup runs on; without one there is nothing to look up. */
		bindingId: string;
		/** The new values, and the new operator when picking NULL changes it. */
		onchange: (values: unknown[], op?: FilterOp) => void;
	} = $props();

	const uid = $props.id();
	const kind = $derived(kindOf(field));
	const list = $derived(isListOp(op));
	const canSuggest = $derived(field?.kind === 'dimension' && kind !== 'boolean');

	// ── typed entry ─────────────────────────────────────────────────────────────
	// What is typed is kept as typed; it is the filter's value only when it parses.
	let draft = $state('');
	let touched = $state(false);

	const parsed = $derived(parseEntry(kind, draft));
	// A single value's input shows the draft while it still stands for the value
	// (or while there is no value yet), and the value itself after any outside
	// change: a suggestion, a removed filter, a shared link.
	const single = $derived(values[0]);
	const shown = $derived.by(() => {
		if (list) return draft;
		if (single === undefined) return draft;
		if (parsed.ok && valueKey(parsed.value) === valueKey(single)) return draft;
		return entryText(kind, single);
	});
	const invalid = $derived(touched && draft.trim() !== '' && !parsed.ok);

	function invalidMessage(k: ValueKind): string {
		switch (k) {
			case 'integer':
				return m.explore_value_invalid_integer();
			case 'number':
				return m.explore_value_invalid_number();
			case 'date':
				return m.explore_value_invalid_date();
			case 'timestamp':
				return m.explore_value_invalid_timestamp();
			case 'timestamptz':
				return m.explore_value_invalid_timestamptz();
			default:
				return '';
		}
	}

	function hintFor(k: ValueKind): string | undefined {
		switch (k) {
			case 'timestamp':
				return m.explore_value_hint_timestamp();
			case 'timestamptz':
				return m.explore_value_hint_timestamptz();
			default:
				return undefined;
		}
	}

	function onType(event: Event) {
		draft = (event.target as HTMLInputElement).value;
		touched = true;
		if (list) return;
		// An empty input is no value; the empty string is chosen on purpose, from the
		// suggestions or the button next to the input.
		if (draft === '') return onchange([]);
		const next = parseEntry(kind, draft);
		onchange(next.ok ? [next.value] : []);
	}

	function addDraft() {
		if (!parsed.ok || (kind === 'text' && draft === '')) return;
		onchange(addValue(values, parsed.value));
		draft = '';
		touched = false;
	}

	function onKey(event: KeyboardEvent) {
		if (list && event.key === 'Enter') {
			event.preventDefault();
			addDraft();
		}
	}

	function setEmptyString() {
		draft = '';
		touched = false;
		onchange(list ? addValue(values, '') : ['']);
	}

	function toggle(value: unknown) {
		if (list) {
			const has = values.some((v) => valueKey(v) === valueKey(value));
			onchange(has ? removeValue(values, value) : addValue(values, value));
		} else {
			draft = entryText(kind, value);
			touched = false;
			onchange([value]);
		}
	}

	// ── suggestions ─────────────────────────────────────────────────────────────
	type Phase = 'idle' | 'loading' | 'ready' | 'failed' | 'stopping' | 'cancelled' | 'cancel_failed';
	let phase = $state<Phase>('idle');
	let found = $state<Suggestions | null>(null);
	let failure = $state<{ code: string } | null>(null);
	let narrow = $state('');
	let lookup: Lookup | undefined;
	let seq = 0;

	// The parent keys this editor by workspace, model, engine and field, so a
	// lookup never outlives what it was asked about; leaving stops a run in flight.
	$effect(() => () => {
		seq++;
		void lookup?.cancel().catch(() => undefined);
	});

	async function suggest() {
		if (!field || !bindingId) return;
		void lookup?.cancel().catch(() => undefined);
		const mine = ++seq;
		phase = 'loading';
		found = null;
		failure = null;
		const started = suggestValues({ workspaceId, model, field, bindingId });
		lookup = started;
		try {
			const result = await started.done;
			if (mine !== seq) return;
			found = result;
			phase = 'ready';
		} catch (e) {
			if (mine !== seq) return;
			if (e instanceof SuggestError && e.code === 'cancelled') {
				phase = 'cancelled';
				return;
			}
			failure = { code: e instanceof SuggestError ? e.code : 'internal' };
			phase = 'failed';
		}
	}

	// The run is stopped on the engine too. If that fails, the run may still be
	// going, so the lookup is kept to try again instead of being reported stopped.
	async function cancelLookup() {
		if (phase !== 'loading') return;
		seq++;
		await stopLookup();
	}

	async function stopLookup() {
		const handle = lookup;
		if (!handle) return;
		phase = 'stopping';
		try {
			await handle.cancel();
			lookup = undefined;
			phase = 'cancelled';
		} catch {
			phase = 'cancel_failed';
		}
	}

	const shownSuggestions = $derived.by(() => {
		if (!found) return [];
		const q = narrow.trim().toLowerCase();
		return q ? found.values.filter((v) => String(v).toLowerCase().includes(q)) : found.values;
	});

	function pickNull() {
		onchange([], nullOp(op));
	}

	const chosen = $derived(new Set(values.map(valueKey)));
	const failureTitle = $derived(failure ? describeError(failure).title : '');
</script>

<div class="flex flex-col gap-1.5">
	{#if kind === 'boolean'}
		<Select
			label={m.explore_filter_value()}
			value={single === undefined ? '' : String(single)}
			placeholder={m.explore_value_unset()}
			options={[
				{ value: 'true', label: m.explore_value_true() },
				{ value: 'false', label: m.explore_value_false() }
			]}
			onchange={(e) => {
				const value = (e.target as HTMLSelectElement).value;
				onchange(value === '' ? [] : [value === 'true']);
			}}
		/>
	{:else}
		{#if list && values.length > 0}
			<ul class="flex flex-wrap gap-1" aria-label={m.explore_value_chosen()}>
				{#each values as value, index (`${index}:${valueKey(value)}`)}
					{@const label = labelOf(value)}
					<li
						class="inline-flex items-center gap-1 rounded-full border border-border bg-bg-toolbar py-0.5 pr-1 pl-2 text-[11px]"
					>
						{#if label.special}
							<em class="text-text-muted not-italic">
								{label.special === 'null' ? m.explore_value_null() : m.explore_value_empty_string()}
							</em>
						{:else}
							<span class="max-w-48 truncate">{label.text}</span>
						{/if}
						<button
							type="button"
							class="rounded-full px-1 text-text-muted hover:text-text-main"
							aria-label={m.explore_value_remove({
								value: label.special
									? label.special === 'null'
										? m.explore_value_null()
										: m.explore_value_empty_string()
									: label.text
							})}
							onclick={() => onchange(removeValue(values, value))}
						>
							×
						</button>
					</li>
				{/each}
			</ul>
		{/if}
		<div class="flex flex-wrap items-end gap-1.5">
			<div class="min-w-[8rem] flex-1">
				<Input
					label={m.explore_filter_value()}
					type={kind === 'date' ? 'date' : 'text'}
					value={shown}
					placeholder={!list && single === '' ? m.explore_value_empty_string() : undefined}
					hint={hintFor(kind)}
					error={invalid ? invalidMessage(kind) : undefined}
					oninput={onType}
					onkeydown={onKey}
				/>
			</div>
			{#if list}
				<Button
					size="sm"
					onclick={addDraft}
					disabled={!parsed.ok || (kind === 'text' && draft === '')}
				>
					{m.explore_value_add()}
				</Button>
			{/if}
			{#if kind === 'text'}
				<Button size="sm" onclick={setEmptyString}>{m.explore_value_empty_string_action()}</Button>
			{/if}
		</div>

		{#if canSuggest}
			<div class="flex flex-wrap items-center gap-1.5">
				{#if phase === 'loading'}
					<span role="status" class="text-[11px] text-text-muted">
						{m.explore_suggest_loading()}
					</span>
					<Button size="sm" onclick={cancelLookup}>{m.common_cancel()}</Button>
				{:else}
					<Button size="sm" onclick={suggest} disabled={!bindingId}>
						{phase === 'idle' ? m.explore_suggest() : m.explore_suggest_again()}
					</Button>
					{#if !bindingId}
						<span class="text-[11px] text-text-muted">{m.explore_suggest_needs_engine()}</span>
					{:else if phase === 'idle'}
						<span class="text-[11px] text-text-muted">{m.explore_suggest_scope()}</span>
					{/if}
				{/if}
			</div>

			{#if phase === 'stopping'}
				<p role="status" class="text-[11px] text-text-muted">{m.explore_suggest_stopping()}</p>
			{:else if phase === 'cancel_failed'}
				<p role="alert" class="flex items-center gap-1.5 text-[11px] text-danger">
					{m.explore_suggest_cancel_failed()}
					<Button size="sm" onclick={stopLookup}>{m.explore_suggest_cancel_retry()}</Button>
				</p>
			{:else if phase === 'cancelled'}
				<p role="status" class="text-[11px] text-text-muted">{m.explore_suggest_cancelled()}</p>
			{:else if phase === 'failed'}
				<p role="alert" class="text-[11px] text-danger">
					{m.explore_suggest_failed({ reason: failureTitle })}
				</p>
			{:else if phase === 'ready' && found}
				{#if found.values.length === 0 && !found.hasNull}
					<p role="status" class="text-[11px] text-text-muted">{m.explore_suggest_empty()}</p>
				{:else}
					<div role="group" aria-labelledby="suggest-{uid}" class="flex flex-col gap-1">
						<span id="suggest-{uid}" class="text-[11px] font-semibold text-text-muted">
							{m.explore_suggest_title({ field: field?.label ?? '' })}
						</span>
						{#if found.values.length > 8}
							<Input
								ariaLabel={m.explore_suggest_narrow()}
								placeholder={m.explore_suggest_narrow()}
								value={narrow}
								oninput={(e) => (narrow = (e.target as HTMLInputElement).value)}
							/>
						{/if}
						<ul class="flex max-h-40 flex-wrap gap-1 overflow-y-auto">
							{#each shownSuggestions as value (valueKey(value))}
								{@const label = labelOf(value)}
								<li>
									<button
										type="button"
										aria-pressed={chosen.has(valueKey(value))}
										class="rounded-md border border-border px-2 py-0.5 text-[11px] hover:bg-bg-toolbar aria-pressed:border-primary aria-pressed:bg-bg-toolbar"
										onclick={() => toggle(value)}
									>
										{label.special ? m.explore_value_empty_string() : label.text}
									</button>
								</li>
							{/each}
							{#if found.hasNull}
								<li>
									<button
										type="button"
										class="rounded-md border border-dashed border-border px-2 py-0.5 text-[11px] hover:bg-bg-toolbar"
										onclick={pickNull}
									>
										{m.explore_suggest_null()}
									</button>
								</li>
							{/if}
						</ul>
						{#if shownSuggestions.length === 0 && found.values.length > 0}
							<p class="text-[11px] text-text-muted">{m.explore_suggest_none_match()}</p>
						{/if}
						{#if found.incomplete}
							<p role="status" class="text-[11px] text-text-muted">
								{plural(
									SUGGEST_LIMIT,
									m.explore_suggest_incomplete_one,
									m.explore_suggest_incomplete_other
								)}
							</p>
						{/if}
					</div>
				{/if}
			{/if}
		{/if}
	{/if}
</div>
