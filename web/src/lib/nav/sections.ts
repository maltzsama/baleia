// Navigation areas (#464, #465): one entry per area of the product, each with
// the pages it groups. The rail, the area tabs and the header title read this
// one map, so a page is named the same everywhere. Routes do not change: a
// page's href is the route it already had.
import { m } from '#lib/paraglide/messages.js';
import { sectionForPath } from '#lib/settings/sections.js';
import type { Features } from '#lib/stores/auth.svelte.js';

export type AreaKey =
	| 'favorites'
	| 'sql'
	| 'data'
	| 'explore'
	| 'content'
	| 'connections'
	| 'governance'
	| 'monitoring'
	| 'settings'
	| 'profile';

export type NavPage = {
	readonly href: string;
	readonly label: () => string;
	/** Shown only when this /auth/me feature flag is on. */
	readonly feature?: keyof Features;
};

export type NavArea = {
	readonly key: AreaKey;
	readonly label: () => string;
	/** Where the area opens: its first page. */
	readonly href: string;
	readonly pages: readonly NavPage[];
	/**
	 * Routes that belong to the area without being one of its pages: no tab, no
	 * rail entry, but the area stays highlighted and titles the header (#1244).
	 */
	readonly routes?: readonly string[];
	/** Outside the rail, for example pages opened from the avatar menu. */
	readonly hideFromRail?: boolean;
};

export const navAreas: readonly NavArea[] = [
	{
		key: 'sql',
		label: m.nav_sql,
		href: '/sql',
		pages: [
			{ href: '/sql', label: m.nav_page_editor },
			{ href: '/history', label: m.nav_page_history }
		]
	},
	{
		key: 'data',
		label: m.nav_data,
		href: '/data',
		pages: [
			{ href: '/data', label: m.nav_page_explorer },
			{ href: '/data/docs', label: m.nav_page_docs }
		]
	},
	{
		key: 'explore',
		label: m.nav_explore,
		href: '/explore',
		pages: [
			{ href: '/explore', label: m.nav_page_explore },
			{ href: '/models', label: m.nav_page_models }
		]
	},
	{
		key: 'content',
		label: m.nav_content,
		href: '/content',
		pages: [
			{ href: '/content', label: m.nav_page_spaces },
			{ href: '/metrics', label: m.nav_page_metrics },
			{ href: '/retrievers', label: m.nav_page_retrievers, feature: 'retrievers' },
			{ href: '/content/trash', label: m.nav_page_trash }
		]
	},
	{
		key: 'favorites',
		label: m.favorites_title,
		href: '/favorites',
		pages: [{ href: '/favorites', label: m.favorites_title }]
	},
	{
		key: 'connections',
		label: m.nav_connections,
		href: '/connections',
		pages: [
			{ href: '/connections', label: m.nav_page_connections },
			{ href: '/catalogs', label: m.nav_page_catalogs },
			{ href: '/engines', label: m.nav_page_engines }
		]
	},
	// Data policies (ADR 0028): By object, By subject and Revisions.
	{
		key: 'governance',
		label: m.nav_governance,
		href: '/governance',
		pages: [
			{ href: '/governance', label: m.nav_page_by_object },
			{ href: '/governance/subjects', label: m.nav_page_by_subject },
			{ href: '/governance/revisions', label: m.nav_page_revisions }
		]
	},
	{
		key: 'monitoring',
		label: m.nav_monitoring,
		href: '/monitoring',
		pages: [{ href: '/monitoring', label: m.nav_monitoring }],
		// Per-table maintenance opens from Monitoring and links back to it.
		routes: ['/maintenance']
	},
	// Settings keeps its own section nav (lib/settings/sections.ts).
	{ key: 'settings', label: m.nav_settings, href: '/settings', pages: [] },
	// Personal pages: opened from the avatar menu, not from the rail.
	{
		key: 'profile',
		label: m.nav_profile,
		href: '/profile',
		hideFromRail: true,
		pages: [
			{ href: '/profile', label: m.nav_profile },
			{ href: '/profile/api-keys', label: m.nav_page_api_keys }
		]
	}
];

/** Areas with a rail entry; profile lives in the avatar menu. */
export const railAreas: readonly NavArea[] = navAreas.filter((area) => !area.hideFromRail);

function under(pathname: string, href: string): boolean {
	return pathname === href || pathname.startsWith(`${href}/`);
}

/** The pages of an area the user can see (feature flags applied). */
export function visiblePages(area: NavArea, features: Features | undefined): NavPage[] {
	return area.pages.filter((page) => !page.feature || features?.[page.feature]);
}

function longestByHref<T extends { href: string }>(
	pathname: string,
	items: readonly T[]
): T | null {
	let best: T | null = null;
	for (const item of items) {
		if (under(pathname, item.href) && (!best || item.href.length > best.href.length)) {
			best = item;
		}
	}
	return best;
}

/**
 * The area and page a path belongs to. The longest matching page wins, so
 * /data/docs is Docs (not Explorer) and /content/trash is Trash.
 */
export function locate(pathname: string): { area: NavArea; page: NavPage | null } | null {
	let best: { area: NavArea; page: NavPage } | null = null;
	for (const area of navAreas) {
		const page = longestByHref(pathname, area.pages);
		if (page && (!best || page.href.length > best.page.href.length)) {
			best = { area, page };
		}
	}
	if (best) return best;
	const area = longestByHref(pathname, navAreas);
	if (area) return { area, page: null };
	const owner = navAreas.find((candidate) =>
		candidate.routes?.some((route) => under(pathname, route))
	);
	return owner ? { area: owner, page: null } : null;
}

/**
 * The header title for a path: the area, plus the page when the area has
 * several (SQL · History, Data · Docs), or the settings section.
 */
export function sectionTitle(pathname: string, features?: Features): string {
	const found = locate(pathname);
	if (!found) return '';
	const { area, page } = found;
	const areaLabel = area.label();
	if (area.key === 'settings') {
		const section = sectionForPath(pathname);
		return section ? `${areaLabel} · ${section.label}` : areaLabel;
	}
	const pages = features === undefined ? area.pages : visiblePages(area, features);
	const pageLabel = page?.label();
	if (!page || !pages.includes(page) || pages.length < 2 || pageLabel === areaLabel)
		return areaLabel;
	return `${areaLabel} · ${pageLabel}`;
}
