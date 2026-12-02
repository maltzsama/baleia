// The result of a retriever's refresh, as the list and the details page show
// it (#1253). It is not the retriever's own status: active or paused describes
// its schedule, this describes how the last run went.
const KNOWN = new Set(['running', 'finished', 'failed']);

/** A refresh status the badge has a label for; anything else reads "Unknown". */
export function refreshStatus(value: string | null | undefined): string {
	return value && KNOWN.has(value) ? value : 'unknown';
}
