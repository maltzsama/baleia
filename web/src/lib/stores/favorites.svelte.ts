// What the person marked as a favorite in a workspace (#1213). The server keeps
// the list per person and workspace, so it follows them between browsers; this
// store holds the copy of one workspace at a time.
//
// Every read takes the workspace it is for and answers only when the held copy is
// that workspace's, so a switch can never show the previous one's items, even for
// the moment before the next copy arrives. An answer that comes back after the
// switch is dropped.
import { m } from '#lib/paraglide/messages.js';
import { apiErrorMessage, client } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import { authStore } from '#lib/stores/auth.svelte.js';
import { createLatest } from '#lib/util/latest.js';

export type Favorite = components['schemas']['Favorite'];
export type FavoriteKind = components['schemas']['FavoriteKind'];
export type FavoritesStatus = 'idle' | 'loading' | 'ready' | 'error';

const keyOf = (kind: FavoriteKind, id: string) => `${kind}:${id}`;

function createFavoritesStore() {
	// What the held copy is of: the person and the workspace.
	let held = $state('');
	let items = $state.raw<Favorite[]>([]);
	let status = $state<FavoritesStatus>('idle');
	let error = $state('');
	// The items being added or removed, so one click is one request.
	let busy = $state.raw<readonly string[]>([]);
	const latest = createLatest();
	// Counts the copies held: an answer to a request made for an earlier one (the
	// same workspace, left and entered again) is not for the copy shown now.
	let generation = 0;

	const scopeOf = (workspaceId: string) =>
		workspaceId ? `${authStore.user?.id ?? ''}|${workspaceId}` : '';

	function reset(workspaceId: string) {
		generation++;
		held = scopeOf(workspaceId);
		items = [];
		busy = [];
		error = '';
		status = workspaceId ? 'loading' : 'idle';
	}

	/** Reads the workspace's favorites again; a failure keeps what was shown. */
	async function load(workspaceId: string): Promise<void> {
		const current = latest.begin();
		if (scopeOf(workspaceId) !== held) reset(workspaceId);
		if (!workspaceId) return;
		status = items.length > 0 || status === 'ready' ? status : 'loading';
		error = '';
		try {
			const { data, error: failure } = await client.GET('/workspaces/{id}/favorites', {
				params: { path: { id: workspaceId } }
			});
			if (!current()) return;
			if (data) {
				items = data.data;
				status = 'ready';
			} else {
				error = apiErrorMessage(failure, m.favorites_could_not_load());
				status = 'error';
			}
		} catch {
			if (!current()) return;
			error = m.favorites_could_not_load();
			status = 'error';
		}
	}

	/** Loads the workspace's favorites unless they are loaded or loading. */
	function ensure(workspaceId: string): void {
		if (scopeOf(workspaceId) === held && status !== 'idle') return;
		void load(workspaceId);
	}

	async function change(
		workspaceId: string,
		kind: FavoriteKind,
		id: string,
		favorite: boolean
	): Promise<{ error?: string }> {
		const key = keyOf(kind, id);
		const scope = scopeOf(workspaceId);
		if (scope !== held || busy.includes(key)) return {};
		const copy = generation;
		busy = [...busy, key];
		const path = { id: workspaceId, kind, resource_id: id };
		let failure: string | undefined;
		let added: Favorite | undefined;
		try {
			if (favorite) {
				const res = await client.PUT('/workspaces/{id}/favorites/{kind}/{resource_id}', {
					params: { path }
				});
				added = res.data;
				if (!res.data) failure = apiErrorMessage(res.error, m.favorites_update_failed());
			} else {
				const res = await client.DELETE('/workspaces/{id}/favorites/{kind}/{resource_id}', {
					params: { path }
				});
				if (res.error) failure = apiErrorMessage(res.error, m.favorites_update_failed());
			}
		} catch {
			failure = m.favorites_update_failed();
		}
		// The person left the workspace meanwhile, even to come back: the answer is
		// not for what is shown.
		if (copy !== generation) return {};
		busy = busy.filter((entry) => entry !== key);
		if (failure) return { error: failure };
		const rest = items.filter((item) => keyOf(item.kind, item.resource_id) !== key);
		items = added ? [added, ...rest] : rest;
		return {};
	}

	return {
		/** The favorites of `workspaceId`; none until that workspace's copy is held. */
		list(workspaceId: string): readonly Favorite[] {
			return scopeOf(workspaceId) === held ? items : [];
		},
		status(workspaceId: string): FavoritesStatus {
			return scopeOf(workspaceId) === held ? status : 'idle';
		},
		error(workspaceId: string): string {
			return scopeOf(workspaceId) === held ? error : '';
		},
		has(workspaceId: string, kind: FavoriteKind, id: string): boolean {
			return (
				scopeOf(workspaceId) === held &&
				items.some((i) => keyOf(i.kind, i.resource_id) === keyOf(kind, id))
			);
		},
		pending(workspaceId: string, kind: FavoriteKind, id: string): boolean {
			return scopeOf(workspaceId) === held && busy.includes(keyOf(kind, id));
		},
		ensure,
		load,
		add: (workspaceId: string, kind: FavoriteKind, id: string) =>
			change(workspaceId, kind, id, true),
		remove: (workspaceId: string, kind: FavoriteKind, id: string) =>
			change(workspaceId, kind, id, false),
		/** Forgets everything, as on sign-out. */
		clear(): void {
			latest.cancel();
			reset('');
		}
	};
}

export const favorites = createFavoritesStore();
