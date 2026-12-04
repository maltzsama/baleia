// What the "Create retriever" actions hand to the new-retriever form (#1269).
//
// The query is copied into the form, so a retriever never follows later edits of
// the saved query it came from. The draft lives in memory only and is taken once:
// reloading the form page starts a blank form, not a stale copy.

/** Where the query was written, to say what differs from where it will run. */
export type RetrieverOrigin = {
	/** The engine's name, as the person knows it. */
	engine: string;
	/** The engine catalog the query ran against. */
	catalog: string;
	/** The default schema it ran with, empty when it had none. */
	schema: string;
};

export type RetrieverDraft = {
	sql: string;
	/** A suggested name, usually the saved query's. */
	name: string;
	origin: RetrieverOrigin | null;
};

let pending = $state.raw<RetrieverDraft | null>(null);

export const retrieverDraft = {
	offer(draft: RetrieverDraft) {
		pending = draft;
	},
	/** The draft offered, once; null when there is none. */
	take(): RetrieverDraft | null {
		const draft = pending;
		pending = null;
		return draft;
	}
};
