import { apiErrorMessage } from '#lib/api/errors.js';
// Paged Arrow results (#26, #238). Batches are decoded columnar as they arrive,
// but only the pages the viewer actually reaches are fetched, so a large result
// never materializes fully in the browser.
import type { RecordBatch } from 'apache-arrow';
import { apiFetch } from '#lib/api/client.js';
import { resultsRefusal } from '#lib/errors/catalog.js';
import { UNLOADED, columnMeta, type ColumnMeta } from './format';
import { emptyView, isViewActive, serializeView, type ResultView } from './view';

/** Rows fetched per page. The backend re-emits only the covering batches. */
export const RESULT_PAGE_SIZE = 50_000;
/** Pages kept in memory around the viewport; farther pages are evicted. */
const MAX_CACHED_PAGES = 6;

function countBytes(
	body: ReadableStream<Uint8Array>,
	onProgress: (bytes: number) => void
): ReadableStream<Uint8Array> {
	let total = 0;
	return body.pipeThrough(
		new TransformStream<Uint8Array, Uint8Array>({
			transform(chunk, controller) {
				total += chunk.byteLength;
				onProgress(total);
				controller.enqueue(chunk);
			}
		})
	);
}

/** A failed read of the results, with the HTTP status and code it came back with. */
class ResultsHttpError extends Error {
	constructor(
		message: string,
		readonly status: number,
		// Not `code`: the message is shown as the server wrote it, unless refused.
		readonly apiCode?: string
	) {
		super(message);
	}
}

export async function responseError(response: Response): Promise<ResultsHttpError> {
	const fallback = `Could not load the results (HTTP ${response.status})`;
	const text = await response.text().catch(() => '');
	let message = text ? text.slice(0, 200) : fallback;
	let code: string | undefined;
	try {
		const body = JSON.parse(text) as { message?: string; code?: string };
		message = body.message ?? fallback;
		code = body.code;
	} catch {
		// Not the API's error body: the text is all there is.
	}
	return new ResultsHttpError(message, response.status, code);
}

// The answers that mean these rows may not be shown, as opposed to a read that
// failed on the way.
const WITHHELD = new Set([401, 403, 404, 410]);

function isAbort(error: unknown): boolean {
	return error instanceof DOMException && error.name === 'AbortError';
}

/** One loaded page: its record batches and their cumulative row offsets. */
type Page = { batches: RecordBatch[]; offsets: number[] };

export class ResultsStore {
	columns = $state<ColumnMeta[]>([]);
	/** The statement's full row count, from X-Total-Rows or the statement itself. */
	rowCount = $state(0);
	/** Bumps when a page lands; the raw page map is not itself reactive. */
	version = $state(0);
	bytes = $state(0);
	totalBytes = $state(0);
	done = $state(false);
	loading = $state(false);
	error = $state('');
	/**
	 * The errors catalog code saying why the rows are not served (policies changed,
	 * no longer stored): a retry cannot bring them back.
	 */
	refusal = $state('');
	/** A page fetched while scrolling failed; the grid offers a retry. */
	pageError = $state('');
	/** How the grid looks at the result: sorted, filtered, searched, laid out (#1203). */
	view = $state<ResultView>(emptyView());
	/** The rows of the stored result, whatever the view keeps of them. */
	totalRows = $state(0);
	/** The view is being read from the server. */
	viewLoading = $state(false);
	/** The server refused or failed to apply the view. */
	viewError = $state('');

	// Internal, deliberately non-reactive caches: the `version` signal drives
	// re-renders, and a SvelteMap here would make page loads re-enter the effect
	// that requests them.
	// eslint-disable-next-line svelte/prefer-svelte-reactivity
	private pages = new Map<number, Page>();
	// eslint-disable-next-line svelte/prefer-svelte-reactivity
	private inflight = new Map<number, Promise<void>>();
	private baseUrl = '';
	private activePage = 0;
	private controller: AbortController | undefined;
	// The view the pages in memory were read with, as the API takes it; a read
	// that finishes after the view changed is dropped.
	private viewKey = '';
	private generation = 0;

