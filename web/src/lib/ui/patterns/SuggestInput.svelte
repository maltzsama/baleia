<script lang="ts">
	// A text field that suggests values and still takes any other: the names a
	// policy refers to come from stored metadata, which may be missing or old.
	// The browser's own list keeps it keyboard and screen-reader friendly.
	type Suggestion = { value: string; detail?: string };

	let {
		value = $bindable(''),
		label,
		suggestions = [],
		required = false,
		disabled = false,
		error,
		warning,
		hint,
		oninput
	}: {
		value?: string;
		label: string;
		suggestions?: Suggestion[];
		required?: boolean;
		disabled?: boolean;
		error?: string;
		/** Said when the value is not one of the suggestions; it does not block. */
		warning?: string;
		hint?: string;
		oninput?: (event: Event) => void;
	} = $props();

	const uid = $props.id();
	const inputId = `suggest-${uid}`;
	const listId = `${inputId}-list`;
	const noteId = `${inputId}-note`;
	const note = $derived(error ?? warning ?? hint);

	const base =
		'h-9 w-full rounded-md border bg-bg-toolbar px-2.5 text-xs text-text-main outline-none transition-shadow duration-150 placeholder:text-text-muted focus:border-primary focus:bg-bg-panel focus:shadow-[0_0_0_3px_var(--color-focus-ring)] disabled:cursor-not-allowed disabled:opacity-60';
</script>

<div class="flex flex-col gap-1">
	<label for={inputId} class="text-[11px] font-semibold text-text-muted">{label}</label>
	<input
		id={inputId}
		type="text"
		list={suggestions.length > 0 ? listId : undefined}
		autocomplete="off"
		{required}
		{disabled}
		bind:value
		{oninput}
		class="{base} {error ? 'border-danger' : warning ? 'border-warning' : 'border-border'}"
		aria-invalid={error ? 'true' : undefined}
		aria-describedby={note ? noteId : undefined}
	/>
	{#if suggestions.length > 0}
		<datalist id={listId}>
			{#each suggestions as suggestion (suggestion.value)}
				<option value={suggestion.value} label={suggestion.detail}></option>
			{/each}
		</datalist>
	{/if}
	{#if error}
		<p id={noteId} class="text-[11px] text-danger" role="alert">{error}</p>
	{:else if warning}
		<p id={noteId} class="text-[11px] text-warning">{warning}</p>
	{:else if hint}
		<p id={noteId} class="text-[11px] text-text-muted">{hint}</p>
	{/if}
</div>
