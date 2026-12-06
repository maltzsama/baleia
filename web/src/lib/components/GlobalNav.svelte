<script lang="ts">
	import ChartNoAxesColumnIcon from '@lucide/svelte/icons/chart-no-axes-column';
	import DatabaseIcon from '@lucide/svelte/icons/database';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import StarIcon from '@lucide/svelte/icons/star';
	import KeyIcon from '@lucide/svelte/icons/key';
	import LogOutIcon from '@lucide/svelte/icons/log-out';
	import SettingsIcon from '@lucide/svelte/icons/settings';
	import ShieldIcon from '@lucide/svelte/icons/shield';
	import Table2Icon from '@lucide/svelte/icons/table-2';
	import TerminalIcon from '@lucide/svelte/icons/terminal';
	import UserIcon from '@lucide/svelte/icons/user';
	import ZoomInIcon from '@lucide/svelte/icons/zoom-in';
	import { m } from '#lib/paraglide/messages.js';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { locate, railAreas, type AreaKey } from '#lib/nav/sections.js';
	import { visibleSections } from '#lib/settings/sections.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { canGlobal } from '#lib/authz/can.js';
	import Logo from '#lib/components/Logo.svelte';

	let menuOpen = $state(false);

	// One icon per area (#464): its name is the tooltip and the accessible
	// name, and its pages are tabs in the header. Settings is administration,
	// shown only to someone who can open one of its sections.
	const current = $derived(locate(page.url.pathname)?.area.key ?? null);
	// Governance is for whoever can manage data policies: a global admin, or
	// the owner of a connection (someone who could create one).
	const showGovernance = $derived(
		canGlobal(authStore.user, 'manage_data_policies') ||
			canGlobal(authStore.user, 'create_connection')
	);
	const mainAreas = $derived(
		railAreas.filter(
			(area) => area.key !== 'settings' && (area.key !== 'governance' || showGovernance)
		)
	);
	const settingsArea = railAreas.find((area) => area.key === 'settings')!;
	const showSettings = $derived(visibleSections(authStore.user).length > 0);

	// One Lucide icon per area (24×24, stroked like the rest of the shell).
	const icons: Record<AreaKey, typeof TerminalIcon> = {
		favorites: StarIcon,
		sql: TerminalIcon,
		data: Table2Icon,
		explore: ZoomInIcon,
		content: FolderIcon,
		connections: DatabaseIcon,
		governance: ShieldIcon,
		monitoring: ChartNoAxesColumnIcon,
		settings: SettingsIcon,
		profile: UserIcon
	};

	function toggleMenu() {
		menuOpen = !menuOpen;
	}

	function handleClickOutside(e: MouseEvent) {
		const target = e.target as HTMLElement;
		if (!target.closest('[data-avatar-menu]')) {
			menuOpen = false;
		}
	}

	function handleKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape') menuOpen = false;
	}

	$effect(() => {
		if (menuOpen) {
			document.addEventListener('click', handleClickOutside);
			document.addEventListener('keydown', handleKeydown);
			return () => {
				document.removeEventListener('click', handleClickOutside);
				document.removeEventListener('keydown', handleKeydown);
			};
		}
	});
</script>

{#snippet entry(key: AreaKey, href: string, label: string)}
	{@const Glyph = icons[key]}
	<a
		href={resolve(href as '')}
		title={label}
		aria-current={current === key ? 'page' : undefined}
		class="flex h-10 w-10 items-center justify-center rounded-[10px] no-underline transition-colors duration-150
			{current === key
			? 'bg-[#ffeb87] text-[#3a1061]'
			: 'text-[#c9b8e0] hover:bg-white/10 hover:text-white'}"
	>
		<Glyph class="h-[18px] w-[18px]" aria-hidden="true" />
		<span class="sr-only">{label}</span>
	</a>
{/snippet}

<nav
	aria-label={m.nav_primary()}
	class="z-10 flex w-14 shrink-0 flex-col items-center justify-between bg-brand-dark py-3"
>
	<div class="flex flex-col items-center gap-1">
		<a href={resolve('/')} title={m.common_baleia()} class="mb-3 flex text-white">
			<Logo class="h-[30px] w-[30px]" />
			<span class="sr-only">{m.common_baleia()}</span>
		</a>
		{#each mainAreas as area (area.key)}
			{@render entry(area.key, area.href, area.label())}
		{/each}
	</div>

	<div class="flex flex-col items-center gap-2">
		{#if showSettings}
			{@render entry(settingsArea.key, settingsArea.href, settingsArea.label())}
		{/if}
		<div data-avatar-menu class="relative">
			<button
				type="button"
				onclick={toggleMenu}
				title={authStore.user?.name ?? ''}
				aria-haspopup="menu"
				aria-expanded={menuOpen}
				class="w-[30px] h-[30px] rounded-full bg-white/10 flex items-center justify-center text-[11px] font-bold text-white no-underline border-none cursor-pointer transition-colors hover:bg-white/15"
			>
				{authStore.initials}
			</button>
			{#if menuOpen}
				<div
					class="absolute bottom-full left-0 mb-2 w-40 bg-[#2a0c4a] border border-white/10 rounded-lg shadow-xl overflow-hidden z-50"
				>
					{#each [{ href: '/profile', label: m.nav_profile(), icon: icons.profile }, { href: '/profile/api-keys', label: m.nav_page_api_keys(), icon: KeyIcon }] as item (item.href)}
						{@const ItemIcon = item.icon}
						<a
							href={resolve(item.href as 'profile')}
							onclick={() => (menuOpen = false)}
							class="flex items-center gap-2.5 px-3.5 py-2.5 text-[13px] text-[#e7ddf5] no-underline transition-colors duration-150 hover:bg-white/10"
						>
							<ItemIcon class="w-4 h-4" aria-hidden="true" />
							{item.label}
						</a>
					{/each}
					<button
						onclick={authStore.logout}
						class="flex items-center gap-2.5 w-full px-3.5 py-2.5 text-[13px] text-[#e7ddf5] transition-colors duration-150 hover:bg-white/10 border-none bg-transparent cursor-pointer text-left"
					>
						<LogOutIcon class="w-4 h-4" />
						{m.components_globalnav_logout()}
					</button>
				</div>
			{/if}
		</div>
	</div>
</nav>