	/** Changes whenever other rows replace the ones on screen (a new view or result). */
	get epoch(): number {
		return this.generation;
	}

	reset(): void {
		this.cancel();
		this.columns = [];
		this.rowCount = 0;
		this.version = 0;
		this.bytes = 0;
		this.totalBytes = 0;
		this.done = false;
		this.loading = false;
		this.error = '';
		this.refusal = '';
		this.pageError = '';
		this.view = emptyView();
		this.totalRows = 0;
		this.viewLoading = false;
		this.viewError = '';
		this.viewKey = '';
		this.generation++;
		this.pages.clear();
		this.inflight.clear();
		this.baseUrl = '';
	}

	cancel(): void {
		this.controller?.abort();
		this.controller = undefined;
	}

	/**
	 * Starts a paged read. `totalRows` is the statement's row count; the first
	 * page is fetched immediately and later pages load as the viewer scrolls.
	 */
	async load(baseUrl: string, totalRows = 0): Promise<void> {
		this.reset();
		this.baseUrl = baseUrl;
		this.rowCount = totalRows;
		this.totalRows = totalRows;
		this.controller = new AbortController();
		this.loading = true;
		try {
			await this.ensurePage(0, true);
			this.done = true;
		} catch (error) {
			if (!isAbort(error)) this.error = apiErrorMessage(error);
		} finally {
			this.loading = false;
		}
	}

	/**
	 * Changes how the grid looks at the result. A sort, a filter or a search is
	 * asked of the server, which reads the whole stored result for it; hiding and
	 * pinning columns only changes the layout, unless a search is active, which
	 * covers the columns shown.
	 */
	setView(next: ResultView): void {
		this.view = next;
		const key = serializeView(next, this.columns);
		if (key === this.viewKey) return;
		this.viewKey = key;
		void this.reloadView();
	}

	/** Back to the stored result as it is, keeping the layout of the columns. */
	clearView(): void {
		this.setView({ ...this.view, sort: [], filters: [], search: '' });
	}

	/** The view as the API takes it: what an export of the current rows asks for. */
	get viewParam(): string {
		return this.viewKey;
	}

	/** Whether the rows on screen differ from the stored result. */
	get viewActive(): boolean {
		return isViewActive(this.view);
	}

	private async reloadView(): Promise<void> {
		if (!this.baseUrl) return;
		this.controller?.abort();
		this.controller = new AbortController();
		const generation = ++this.generation;
		this.pages.clear();
		this.inflight.clear();
		this.version++;
		this.viewError = '';
		this.pageError = '';
		this.viewLoading = true;
		if (this.viewKey === '') this.rowCount = this.totalRows;
		try {
			await this.ensurePage(0);
		} catch (error) {
			if (!isAbort(error) && generation === this.generation) {
				this.viewError = apiErrorMessage(error);
				this.pageError = '';
				this.rowCount = 0;
			}
		} finally {
			if (generation === this.generation) this.viewLoading = false;
		}
	}

	/** Loads a page unless it is already loaded; concurrent calls share one request. */
	ensurePage(page: number, isFirst = false): Promise<void> {
		this.activePage = page;
		if (this.pages.has(page)) {
			this.evict();
			return Promise.resolve();
		}
		const running = this.inflight.get(page);
		if (running) return running;
		const generation = this.generation;
		const pending = this.fetchPage(page, isFirst)
			.then(() => {
				if (generation !== this.generation) return;
				this.pageError = '';
			})
			.catch((err) => {
				if (!isAbort(err) && generation === this.generation) {
					if (err instanceof ResultsHttpError && WITHHELD.has(err.status)) this.withhold(err);
					else this.pageError = apiErrorMessage(err);
				}
				// Re-throw so the initial load can surface it; callers that only
				// want the retry banner pass `.catch(() => {})`.
				throw err;
			})
			.finally(() => {
				if (generation !== this.generation) return;
				this.inflight.delete(page);
				this.evict();
			});
		this.inflight.set(page, pending);
		return pending;
	}

