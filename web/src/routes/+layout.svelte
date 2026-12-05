<script lang="ts">
	import '../app.css';
	// UI font (IBM Plex Sans, --font-ui), self-hosted via Fontsource: the
	// weights the UI uses (normal, medium, semibold, bold). Never a CDN.
	import '@fontsource/ibm-plex-sans/400.css';
	import '@fontsource/ibm-plex-sans/500.css';
	import '@fontsource/ibm-plex-sans/600.css';
	import '@fontsource/ibm-plex-sans/700.css';
	// Query-editor code font (Sometype Mono), self-hosted via Fontsource.
	// Only the query editor uses it; everything else stays on --font-mono.
	import '@fontsource/sometype-mono/400.css';
	import '@fontsource/sometype-mono/500.css';
	import '@fontsource/sometype-mono/600.css';
	import '@fontsource/sometype-mono/700.css';
	// Results-grid data cell code font (DM Mono); 400-italic renders NULL cells.
	import '@fontsource/dm-mono/400.css';
	import '@fontsource/dm-mono/400-italic.css';
	// Display font for the Baleia wordmark (Monoton, --font-display): single
	// weight, so only 400 exists.
	import '@fontsource/monoton/400.css';
	import { onMount } from 'svelte';
	import { afterNavigate } from '$app/navigation';
	import { configureSession } from '#lib/auth/session.js';
	import { initLocale } from '#lib/i18n/locale.svelte.js';
	import { recordNavigation } from '#lib/navigation/history.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { applyMode, preferences } from '#lib/stores/preferences.svelte.js';

	let { children } = $props();

	// Feeds the "Go back" affordance of the error surfaces (#1082).
	afterNavigate(({ from }) => {
		if (from) recordNavigation();
	});

	onMount(() => {
		// Keep <html lang> in sync with the resolved locale (#67).
		initLocale();
		// A logout in another tab clears this tab too (#263).
		configureSession({
			onLogout: () => {
				authStore.clear();
				if (!window.location.pathname.startsWith('/login')) window.location.href = '/login';
			}
		});

		// The theme follows the choice, or the system's mode, on every route.
		return preferences.start();
	});

	$effect(() => applyMode(preferences.dark));
</script>

{@render children()}
