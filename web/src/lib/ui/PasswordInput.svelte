<script lang="ts">
	import EyeIcon from '@lucide/svelte/icons/eye';
	import EyeOffIcon from '@lucide/svelte/icons/eye-off';
	import { m } from '#lib/paraglide/messages.js';
	import type { FullAutoFill } from 'svelte/elements';

	let {
		value = $bindable(''),
		label,
		id,
		name,
		placeholder,
		autocomplete,
		required = false,
		disabled = false,
		error,
		class: className = '',
		oninput,
		onkeydown
	}: {
		value?: string;
		label?: string;
		id?: string;
		name?: string;
		placeholder?: string;
		autocomplete?: FullAutoFill;
		required?: boolean;
		disabled?: boolean;
		error?: string;
		class?: string;
		oninput?: (event: Event) => void;
		onkeydown?: (event: KeyboardEvent) => void;
	} = $props();

	let revealed = $state(false);
	let inputEl: HTMLInputElement | undefined = $state();
	const uid = $props.id();
	const inputId = $derived(id ?? `password-${uid}`);
	const errorId = $derived(`${inputId}-error`);

	const base =
		'w-full rounded-md border bg-bg-toolbar px-2.5 text-xs text-text-main outline-none transition-shadow duration-150 placeholder:text-text-muted focus:border-primary focus:bg-bg-panel focus:shadow-[0_0_0_3px_var(--color-focus-ring)] disabled:cursor-not-allowed disabled:opacity-60';

	// The toggle is a real button and never submits the form. Focus returns to
	// the field so typing continues where the user left off (FD11).
	function toggle() {
		revealed = !revealed;
		inputEl?.focus();
	}
</script>

<div class="flex flex-col gap-1">
	{#if label}
		<label for={inputId} class="text-[11px] font-semibold text-text-muted">{label}</label>
	{/if}
	<div class="relative">
		<input
			bind:this={inputEl}
			id={inputId}
			{name}
			type={revealed ? 'text' : 'password'}
			{placeholder}
			{autocomplete}
			{required}
			{disabled}
			bind:value
			{oninput}
			{onkeydown}
			class="{base} {error ? 'border-danger' : 'border-border'} h-9 pr-9 {className}"
			aria-invalid={error ? 'true' : undefined}
			aria-describedby={error ? errorId : undefined}
		/>
		<button
			type="button"
			onclick={toggle}
			aria-pressed={revealed}
			aria-label={revealed
				? m.ui_passwordinput_hide_password()
				: m.ui_passwordinput_show_password()}
			title={revealed ? m.ui_passwordinput_hide_password() : m.ui_passwordinput_show_password()}
			class="absolute inset-y-0 right-0 flex w-9 items-center justify-center rounded-r-md text-text-muted transition-colors hover:text-text-main focus:outline-none focus-visible:ring-2 focus-visible:ring-primary"
		>
			{#if revealed}
				<EyeOffIcon class="h-4 w-4" aria-hidden="true" />
			{:else}
				<EyeIcon class="h-4 w-4" aria-hidden="true" />
			{/if}
		</button>
	</div>
	{#if error}
		<p id={errorId} class="text-[11px] text-danger">{error}</p>
	{/if}
</div>
