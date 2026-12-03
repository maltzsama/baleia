import { afterEach, describe, expect, it, vi } from 'vitest';
import { tableFromArrays, tableToIPC } from 'apache-arrow';
import { ResultsStore, RESULT_PAGE_SIZE } from './store.svelte';
import { UNLOADED } from './format';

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
			expect(store.gone).toBe(true);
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
		expect(store.gone).toBe(false);
	});

	it('marks a later page that is gone, and clears it once a page loads', async () => {
		const pageBytes = ipc({ id: [1, 2, 3] });
		let answer: 'ok' | 'gone' | 'broken' = 'ok';
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => {
				if (answer === 'gone')
					return new Response(JSON.stringify({ code: 'not_found', message: 'gone' }), {
						status: 404
					});
				if (answer === 'broken')
					return new Response(JSON.stringify({ code: 'internal', message: 'boom' }), {
						status: 500
					});
				return new Response(pageBytes, { status: 200, headers: { 'X-Total-Rows': '1000000' } });
			})
		);
		const store = new ResultsStore();
		await store.load('/x', 0);
		expect(store.pageGone).toBe(false);

		answer = 'gone';
		await store.ensurePage(1).catch(() => {});
		expect(store.pageError).not.toBe('');
		expect(store.pageGone).toBe(true);
		expect(store.gone).toBe(false);

		answer = 'broken';
		await store.ensurePage(1).catch(() => {});
		expect(store.pageGone).toBe(false);
		expect(store.pageError).not.toBe('');

		answer = 'ok';
		await store.ensurePage(1);
		expect(store.pageError).toBe('');
		expect(store.pageGone).toBe(false);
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
