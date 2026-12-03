import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http as mswHttp, HttpResponse } from 'msw';
import { tableFromArrays, tableToIPC } from 'apache-arrow';
import { workspaceStore } from '$lib/stores/workspace.svelte';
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
});
