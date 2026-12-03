// The link to one execution (#1208). It names the workspace and the run and
// nothing else, so it opens the same details wherever it is pasted. It grants no
// access: the API decides, and a run the reader may not see reads as not found.
export function executionPath(workspaceId: string, executionId: string): string {
	const params = new URLSearchParams({ ws: workspaceId, execution: executionId });
	return `/history?${params.toString()}`;
}

/** The absolute link; `origin` is the page's own (`location.origin`). */
export function executionLink(origin: string, workspaceId: string, executionId: string): string {
	return `${origin}${executionPath(workspaceId, executionId)}`;
}
