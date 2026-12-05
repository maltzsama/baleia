<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import {
		FONT_SIZES,
		LANDING_CHOICES,
		TAB_SIZES,
		THEME_CHOICES,
		parseLanding,
		parseTheme,
		preferences
	} from '#lib/stores/preferences.svelte.js';
	import Button from '#lib/ui/Button.svelte';
	import Select from '#lib/ui/Select.svelte';

	// The profile's side of the preferences (#1274). The header and the login
	// page change the same store, so the three controls always agree. Everything
	// here is remembered by this browser, and applies as it is chosen.
	const themeLabels = {
		system: () => m.settings_profile_theme_system(),
		light: () => m.settings_profile_theme_light(),
		dark: () => m.settings_profile_theme_dark()
	};
	const themeOptions = $derived(
		THEME_CHOICES.map((choice) => ({ value: choice, label: themeLabels[choice]() }))
	);
	const landingLabels = {
		home: () => m.settings_profile_landing_home(),
		sql: () => m.settings_profile_landing_sql()
	};
	const landingOptions = $derived(
		LANDING_CHOICES.map((choice) => ({ value: choice, label: landingLabels[choice]() }))
	);
	const fontOptions = $derived(
		FONT_SIZES.map((size) => ({
			value: String(size),
			label: m.settings_profile_font_size_option({ size })
		}))
	);
	const tabOptions = $derived(
		TAB_SIZES.map((size) => ({
			value: String(size),
			label: m.settings_profile_tab_size_option({ size })
		}))
	);
</script>

<div class="mt-3 grid gap-3 sm:max-w-xl sm:grid-cols-3">
	<Select
		label={m.settings_profile_color_theme()}
		options={themeOptions}
		value={preferences.theme}
		onchange={(event) =>
			preferences.setTheme(parseTheme((event.currentTarget as HTMLSelectElement).value))}
	/>
	<Select
		label={m.settings_profile_font_size()}
		options={fontOptions}
		value={String(preferences.fontSize)}
		onchange={(event) =>
			preferences.setFontSize(Number((event.currentTarget as HTMLSelectElement).value))}
	/>
	<Select
		label={m.settings_profile_tab_size()}
		options={tabOptions}
		value={String(preferences.tabSize)}
		onchange={(event) =>
			preferences.setTabSize(Number((event.currentTarget as HTMLSelectElement).value))}
	/>
</div>
<div class="mt-3 sm:max-w-xl">
	<Select
		label={m.settings_profile_landing()}
		options={landingOptions}
		value={preferences.landing}
		onchange={(event) =>
			preferences.setLanding(parseLanding((event.currentTarget as HTMLSelectElement).value))}
	/>
</div>
<label class="mt-3 flex items-center gap-2 text-[12px]">
	<input
		type="checkbox"
		checked={preferences.wrap}
		onchange={(event) => preferences.setWrap((event.currentTarget as HTMLInputElement).checked)}
	/>
	{m.settings_profile_wrap_lines()}
</label>
<p class="mt-1.5 text-[11px] text-text-muted">{m.settings_profile_display_hint()}</p>
<div class="mt-3">
	<Button disabled={!preferences.changed} onclick={() => preferences.reset()}>
		{m.settings_profile_reset_display()}
	</Button>
</div>
