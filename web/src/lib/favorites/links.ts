// Where a favorite opens (#1213). The addresses are the ones the pages already
// write for the item when it is opened by hand, so a link made here and one
// copied from the browser are the same.
import type { Favorite } from '#lib/stores/favorites.svelte.js';

export function favoritePath(workspaceId: string, item: Favorite): string {
	if (item.kind === 'saved_query') return `/sql/q/${item.resource_id}`;
	const params = new URLSearchParams({ ws: workspaceId, catalog: item.catalog_id ?? '' });
	for (const level of item.namespace ?? []) params.append('ns', level);
	params.set('table', item.name);
	return `/data?${params.toString()}`;
}
