<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import {
		PARAMETER_TYPES,
		type ParameterState,
		type ParameterType
	} from '#lib/workbench/queryParams.js';

	let {
		names,
		params,
		errors,
		readOnly = false
	}: {
		/** The `:name` parameters found in the SQL, in order. */
		names: string[];
		/** The tab's states; entries are created by the editor for every name. */
		params: Record<string, ParameterState>;
		/** Field errors of the last run, by name. */
		errors: Record<string, string>;
		readOnly?: boolean;
	} = $props();

	const typeLabels: Record<ParameterType, () => string> = {
		text: () => m.params_type_text(),
		number: () => m.params_type_number(),
		boolean: () => m.params_type_boolean(),
		date: () => m.params_type_date(),
		timestamp: () => m.params_type_timestamp()
	};
	const typeOptions = $derived(
		PARAMETER_TYPES.map((value) => ({ value, label: typeLabels[value]() }))
	);
	const booleanOptions = $derived([
		{ value: 'true', label: m.params_true() },
		{ value: 'false', label: m.params_false() }
	]);

	function inputType(type: ParameterType): string {
		if (type === 'date') return 'date';
		if (type === 'timestamp') return 'datetime-local';
		return 'text';
	}

	function changeType(state: ParameterState) {
		// A value of another type is never carried over.
		state.value = state.type === 'boolean' ? 'true' : '';
	}

	function toggleSensitive(state: ParameterState) {
		// A sensitive value is never kept with the query.
		if (state.sensitive) state.keepDefault = false;
	}
</script>

<section
	class="max-h-60 shrink-0 overflow-y-auto border-t border-border bg-bg-toolbar px-3.5 py-2"
	aria-label={m.params_title()}
	data-testid="parameters-panel"
>
	<h3 class="mb-1.5 text-[11px] font-semibold text-text-muted">{m.params_title()}</h3>
	<ul class="flex flex-col gap-2">
		{#each names as name (name)}
			{@const state = params[name]}
			{#if state}
				<li class="flex flex-wrap items-start gap-2" data-testid="parameter-{name}">
					<code class="w-32 shrink-0 truncate pt-2 text-xs text-text-main" title={name}>
						:{name}
					</code>
					<div class="w-28">
						<Select
							ariaLabel={m.params_type_of({ name })}
							bind:value={state.type}
							options={typeOptions}
							disabled={readOnly}
							onchange={() => changeType(state)}
						/>
					</div>
					<div class="min-w-48 flex-1">
						{#if state.type === 'boolean' && !state.sensitive}
							<Select
								ariaLabel={m.params_value_of({ name })}
								bind:value={state.value}
								options={booleanOptions}
								disabled={state.isNull}
								error={errors[name]}
							/>
						{:else}
							<Input
								ariaLabel={m.params_value_of({ name })}
								type={state.sensitive ? 'password' : inputType(state.type)}
								autocomplete="off"
								bind:value={state.value}
								disabled={state.isNull}
								error={errors[name]}
							/>
						{/if}
					</div>
					<div class="flex flex-wrap items-center gap-3 pt-2">
						<Checkbox label={m.params_null()} bind:checked={state.isNull} />
						<Checkbox
							label={m.params_sensitive()}
							bind:checked={state.sensitive}
							onchange={() => toggleSensitive(state)}
						/>
						<Checkbox
							label={m.params_keep_default()}
							bind:checked={state.keepDefault}
							disabled={state.sensitive || state.isNull}
						/>
					</div>
				</li>
			{/if}
		{/each}
	</ul>
</section>
