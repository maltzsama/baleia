// Moving and deleting several saved queries at once (#1268). The API changes one
// query per call, so a batch is a loop that records what happened to each item:
// a failure stops nothing, and what is left to do is whatever has not succeeded,
// so running it again never touches an item twice.
import { apiErrorMessage } from '#lib/api/client.js';
import type { QueryFolder } from '#lib/stores/savedQueries.svelte.js';

export type BulkResult = {
	id: string;
	name: string;
	/** The reason it failed; null when it was done. */
	error: string | null;
};

/** The folders of one space as a flat list in tree order, indented by depth. */
export function folderOptions(folders: readonly QueryFolder[]): { value: string; label: string }[] {
	const out: { value: string; label: string }[] = [];
	const walk = (parent: string | null, depth: number, seen: readonly string[]) => {
		for (const folder of folders.filter((f) => (f.parent_id ?? null) === parent)) {
			if (seen.includes(folder.id)) continue;
			out.push({ value: folder.id, label: `${'— '.repeat(depth)}${folder.name}` });
			walk(folder.id, depth + 1, [...seen, folder.id]);
		}
	};
	walk(null, 0, []);
	return out;
}

/**
 * Runs `step` for each item, one after another, and says how each ended. `step`
 * returns the error text, or null when the item is done. `progress` is called
 * after each item; `current` returns false once the caller no longer wants the
 * rest (the dialog was closed), which stops the loop between items.
 */
export async function runBulk<T extends { id: string; name: string }>(
	items: readonly T[],
	step: (item: T) => Promise<string | null>,
	options: { progress?: (done: number) => void; current?: () => boolean } = {}
): Promise<BulkResult[]> {
	const results: BulkResult[] = [];
	for (const item of items) {
		if (options.current && !options.current()) break;
		let error: string | null;
		try {
			error = await step(item);
		} catch (e) {
			error = apiErrorMessage(e);
		}
		results.push({ id: item.id, name: item.name, error });
		options.progress?.(results.length);
	}
	return results;
}

/** The results with a later run's outcome replacing the earlier one of the same item. */
export function mergeResults(before: readonly BulkResult[], after: readonly BulkResult[]) {
	const merged = new Map(before.map((r) => [r.id, r]));
	for (const r of after) merged.set(r.id, r);
	return [...merged.values()];
}
