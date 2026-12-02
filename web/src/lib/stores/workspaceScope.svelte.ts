import { untrack } from 'svelte';
import { workspaceStore } from '$lib/stores/workspace.svelte';

/**
 * Runs `onChange` for the workspace on screen, now and again every time the user
 * switches workspace. The page clears what belongs to the previous workspace in
 * it (data, filters that name its spaces, dialogs, selections) and loads the new
 * one, so nothing of workspace A stays actionable under workspace B (#1226).
 * `id` is empty until the workspace list has loaded. Call it while the component
 * initializes.
 */
export function watchWorkspace(onChange: (workspaceId: string, previousId: string | null) => void) {
	let previous: string | null = null;
	// A derived, so reloading the workspace list (a new object with the same id)
	// does not count as a switch.
	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	$effect(() => {
		const id = workspaceId;
		untrack(() => {
			const before = previous;
			previous = id;
			onChange(id, before);
		});
	});
}
