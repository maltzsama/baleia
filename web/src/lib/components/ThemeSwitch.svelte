<script lang="ts">
	import MoonIcon from '@lucide/svelte/icons/moon';
	import SunIcon from '@lucide/svelte/icons/sun';
	import { m } from '#lib/paraglide/messages.js';
	import { preferences } from '#lib/stores/preferences.svelte.js';

	let { class: className = '' }: { class?: string } = $props();
	const dark = $derived(preferences.dark);
</script>

<div class="flex items-center gap-1.5 text-[11px] text-text-muted {className}">
	<SunIcon class="w-[13px] h-[13px]" />
	<!-- A native switch button (#484): named, Enter and Space both toggle. -->
	<button
		type="button"
		role="switch"
		aria-checked={dark}
		aria-label={m.login_dark_theme()}
		onclick={() => preferences.toggleDark()}
		class="w-8 h-[18px] rounded-full cursor-pointer relative border-none p-0 transition-colors duration-200
			{dark ? 'bg-[#9f6cef]' : 'bg-border-hover'}"
	>
		<span
			class="absolute w-[14px] h-[14px] bg-white rounded-full top-[2px] left-[2px] shadow-sm transition-transform duration-200
			{dark ? 'translate-x-[14px]' : 'translate-x-0'}"
		></span>
	</button>
	<MoonIcon class="w-[13px] h-[13px]" />
</div>
