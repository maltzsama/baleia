<script lang="ts">
	import StarIcon from '@lucide/svelte/icons/star';
	import { m } from '#lib/paraglide/messages.js';
	import { favorites, type FavoriteKind } from '#lib/stores/favorites.svelte.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';

	let {
		workspaceId,
		kind,
		id,
		name,
		class: className = ''
	}: {
		workspaceId: string;
		kind: FavoriteKind;
		id: string;
		/** The item's name, for the accessible name. */
		name: string;
		class?: string;
	} = $props();

	$effect(() => favorites.ensure(workspaceId));

	const marked = $derived(favorites.has(workspaceId, kind, id));
	const ready = $derived(favorites.status(workspaceId) === 'ready');
	// A read that failed leaves the star asking to try again, not dead.
	const failed = $derived(favorites.status(workspaceId) === 'error');
	const pending = $derived(favorites.pending(workspaceId, kind, id));

	async function toggle(event: MouseEvent) {
		// A star inside a row must not also open the row.
		event.stopPropagation();
		if (failed) {
			await favorites.load(workspaceId);
			if (favorites.status(workspaceId) === 'error') toasts.error(favorites.error(workspaceId));
			return;
		}
		const result = marked
			? await favorites.remove(workspaceId, kind, id)
			: await favorites.add(workspaceId, kind, id);
		if (result.error) toasts.error(result.error);
	}
</script>

<button
	type="button"
	class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded border-none bg-transparent text-text-muted hover:enabled:bg-bg-toolbar hover:enabled:text-text-main disabled:cursor-not-allowed disabled:opacity-50 {className}"
	aria-label={m.favorites_toggle({ name })}
	aria-pressed={marked}
	title={failed ? m.favorites_retry() : marked ? m.favorites_remove() : m.favorites_add()}
	disabled={(!ready && !failed) || pending}
	onclick={toggle}
>
	<StarIcon class="h-3.5 w-3.5 {marked ? 'fill-current text-primary' : ''}" aria-hidden="true" />
</button>
