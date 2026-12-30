import { afterEach, describe, expect, it, vi } from 'vitest';
import { tableFromArrays, tableToIPC } from 'apache-arrow';
import { ResultsStore, RESULT_PAGE_SIZE } from './store.svelte';
import { UNLOADED } from './format';
import { emptyView, type ResultView } from './view';

function ipc(values: Record<string, unknown[]>): ArrayBuffer {
	const bytes = tableToIPC(tableFromArrays(values), 'stream');
	const buffer = new ArrayBuffer(bytes.byteLength);
	new Uint8Array(buffer).set(bytes);
	return buffer;
}

describe('ResultsStore', () => {
	afterEach(() => vi.unstubAllGlobals());

	it('decodes batches and reads cells columnar', async () => {
		const bytes = ipc({ id: [1, 2, 3], note: ['a', 'b', 'c'] });
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => new Response(bytes, { status: 200 }))
		);

		const store = new ResultsStore();
		await store.load('/workspaces/ws/executions/e/statements/1/results');

		expect(store.columns.map((column) => column.name)).toEqual(['id', 'note']);
		expect(store.rowCount).toBe(3);
		expect(store.cell(1, 1)).toBe('b');
		expect(store.done).toBe(true);
		expect(store.error).toBe('');
	});

	it('reports bytes before the stream ends', async () => {
		const bytes = new Uint8Array(ipc({ id: [1, 2, 3] }));
		let push!: (chunk: Uint8Array) => void;
		let close!: () => void;
		const stream = new ReadableStream<Uint8Array>({
			start(controller) {
				push = (chunk) => controller.enqueue(chunk);
				close = () => controller.close();
			}
		});
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => new Response(stream, { status: 200 }))
		);

		const store = new ResultsStore();
		const loading = store.load('/workspaces/ws/executions/e/statements/1/results');
		push(bytes.slice(0, 10));
		await new Promise((resolve) => setTimeout(resolve, 0));

		expect(store.bytes).toBe(10);
		expect(store.done).toBe(false);

		push(bytes.slice(10));
		close();
		await loading;

		expect(store.done).toBe(true);
		expect(store.rowCount).toBe(3);
	});

	it('surfaces the API error instead of swallowing it', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn(
				async () =>
					new Response(
						JSON.stringify({ code: 'conflict', message: 'statement has no result yet' }),
						{
							status: 409
						}
					)
			)
		);

		const store = new ResultsStore();
		await store.load('/workspaces/ws/executions/e/statements/1/results');

		expect(store.error).toBe('statement has no result yet');
		expect(store.done).toBe(false);
	});

	// #1205: a result that was removed cannot come back, so no retry is offered.
	it.each([404, 410])(
		'marks results that are gone on HTTP %i, on the first page',
		async (status) => {
			vi.stubGlobal(
				'fetch',
				vi.fn(
					async () => new Response(JSON.stringify({ code: 'not_found', message: 'x' }), { status })
				)
			);
			const store = new ResultsStore();
			await store.load('/x', 0);
			expect(store.refusal).toBe('not_found');
		}
	);

	it('does not mark results as gone for a failure a retry can fix', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn(
				async () =>
					new Response(JSON.stringify({ code: 'internal', message: 'x' }), { status: 500 })
			)
		);
		const store = new ResultsStore();
		await store.load('/x', 0);
		expect(store.error).not.toBe('');
		expect(store.refusal).toBe('');
	});

	it.each([
		[403, 'results_policy_changed', 'results_policy_changed'],
		[403, 'results_runner_only', 'results_runner_only'],
		[404, 'not_found', 'not_found'],
		[410, 'not_found', 'not_found'],
		// Not a refusal with its own words, and still not a reason to keep the rows.
		[403, 'forbidden', '']
	])(
		'drops the rows already read when a later page answers %i %s',
		async (status, code, refusal) => {
			const pageBytes = ipc({ id: [1, 2, 3] });
			let refuse = false;
			vi.stubGlobal(
				'fetch',
				vi.fn(async () =>
					refuse
						? new Response(JSON.stringify({ code, message: 'no' }), { status })
						: new Response(pageBytes, { status: 200, headers: { 'X-Total-Rows': '1000000' } })
				)
			);
			const store = new ResultsStore();
			await store.load('/x', 0);
			expect(store.cell(0, 0)).toBe(1);

			refuse = true;
			await store.ensurePage(1).catch(() => {});

			expect(store.refusal).toBe(refusal);
			expect(store.error).not.toBe('');
			expect(store.cell(0, 0)).toBe(UNLOADED);
			expect(store.columns).toEqual([]);
			expect(store.rowCount).toBe(0);
			expect(store.pageError).toBe('');
		}
	);

	it('keeps the rows when a later page fails for a reason that may pass', async () => {
		const pageBytes = ipc({ id: [1, 2, 3] });
		let fail = false;
		vi.stubGlobal(
			'fetch',
			vi.fn(async () =>
				fail
					? new Response(JSON.stringify({ code: 'internal', message: 'boom' }), { status: 500 })
					: new Response(pageBytes, { status: 200, headers: { 'X-Total-Rows': '1000000' } })
			)
		);
		const store = new ResultsStore();
		await store.load('/x', 0);

		fail = true;
		await store.ensurePage(1).catch(() => {});
		expect(store.pageError).not.toBe('');
		expect(store.refusal).toBe('');
		expect(store.cell(0, 0)).toBe(1);

		fail = false;
		await store.ensurePage(1);
		expect(store.pageError).toBe('');
	});

	it('fetches pages on demand with offset and limit', async () => {
		const calls: string[] = [];
		const pageBytes = ipc({ id: [1, 2, 3] });
		vi.stubGlobal(
			'fetch',
			vi.fn(async (url: string) => {
				calls.push(String(url));
				return new Response(pageBytes, {
					status: 200,
					headers: { 'X-Total-Rows': '1000000' }
				});
			})
		);

		const store = new ResultsStore();
		await store.load('/workspaces/ws/executions/e/statements/1/results', 0);

		expect(calls[0]).toContain('offset=0');
		expect(calls[0]).toContain(`limit=${RESULT_PAGE_SIZE}`);
		expect(store.rowCount).toBe(1000000);
		expect(store.cell(1, 0)).toBe(2);

		await store.ensurePage(1);
		expect(calls[1]).toContain(`offset=${RESULT_PAGE_SIZE}`);
		expect(store.cell(RESULT_PAGE_SIZE + 1, 0)).toBe(2);
		// A page that has not been fetched reads as UNLOADED, not a wrong value.
		expect(store.cell(3 * RESULT_PAGE_SIZE, 0)).toBe(UNLOADED);
	});

	describe('view', () => {
		const url = '/workspaces/ws/executions/e/statements/1/results';
		const view = (patch: Partial<ResultView>): ResultView => ({ ...emptyView(), ...patch });

		it('asks the server for the sorted, filtered rows of the whole result', async () => {
			const calls: string[] = [];
			vi.stubGlobal(
				'fetch',
				vi.fn(async (input: string) => {
					calls.push(String(input));
					return String(input).includes('view=')
						? new Response(ipc({ id: [9, 8] }), { status: 200, headers: { 'X-Total-Rows': '2' } })
						: new Response(ipc({ id: [1, 2, 3] }), {
								status: 200,
								headers: { 'X-Total-Rows': '120000' }
							});
				})
			);
			const store = new ResultsStore();
			await store.load(url, 120000);
			expect(store.rowCount).toBe(120000);

			store.setView(
				view({
					sort: [{ column: 'id', desc: true }],
					filters: [{ id: 1, column: 'id', op: 'gt', value: '7' }]
				})
			);
			await vi.waitFor(() => expect(store.rowCount).toBe(2));

			const asked = new URL(calls[1], 'http://x');
			expect(JSON.parse(asked.searchParams.get('view') ?? '')).toEqual({
				sort: [{ column: 'id', desc: true }],
				filters: [{ column: 'id', op: 'gt', value: '7' }]
			});
			expect(asked.searchParams.get('offset')).toBe('0');
			expect(store.cell(0, 0)).toBe(9);
			expect(store.totalRows).toBe(120000);
			expect(store.viewActive).toBe(true);
			expect(store.viewLoading).toBe(false);

			store.clearView();
			await vi.waitFor(() => expect(store.cell(0, 0)).toBe(1));
			expect(store.rowCount).toBe(120000);
			expect(calls[2]).not.toContain('view=');
			expect(store.viewActive).toBe(false);
		});

		it('learns the stored row count from an unfiltered answer, never a filtered one', async () => {
			vi.stubGlobal(
				'fetch',
				vi.fn(async (input: string) =>
					String(input).includes('view=')
						? new Response(ipc({ id: [1, 2] }), { status: 200, headers: { 'X-Total-Rows': '2' } })
						: new Response(ipc({ id: [1] }), { status: 200, headers: { 'X-Total-Rows': '120000' } })
				)
			);
			const store = new ResultsStore();
			await store.load(url, 0);
			expect(store.totalRows).toBe(120000);
			store.setView(view({ search: 'x' }));
			await vi.waitFor(() => expect(store.rowCount).toBe(2));
			expect(store.totalRows).toBe(120000);
		});

		it('only reads again when the rows change, not for the layout', async () => {
			const fetchMock = vi.fn<(input: string) => Promise<Response>>(
				async () => new Response(ipc({ id: [1], note: ['a'] }), { status: 200 })
			);
			vi.stubGlobal('fetch', fetchMock);
			const store = new ResultsStore();
			await store.load(url, 1);

			store.setView(view({ hidden: ['note'], pinned: ['id'] }));
			expect(fetchMock).toHaveBeenCalledTimes(1);

			// A search covers the columns shown, so hiding one changes what it asks.
			store.setView(view({ search: 'a', hidden: [], pinned: [] }));
			await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
			store.setView(view({ search: 'a', hidden: ['note'] }));
			await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3));
			expect(
				JSON.parse(
					new URL(String(fetchMock.mock.calls[2][0]), 'http://x').searchParams.get('view') ?? ''
				)
			).toEqual({ search: { query: 'a', columns: ['id'] } });
		});

		it('drops the answer of a view that was replaced', async () => {
			const release: Array<() => void> = [];
			vi.stubGlobal(
				'fetch',
				vi.fn(async (input: string) => {
					const text = String(input);
					if (!text.includes('view=')) {
						return new Response(ipc({ id: [1] }), {
							status: 200,
							headers: { 'X-Total-Rows': '5' }
						});
					}
					const first = text.includes('first');
					await new Promise<void>((resolve) => release.push(resolve));
					return new Response(ipc({ id: [first ? 111 : 222] }), {
						status: 200,
						headers: { 'X-Total-Rows': first ? '50' : '7' }
					});
				})
			);
			const store = new ResultsStore();
			await store.load(url, 5);

			store.setView(view({ search: 'first' }));
			await vi.waitFor(() => expect(release).toHaveLength(1));
			store.setView(view({ search: 'second' }));
			await vi.waitFor(() => expect(release).toHaveLength(2));
			// The slower, older answer lands last and must not win.
			release[1]();
			await vi.waitFor(() => expect(store.rowCount).toBe(7));
			release[0]();
			await new Promise((resolve) => setTimeout(resolve, 10));
			expect(store.rowCount).toBe(7);
			expect(store.cell(0, 0)).toBe(222);
			expect(store.viewLoading).toBe(false);
		});

		it('reports a view the server refuses, and shows no rows for it', async () => {
			vi.stubGlobal(
				'fetch',
				vi.fn(async (input: string) =>
					String(input).includes('view=')
						? new Response(
								JSON.stringify({ code: 'validation_error', message: 'unknown column "nope"' }),
								{ status: 422 }
							)
						: new Response(ipc({ id: [1] }), { status: 200, headers: { 'X-Total-Rows': '5' } })
				)
			);
			const store = new ResultsStore();
			await store.load(url, 5);
			store.setView(view({ sort: [{ column: 'nope', desc: false }] }));
			await vi.waitFor(() => expect(store.viewError).toBe('unknown column "nope"'));
			expect(store.rowCount).toBe(0);
			expect(store.pageError).toBe('');
			expect(store.refusal).toBe('');

			store.clearView();
			await vi.waitFor(() => expect(store.rowCount).toBe(5));
			expect(store.viewError).toBe('');
		});
	});

	it('evicts pages far from the viewport', async () => {
		const pageBytes = ipc({ id: [1] });
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => new Response(pageBytes, { status: 200 }))
		);

		const store = new ResultsStore();
		await store.load('/x', 0);
		for (let page = 1; page <= 10; page++) await store.ensurePage(page);

		// The active page is kept; page 0 is far away and has been evicted.
		expect(store.cell(10 * RESULT_PAGE_SIZE, 0)).toBe(1);
		expect(store.cell(0, 0)).toBe(UNLOADED);
	});
});
