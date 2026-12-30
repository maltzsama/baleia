import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http as mswHttp, HttpResponse } from 'msw';
import { tableFromArrays, tableToIPC } from 'apache-arrow';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import { makeWorkspace } from '../../test/factories';
import ResultsPanel from './ResultsPanel.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const EXEC = '00000000-0000-0000-0000-0000000000e1';

type ResultSet = { result_index: number; rows: number; bytes: number; truncated: boolean };

function statement(resultSets: ResultSet[]) {
	return {
		id: '00000000-0000-0000-0000-0000000000f1',
		execution_id: EXEC,
		position: 1,
		sql: 'SELECT 1',
		status: 'finished' as const,
		result_sets: resultSets
	};
}

function mockResult(rows: Record<string, unknown[]>) {
	const ipc = tableToIPC(tableFromArrays(rows), 'stream');
	const body = new Uint8Array(ipc.byteLength);
	body.set(ipc);
	server.use(
		mswHttp.get(
			'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
			() =>
				new HttpResponse(body.buffer as ArrayBuffer, {
					status: 200,
					headers: { 'Content-Type': 'application/vnd.apache.arrow.stream' }
				})
		)
	);
}

describe('ResultsPanel', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		// Downloading in jsdom: object URLs and anchor navigation are stubs.
		Object.defineProperty(URL, 'createObjectURL', {
			value: vi.fn(() => 'blob:test'),
			configurable: true
		});
		Object.defineProperty(URL, 'revokeObjectURL', { value: vi.fn(), configurable: true });
		vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
	});

	it('streams the rows of the active statement', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					statement([{ result_index: 0, rows: 2, bytes: 100, truncated: false }])
				])
			)
		);
		mockResult({ id: [1, 2], note: ['a', 'b'] });

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		expect(await screen.findByText('id')).toBeTruthy();
		expect(await screen.findByText('note')).toBeTruthy();
		expect(await screen.findByText('a')).toBeTruthy();
		// A lone statement has no tab strip: the run panel already names it (#393).
		expect(screen.queryByRole('tab')).toBeNull();
	});

	it('shows one tab per statement for a script, without status badges', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					statement([{ result_index: 0, rows: 2, bytes: 100, truncated: false }]),
					{
						...statement([{ result_index: 0, rows: 2, bytes: 100, truncated: false }]),
						id: '00000000-0000-0000-0000-0000000000f2',
						position: 2,
						sql: 'SELECT 2'
					}
				])
			)
		);
		mockResult({ id: [1, 2], note: ['a', 'b'] });

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		const tabs = await screen.findAllByRole('tab');
		expect(tabs.map((tab) => tab.textContent?.trim())).toEqual(['Statement 1', 'Statement 2']);
		expect(screen.queryByText('Finished')).toBeNull();
	});

	it('warns when the result was truncated', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([statement([{ result_index: 0, rows: 2, bytes: 100, truncated: true }])])
			)
		);
		mockResult({ id: [1, 2] });

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		expect(await screen.findByText(/Showing the first 2 rows/)).toBeTruthy();
	});

	it('shows an empty state when the statement produced no result set', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([statement([])])
			)
		);

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		expect(await screen.findByText('No rows')).toBeTruthy();
	});

	it('shows an error state when the statements read fails', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(404).json({ code: 'not_found', message: 'execution not found' })
			)
		);

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		expect(await screen.findByText('Could not load the results')).toBeTruthy();
		// The UI translates the closed code instead of showing the raw body (#67).
		expect(await screen.findByText('The resource was not found.')).toBeTruthy();
	});

	// #1205: results that are no longer stored cannot come back by trying again.
	it.each([404, 410])('says the results are no longer stored on HTTP %i', async (status) => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					statement([{ result_index: 0, rows: 2, bytes: 100, truncated: false }])
				])
			),
			mswHttp.get(
				'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
				() => HttpResponse.json({ code: 'not_found', message: 'gone' }, { status })
			)
		);

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		expect(await screen.findByText('These results are no longer stored')).toBeTruthy();
		expect(screen.getByText('Run the query again to get them.')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
	});

	it('still offers a retry when the results failed for another reason', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					statement([{ result_index: 0, rows: 2, bytes: 100, truncated: false }])
				])
			),
			mswHttp.get(
				'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
				() => HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
			)
		);

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		expect(await screen.findByRole('button', { name: 'Try again' })).toBeTruthy();
		expect(screen.queryByText('These results are no longer stored')).toBeNull();
	});

	it('retries the statements read from the error state', async () => {
		let fail = true;
		// The successful read selects a statement, so the panel may request its
		// results: keep every request mocked (FD14).
		mockResult({ value: [] });
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				fail
					? response(404).json({ code: 'not_found', message: 'boom' })
					: response(200).json([statement([])])
			)
		);

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		const retry = await screen.findByRole('button', { name: 'Try again' });
		fail = false;
		await fireEvent.click(retry);

		expect(await screen.findByText('No rows')).toBeTruthy();
	});

	it('exports the active result set in the chosen format', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					statement([{ result_index: 0, rows: 1, bytes: 100, truncated: false }])
				])
			)
		);
		const ipc = tableToIPC(tableFromArrays({ id: [1] }), 'stream');
		const body = new Uint8Array(ipc.byteLength);
		body.set(ipc);
		let exportUrl = '';
		server.use(
			mswHttp.get(
				'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
				({ request }) => {
					if (request.url.includes('format=')) exportUrl = request.url;
					return new HttpResponse(body.buffer as ArrayBuffer, {
						status: 200,
						headers: { 'Content-Type': 'application/vnd.apache.arrow.stream' }
					});
				}
			)
		);

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		// Export sits in the grid toolbar once the result loads.
		await fireEvent.change(await screen.findByLabelText('Export format'), {
			target: { value: 'tsv' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Export' }));

		await waitFor(() => expect(exportUrl).toContain('format=tsv'));
		expect(exportUrl).toContain('result_index=0');
	});

	// #1203: an export says whether it is the stored result or the view on screen.
	it('exports the current view or the original result, as chosen', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					statement([{ result_index: 0, rows: 5, bytes: 100, truncated: false }])
				])
			)
		);
		const ipc = tableToIPC(tableFromArrays({ id: [1] }), 'stream');
		const body = new Uint8Array(ipc.byteLength);
		body.set(ipc);
		const exports: string[] = [];
		server.use(
			mswHttp.get(
				'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
				({ request }) => {
					if (request.url.includes('format=')) exports.push(request.url);
					return new HttpResponse(body.buffer as ArrayBuffer, {
						status: 200,
						headers: { 'Content-Type': 'application/vnd.apache.arrow.stream', 'X-Total-Rows': '1' }
					});
				}
			)
		);

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });
		await screen.findByLabelText('Export format');
		// Nothing sorted or filtered: the export is the stored result.
		expect(screen.queryByLabelText('What to export')).toBeNull();
		await fireEvent.click(await screen.findByRole('button', { name: 'Export' }));
		await waitFor(() => expect(exports).toHaveLength(1));
		expect(exports[0]).not.toContain('view=');

		const box = screen.getByRole('searchbox', { name: 'Find in the results' });
		await fireEvent.input(box, { target: { value: 'x' } });
		await fireEvent.keyDown(box, { key: 'Enter' });
		const scope = await screen.findByLabelText('What to export');
		expect((scope as HTMLSelectElement).value).toBe('view');
		await fireEvent.click(await screen.findByRole('button', { name: 'Export' }));
		await waitFor(() => expect(exports).toHaveLength(2));
		expect(JSON.parse(new URL(exports[1]).searchParams.get('view') ?? '')).toEqual({
			search: { query: 'x' }
		});

		await fireEvent.change(scope, { target: { value: 'original' } });
		await fireEvent.click(await screen.findByRole('button', { name: 'Export' }));
		await waitFor(() => expect(exports).toHaveLength(3));
		expect(exports[2]).not.toContain('view=');
	});

	// #745: only an EXPLAIN run whose result is one non-null cell is a document.
	it('renders an explain 1x1 result as a document, without a grid or export bar', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					statement([{ result_index: 0, rows: 1, bytes: 100, truncated: false }])
				])
			)
		);
		mockResult({ 'QUERY PLAN': ['SeqScan on events\n  Filter: x > 1'] });

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true, explain: true } });

		expect(await screen.findByText('QUERY PLAN')).toBeTruthy();
		const content = await waitFor(() => {
			const el = document.querySelector('.cm-content');
			expect(el).not.toBeNull();
			return el as HTMLElement;
		});
		expect(content.textContent).toContain('SeqScan on events');
		expect(screen.queryByRole('grid')).toBeNull();
		expect(screen.queryByLabelText('Export format')).toBeNull();
	});

	it('keeps the grid for an explain whose result has more than one column', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					statement([{ result_index: 0, rows: 1, bytes: 100, truncated: false }])
				])
			)
		);
		mockResult({ id: ['1'], note: ['a'] });

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true, explain: true } });

		expect(await screen.findByRole('grid')).toBeTruthy();
		expect(document.querySelector('.cm-content')).toBeNull();
	});

	it('keeps the grid for a plain 1x1 result that was not an explain', async () => {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					statement([{ result_index: 0, rows: 1, bytes: 100, truncated: false }])
				])
			)
		);
		mockResult({ answer: ['42'] });

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });

		expect(await screen.findByRole('grid')).toBeTruthy();
		expect(await screen.findByText('42')).toBeTruthy();
		expect(document.querySelector('.cm-content')).toBeNull();
	});

	describe('chart view (#1211)', () => {
		function oneStatement(rows: number, truncated = false) {
			server.use(
				http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
					response(200).json([statement([{ result_index: 0, rows, bytes: 100, truncated }])])
				)
			);
		}

		it('switches to a chart suggested from the columns without reading the result again', async () => {
			oneStatement(3);
			let reads = 0;
			const ipc = tableToIPC(
				tableFromArrays({ city: ['rio', 'sp', 'rio'], n: [2, 5, 3] }),
				'stream'
			);
			const body = new Uint8Array(ipc.byteLength);
			body.set(ipc);
			server.use(
				mswHttp.get(
					'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
					() => {
						reads++;
						return new HttpResponse(body.buffer as ArrayBuffer, {
							status: 200,
							headers: { 'Content-Type': 'application/vnd.apache.arrow.stream' }
						});
					}
				)
			);

			render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });
			await screen.findByRole('grid');
			expect(reads).toBe(1);

			await fireEvent.click(screen.getByRole('button', { name: 'Chart' }));
			const chart = await screen.findByRole('img', { name: /^n by city/ });
			expect(chart).toBeTruthy();
			// Bar of the summed values: rio = 5, sp = 5.
			expect(chart.querySelectorAll('rect[stroke]').length).toBeGreaterThanOrEqual(2);
			expect(screen.getByText(/Sum of n by city/)).toBeTruthy();
			// A text alternative for the same data.
			expect(screen.getByRole('table', { name: 'Data behind the chart' })).toBeTruthy();

			await fireEvent.change(screen.getByLabelText('Chart type'), { target: { value: 'line' } });
			await fireEvent.change(screen.getByLabelText('Aggregate'), { target: { value: 'none' } });
			await fireEvent.click(screen.getByRole('button', { name: 'Table' }));
			expect(await screen.findByRole('grid')).toBeTruthy();
			expect(reads).toBe(1);
		});

		it('explains why a result cannot be charted', async () => {
			oneStatement(2);
			mockResult({ a: ['x', 'y'], b: ['p', 'q'] });

			render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });
			await screen.findByRole('grid');
			await fireEvent.click(screen.getByRole('button', { name: 'Chart' }));

			expect(await screen.findByText('This result cannot be charted')).toBeTruthy();
			expect(screen.getByText(/no numeric column/)).toBeTruthy();
			await fireEvent.click(screen.getAllByRole('button', { name: 'Table' }).at(-1)!);
			expect(await screen.findByRole('grid')).toBeTruthy();
		});

		it('says when the result was cut at the server limit', async () => {
			oneStatement(3, true);
			mockResult({ city: ['a', 'b', 'c'], n: [1, 2, 3] });

			render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });
			await screen.findByRole('grid');
			await fireEvent.click(screen.getByRole('button', { name: 'Chart' }));

			expect(await screen.findByText(/cut at the server's limit/)).toBeTruthy();
		});

		it('does not offer a chart type the columns cannot make, and says so', async () => {
			oneStatement(2);
			mockResult({ city: ['a', 'b'], n: [1, 2] });

			render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });
			await screen.findByRole('grid');
			await fireEvent.click(screen.getByRole('button', { name: 'Chart' }));

			await screen.findByRole('img', { name: /^n by city/ });
			const types = Array.from(
				(screen.getByLabelText('Chart type') as HTMLSelectElement).options
			).map((option) => option.textContent);
			expect(types).toEqual(['Bar', 'Line', 'Area']);
			expect(screen.getByText(/Some chart types are not offered/)).toBeTruthy();
		});

		it('drops the series when an axis takes its column', async () => {
			oneStatement(3);
			mockResult({ a: [1, 2, 3], b: [3, 1, 2], c: [9, 8, 7] });

			render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });
			await screen.findByRole('grid');
			await fireEvent.click(screen.getByRole('button', { name: 'Chart' }));
			await screen.findByRole('img', { name: /^b by a/ });

			await fireEvent.change(screen.getByLabelText('Series'), { target: { value: '2' } });
			expect((screen.getByLabelText('Series') as HTMLSelectElement).value).toBe('2');
			await fireEvent.change(screen.getByLabelText('Values'), { target: { value: '2' } });
			expect(await screen.findByRole('img', { name: /^c by a/ })).toBeTruthy();
			expect((screen.getByLabelText('Series') as HTMLSelectElement).value).toBe('-1');
		});

		it('lets the user change the axes and series', async () => {
			oneStatement(3);
			mockResult({ a: [1, 2, 3], b: [3, 1, 2], c: [9, 8, 7] });

			render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });
			await screen.findByRole('grid');
			await fireEvent.click(screen.getByRole('button', { name: 'Chart' }));
			expect(await screen.findByRole('img', { name: /^b by a/ })).toBeTruthy();

			await fireEvent.change(screen.getByLabelText('Values'), { target: { value: '2' } });
			expect(await screen.findByRole('img', { name: /^c by a/ })).toBeTruthy();
		});
	});

	function oneStatement() {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([statement([{ result_index: 0, rows: 2, bytes: 100, truncated: true }])])
			)
		);
	}

	// No results handler: an unmocked request fails the test, and the spy proves
	// none was made.
	it('asks for no rows of a run the caller may not read', async () => {
		oneStatement();
		const fetched = vi.spyOn(globalThis, 'fetch');
		const onopen = vi.fn();

		render(ResultsPanel, {
			props: { executionId: EXEC, enabled: true, execution: { allowed_actions: [] }, onopen }
		});

		expect(await screen.findByText('Only who ran the query can see its rows')).toBeTruthy();
		expect(screen.getByText(/Run the query yourself/)).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Open in editor' }));
		expect(onopen).toHaveBeenCalledOnce();
		expect(screen.queryByRole('grid')).toBeNull();
		expect(screen.queryByRole('button', { name: 'Export' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Chart' })).toBeNull();
		expect(screen.queryByText(/Showing the first/)).toBeNull();
		const urls = fetched.mock.calls.map(([input]) =>
			input instanceof Request ? input.url : String(input)
		);
		expect(urls.filter((url) => url.includes('/results'))).toEqual([]);
		fetched.mockRestore();
	});

	it.each([
		['lists read_results', { allowed_actions: ['read_results'] }],
		['has no allowed_actions', {}]
	])('reads the rows when the run %s', async (_, execution) => {
		oneStatement();
		mockResult({ id: [1, 2], note: ['a', 'b'] });

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true, execution } });

		expect(await screen.findByText('a')).toBeTruthy();
	});

	// Answers every read of rows with them, until `refuse` is called.
	function refusable(code = 'results_policy_changed', status = 403) {
		const ipc = tableToIPC(tableFromArrays({ note: ['secret-a', 'secret-b'] }), 'stream');
		const body = new Uint8Array(ipc.byteLength);
		body.set(ipc);
		const state = { refused: false, requests: 0 };
		server.use(
			mswHttp.get(
				'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
				() => {
					state.requests++;
					return state.refused
						? HttpResponse.json({ code, message: 'no' }, { status })
						: new HttpResponse(body.buffer as ArrayBuffer, {
								status: 200,
								headers: { 'Content-Type': 'application/vnd.apache.arrow.stream' }
							});
				}
			)
		);
		return state;
	}

	it('says the policies changed, offers a run, and does not ask again', async () => {
		oneStatement();
		const rows = refusable();
		rows.refused = true;
		const onrunagain = vi.fn();

		render(ResultsPanel, { props: { executionId: EXEC, enabled: true, onrunagain } });

		expect(await screen.findByText('Data policies changed since this query ran')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
		expect(screen.queryByText('No rows')).toBeNull();
		await fireEvent.click(screen.getByRole('button', { name: 'Run again' }));
		expect(onrunagain).toHaveBeenCalledOnce();
		expect(rows.requests).toBe(1);
	});

	it('clears the rows on screen when an export is refused', async () => {
		oneStatement();
		const rows = refusable();
		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });
		expect(await screen.findByText('secret-a')).toBeTruthy();

		rows.refused = true;
		await fireEvent.click(screen.getByRole('button', { name: 'Export' }));

		expect(await screen.findByText('Data policies changed since this query ran')).toBeTruthy();
		expect(screen.queryByText('secret-a')).toBeNull();
		expect(screen.queryByRole('button', { name: 'Export' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Chart' })).toBeNull();
	});

	it.each([
		['results_policy_changed', 403, 'Data policies changed since this query ran'],
		['results_expired', 404, 'These results expired'],
		['not_found', 404, 'These results are no longer stored']
	])('clears the rows when sorting is answered with %s', async (code, status, title) => {
		oneStatement();
		const rows = refusable(code, status);
		render(ResultsPanel, { props: { executionId: EXEC, enabled: true } });
		expect(await screen.findByText('secret-a')).toBeTruthy();

		rows.refused = true;
		const header = screen.getByRole('columnheader', { name: /^note/ });
		await fireEvent.click(within(header).getByRole('button'));

		expect(await screen.findByText(title)).toBeTruthy();
		expect(screen.queryByText('secret-a')).toBeNull();
		expect(screen.queryByRole('grid')).toBeNull();
	});
});
