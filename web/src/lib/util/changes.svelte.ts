import { untrack } from 'svelte';

/**
 * Tells whether a form differs from the last saved or loaded state (#1236).
 *
 * `snapshot` returns the form's fields. The baseline is kept as text in memory
 * only, so a form that holds a secret is never written to browser storage.
 * Call `markClean()` once the form has loaded and after every successful save.
 */
export function trackChanges(snapshot: () => unknown) {
	let baseline = $state(untrack(() => JSON.stringify(snapshot())));
	const dirty = $derived(JSON.stringify(snapshot()) !== baseline);
	return {
		get dirty() {
			return dirty;
		},
		markClean() {
			// Untracked: an effect that calls this must not depend on the fields.
			baseline = untrack(() => JSON.stringify(snapshot()));
		}
	};
}
