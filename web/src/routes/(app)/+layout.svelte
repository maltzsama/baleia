<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import GlobalNav from '#lib/components/GlobalNav.svelte';
	import Header from '#lib/components/Header.svelte';
	import SessionExpired from '#lib/components/SessionExpired.svelte';
	import GlobalSearch from '#lib/search/GlobalSearch.svelte';
	import AssistantPanel from '#lib/assistant/Panel.svelte';
	import { assistantStore } from '#lib/assistant/store.svelte.js';
	import { assistantUi } from '#lib/assistant/ui.svelte.js';
	import Drawer from '#lib/ui/Drawer.svelte';
	import Toaster from '#lib/ui/Toaster.svelte';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { configureAuth } from '#lib/api/client.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { preferences } from '#lib/stores/preferences.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { catalogAccessStore } from '#lib/stores/catalogAccess.svelte.js';

	let { children } = $props();
	let expired = $state(false);
	let searchOpen = $state(false);
	// The workbench has the assistant in its sidebar; every other page, a drawer (#1271).
	const onWorkbench = $derived(page.url.pathname.startsWith('/sql'));

	function signInAgain() {
		const next = `${window.location.pathname}${window.location.search}`;
		window.location.href = `/login?next=${encodeURIComponent(next)}`;
	}

	onMount(async () => {
		// A failed refresh opens the modal; drafts survive because they are
		// persisted per user and workspace (#112, #290).
		configureAuth({ onSessionExpired: () => (expired = true) });
		authStore.load();
		void assistantStore.loadStatus();
		await workspaceStore.load();
	});

	// Mod-I opens the assistant outside the Workbench, whose sidebar has its own
	// handler. A focused text field keeps the key.
	onMount(() => {
		function onKey(event: KeyboardEvent) {
			if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'i') return;
			if (onWorkbench || !assistantStore.enabled) return;
			const target = event.target as HTMLElement | null;
			if (target?.closest('input, textarea, select, [contenteditable="true"], .cm-editor')) return;
			event.preventDefault();
			assistantUi.open(false);
		}
		window.addEventListener('keydown', onKey);
		return () => window.removeEventListener('keydown', onKey);
	});

	// The global search shortcut (#1061): Mod-K outside the Workbench, which
	// keeps Mod-K for its command palette. A focused text field keeps the key.
	onMount(() => {
		function onKey(event: KeyboardEvent) {
			if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'k') return;
			if (page.url.pathname.startsWith('/sql')) return;
			const target = event.target as HTMLElement | null;
			if (target?.closest('input, textarea, select, [contenteditable="true"], .cm-editor')) return;
			event.preventDefault();
			searchOpen = true;
		}
		window.addEventListener('keydown', onKey);
		return () => window.removeEventListener('keydown', onKey);
	});
</script>

<!-- A grant made in another tab or screen is picked up when this window is used
     again (#975). -->
<svelte:window onfocus={() => catalogAccessStore.focused()} />
<svelte:document
	onvisibilitychange={() => {
		if (document.visibilityState === 'visible') catalogAccessStore.focused();
	}}
/>

<!-- Skips the repeated navigation (#466); visible when focused. -->
<a
	href="#main-content"
	class="sr-only z-[200] rounded-md bg-primary-solid px-3 py-2 text-[13px] font-semibold text-white focus:not-sr-only focus:fixed focus:left-2 focus:top-2"
>
	{m.layout_skip_to_content()}
</a>
<div class="h-screen flex overflow-hidden">
	<GlobalNav />
	<div class="flex-1 flex flex-col overflow-hidden">
		<Header
			onToggleDark={() => preferences.toggleDark()}
			dark={preferences.dark}
			onsearch={() => (searchOpen = true)}
			onassistant={assistantStore.enabled ? () => assistantUi.open(onWorkbench) : undefined}
		/>
		<!-- The one main landmark of every app page. -->
		<main
			id="main-content"
			tabindex="-1"
			class="flex min-h-0 flex-1 flex-col overflow-hidden outline-none"
		>
			{@render children()}
		</main>
	</div>
</div>

{#if assistantStore.enabled && !onWorkbench}
	<Drawer bind:open={assistantUi.drawerOpen} title={m.assistant_drawer_title()}>
		<div class="-m-5 h-[calc(100%+2.5rem)]">
			<AssistantPanel />
		</div>
	</Drawer>
{/if}
<GlobalSearch
	bind:open={searchOpen}
	workspaceId={workspaceStore.current?.id ?? ''}
	workspaceName={workspaceStore.current?.name}
/>
<SessionExpired bind:open={expired} onsignin={signInAgain} />
<Toaster />
