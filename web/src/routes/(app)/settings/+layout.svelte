<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { browser } from '$app/env';
	import PanelResizer from '#lib/ui/PanelResizer.svelte';
	import { loadWidth } from '#lib/ui/panelWidth.js';
	import { page } from '$app/state';
	import Forbidden from '#lib/components/Forbidden.svelte';
	import SettingsNav from '#lib/components/SettingsNav.svelte';
	import { canAccessSection, sectionEnabled, sectionForPath } from '#lib/settings/sections.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';

	let { children } = $props();
	// The section list can be widened (#468).
	const NAV = { min: 160, max: 320, initial: 200 };
	let navWidth = $state(browser ? loadWidth('settings-nav', NAV) : NAV.initial);

	const section = $derived(sectionForPath(page.url.pathname));
	const enabled = $derived(sectionEnabled(section, authStore.user));
	const allowed = $derived(canAccessSection(section, authStore.user));
</script>

<div class="flex-1 flex overflow-hidden">
	<SettingsNav current={page.url.pathname} width={navWidth} />
	<PanelResizer
		bind:value={navWidth}
		bounds={NAV}
		side="left"
		storageKey="settings-nav"
		label={m.ui_panelresizer_resize_settings_nav()}
	/>
	<div class="flex-1 flex flex-col overflow-hidden">
		{#if authStore.loading}
			<div class="p-7 flex flex-col gap-3">
				<Skeleton height="1.5rem" width="30%" />
				<Skeleton height="1rem" />
				<Skeleton height="1rem" width="80%" />
			</div>
		{:else if !enabled}
			<EmptyState
				title={m.settings_feature_disabled()}
				description={m.settings_feature_disabled_description()}
			/>
		{:else if allowed}
			{@render children()}
		{:else}
			<Forbidden />
		{/if}
	</div>
</div>
