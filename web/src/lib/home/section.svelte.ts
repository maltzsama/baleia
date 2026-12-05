// One independent section of the home page (#1213): its own loading, empty and
// error states, so a slow or failed read never holds up the others. Loading
// again for another workspace drops the old data first, and an answer that
// arrives after a newer load is ignored.
import { apiErrorMessage } from '#lib/api/client.js';
import { createLatest } from '#lib/util/latest.js';

export type SectionStatus = 'loading' | 'ready' | 'error';

export class Section<T> {
	status = $state<SectionStatus>('loading');
	data = $state.raw<T | null>(null);
	error = $state('');
	private readonly latest = createLatest();

	/** Reads the section; `read` is one API call, `fallback` the localized failure text. */
	async load(
		read: () => Promise<{ data?: T; error?: unknown }>,
		fallback: () => string
	): Promise<void> {
		const current = this.latest.begin();
		this.status = 'loading';
		this.data = null;
		this.error = '';
		try {
			const result = await read();
			if (!current()) return;
			if (result.data !== undefined) {
				this.data = result.data;
				this.status = 'ready';
			} else {
				this.error = apiErrorMessage(result.error, fallback());
				this.status = 'error';
			}
		} catch {
			if (!current()) return;
			this.error = fallback();
			this.status = 'error';
		}
	}

	/** Makes any read in flight stale, as when the page goes away. */
	stop(): void {
		this.latest.cancel();
	}
}
