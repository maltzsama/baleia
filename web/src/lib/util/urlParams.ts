import type { ReadonlyURL } from '$app/state';

/**
 * The URL with some query parameters set or removed and everything else kept
 * (the path, the other parameters such as `ws`, and the hash). An empty,
 * null or undefined value removes the parameter. Pages pass the result to
 * SvelteKit's `goto` with `replaceState`, never to `history.replaceState`,
 * which would overwrite SvelteKit's own history state (#1235).
 */
export function withParams(
	url: ReadonlyURL,
	patch: Record<string, string | null | undefined>
): string {
	const next = new URL(url.href);
	for (const [key, value] of Object.entries(patch)) {
		if (value) next.searchParams.set(key, value);
		else next.searchParams.delete(key);
	}
	return `${next.pathname}${next.search}${next.hash}`;
}