	/**
	 * Takes every row off the screen once the server stops serving them, so none
	 * that were already read stays visible. Also for a read made outside the
	 * store, such as an export.
	 */
	withhold(error: ResultsHttpError): void {
		this.cancel();
		this.generation++;
		this.pages.clear();
		this.inflight.clear();
		this.columns = [];
		this.rowCount = 0;
		this.totalRows = 0;
		this.bytes = 0;
		this.totalBytes = 0;
		this.done = false;
		this.loading = false;
		this.viewLoading = false;
		this.viewError = '';
		this.pageError = '';
		this.error = apiErrorMessage({ code: error.apiCode, message: error.message });
		this.refusal = resultsRefusal(error.status, error.apiCode);
		this.version++;
	}

	/** Keeps only the pages closest to the viewport, so scrolling cannot grow memory. */
	private evict(): void {
		if (this.pages.size <= MAX_CACHED_PAGES) return;
		const active = this.activePage;
		const keys = [...this.pages.keys()].sort((a, b) => Math.abs(a - active) - Math.abs(b - active));
		for (const key of keys.slice(MAX_CACHED_PAGES)) this.pages.delete(key);
		// The evicted rows must re-render as blanks, not stale values.
		this.version++;
	}

	private async fetchPage(page: number, isFirst: boolean): Promise<void> {
		const offset = page * RESULT_PAGE_SIZE;
		const sep = this.baseUrl.includes('?') ? '&' : '?';
		const view = this.viewKey ? `&view=${encodeURIComponent(this.viewKey)}` : '';
		const url = `${this.baseUrl}${sep}offset=${offset}&limit=${RESULT_PAGE_SIZE}${view}`;
		const generation = this.generation;
		const unfiltered = this.viewKey === '';
		const response = await apiFetch(url, { signal: this.controller?.signal });
		if (generation !== this.generation) return;
		if (!response.ok) throw await responseError(response);
		if (!response.body) throw new Error('The result stream is empty');

		const total = response.headers.get('X-Total-Rows');
		if (total !== null) {
			this.rowCount = Number(total);
			// Only the unfiltered answer says how many rows are stored.
			if (unfiltered) this.totalRows = Number(total);
		}

		const body = isFirst
			? countBytes(response.body, (bytes) => {
					this.bytes = bytes;
				})
			: response.body;
		if (isFirst) this.totalBytes = Number(response.headers.get('Content-Length') ?? 0);

		// The Arrow IPC decoder is heavy and only needed once a result is
		// fetched; import the reader submodule lazily (#237).
		const { RecordBatchReader } = await import('apache-arrow/ipc/reader');
		const reader = await RecordBatchReader.from(body);
		const batches: RecordBatch[] = [];
		const offsets = [0];
		for await (const batch of reader) {
			if (generation !== this.generation) return;
			if (batch.numRows === 0) continue;
			if (this.columns.length === 0) {
				this.columns = batch.schema.fields.map(columnMeta);
			}
			offsets.push(offsets[offsets.length - 1] + batch.numRows);
			batches.push(batch);
		}
		if (generation !== this.generation) return;
		this.pages.set(page, { batches, offsets });
		// Without a total header, the best we know is what we have seen so far.
		if (total === null) {
			this.rowCount = Math.max(this.rowCount, offset + offsets[offsets.length - 1]);
		}
		this.version++;
	}

	/** The cell at a global row and column index, or UNLOADED when its page is absent. */
	cell(row: number, column: number): unknown {
		// Reading the version makes rendered cells re-evaluate when a page lands.
		void this.version;
		const page = Math.floor(row / RESULT_PAGE_SIZE);
		const local = row - page * RESULT_PAGE_SIZE;
		const data = this.pages.get(page);
		if (!data) return UNLOADED;
		if (data.batches.length === 0) return null;
		const { batches, offsets } = data;
		let low = 0;
		let high = batches.length - 1;
		while (low < high) {
			const mid = (low + high + 1) >> 1;
			if (offsets[mid] <= local) low = mid;
			else high = mid - 1;
		}
		const batch = batches[low];
		const vector = batch.getChildAt(column);
		if (!vector) return null;
		return vector.get(local - offsets[low]);
	}
}
