import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { http as mswHttp, HttpResponse } from 'msw';
import { tableFromArrays, tableToIPC } from 'apache-arrow';
import { beforeEach, describe, expect, it } from 'vitest';
import { savedQueries } from '#lib/stores/savedQueries.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import {
	makeCatalogBinding,
	makeSearchResult,
	makeSpace,
	makeTableDetail,
	makeWorkspace
} from '../../test/factories';
import MetricBuilder from './MetricBuilder.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const VIEW_ONLY = '00000000-0000-0000-0000-0000000000f1';
const EDITABLE = '00000000-0000-0000-0000-0000000000f2';

function useSpaces(spaces: ReturnType<typeof makeSpace>[]) {
	server.use(
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
		http.get('/workspaces/{id}/spaces', ({ response }) => response(200).json(spaces)),
		http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
		http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
	);
}

const viewOnly = makeSpace({
	id: VIEW_ONLY,
	name: 'Finance',
	my_role: 'viewer',
	allowed_actions: ['view']
});
const editable = makeSpace({
	id: EDITABLE,
	name: 'Analytics',
	my_role: 'editor',
	allowed_actions: ['view', 'edit_content']
});

// #461: a new metric never defaults to a space the user cannot edit.
describe('MetricBuilder space', () => {
	beforeEach(() => workspaceStore.select(makeWorkspace({ id: WS })));

	it.each([
		['view-only first', [viewOnly, editable]],
		['editable first', [editable, viewOnly]]
	])('defaults to the first editable space (%s)', async (_, spaces) => {
		useSpaces(spaces);
		render(MetricBuilder, {});

		const select = (await screen.findByLabelText('Space')) as HTMLSelectElement;
		await waitFor(() => expect(select.value).toBe(EDITABLE));
		const options = [...select.options].map((option) => option.value);
		expect(options).not.toContain(VIEW_ONLY);
	});

	it('leaves the space empty when none is editable', async () => {
		useSpaces([viewOnly]);
		render(MetricBuilder, {});

		const select = (await screen.findByLabelText('Space')) as HTMLSelectElement;
		await waitFor(() => expect(savedQueries.spaces.map((space) => space.id)).toEqual([VIEW_ONLY]));
		expect(select.value).toBe('');
		expect([...select.options].map((option) => option.value)).not.toContain(VIEW_ONLY);
	});
});

// #462: "Valid on this engine." only stands for the definition it checked.
describe('MetricBuilder validation', () => {
	let renders = 0;

	beforeEach(() => {
		renders = 0;
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/spaces', ({ response }) => response(200).json([makeSpace()])),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/metadata/search', ({ response }) =>
				response(200).json([makeSearchResult()])
			),
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail())
			),
			http.post('/workspaces/{id}/semantic/metrics/render', ({ response }) => {
				renders++;
				return response(200).json({ sql: 'SELECT count(*) FROM orders' });
			}),
			http.get('/catalogs/{id}/bindings', ({ response }) =>
				response(200).json([makeCatalogBinding()])
			),
			http.post('/workspaces/{id}/semantic/metrics/validate', ({ response }) =>
				response(200).json({ ok: true })
			)
		);
	});

	it('drops the result when the definition changes and keeps it for the label', async () => {
		render(MetricBuilder, {});
		await fireEvent.input(await screen.findByLabelText('Search a table'), {
			target: { value: 'orders' }
		});
		await fireEvent.click(await screen.findByRole('button', { name: 'sales.orders' }));
		await waitFor(() =>
			expect((screen.getByRole('button', { name: 'Validate' }) as HTMLButtonElement).disabled).toBe(
				false
			)
		);

		// The default binding arrives with the table; validate on it.
		await screen.findByLabelText('Validation binding');
		await fireEvent.click(screen.getByRole('button', { name: 'Validate' }));
		expect(await screen.findByText('Valid on this engine.')).toBeTruthy();

		// The label is not part of the definition.
		await fireEvent.input(screen.getByLabelText('Label'), { target: { value: 'Orders' } });
		expect(screen.getByText('Valid on this engine.')).toBeTruthy();

		const before = renders;
		await fireEvent.click(screen.getByLabelText('Custom SQL expression'));
		await waitFor(() => expect(screen.queryByText('Valid on this engine.')).toBeNull());
		// Let the debounced preview of the new definition settle.
		await waitFor(() => expect(renders).toBeGreaterThan(before));
	});
});

// #1250: searching for a table or reading it can fail, and the search can be repeated.
describe('MetricBuilder table failures', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		useSpaces([editable]);
		server.use(
			http.get('/catalogs/{id}/bindings', ({ response }) =>
				response(200).json([makeCatalogBinding()])
			)
		);
	});

	it('says why a rejected search failed, and searches again', async () => {
		let failing = true;
		server.use(
			http.get('/workspaces/{id}/metadata/search', ({ response }) =>
				failing ? (HttpResponse.error() as never) : response(200).json([makeSearchResult()])
			)
		);
		render(MetricBuilder, {});
		const field = await screen.findByLabelText('Search a table');

		await fireEvent.input(field, { target: { value: 'orders' } });
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByText('Searching…')).toBeNull();

		failing = false;
		await fireEvent.input(field, { target: { value: 'orders ' } });
		expect(await screen.findByRole('button', { name: 'sales.orders' })).toBeTruthy();
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('says why a table could not be read, and keeps the results to pick again', async () => {
		let failing = true;
		server.use(
			http.get('/workspaces/{id}/metadata/search', ({ response }) =>
				response(200).json([makeSearchResult()])
			),
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				failing
					? (HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never)
					: response(200).json(makeTableDetail())
			)
		);
		render(MetricBuilder, {});
		await fireEvent.input(await screen.findByLabelText('Search a table'), {
			target: { value: 'orders' }
		});
		await fireEvent.click(await screen.findByRole('button', { name: 'sales.orders' }));

		expect(await screen.findByRole('alert')).toBeTruthy();

		failing = false;
		await fireEvent.click(screen.getByRole('button', { name: 'sales.orders' }));
		await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
		await screen.findByLabelText('Validation binding');
	});
	it('ignores a slow search that fails after a newer one answered', async () => {
		let release!: () => void;
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/workspaces/{id}/metadata/search', async ({ request, response }) => {
				if (new URL(request.url).searchParams.get('q') === 'ord') {
					await gate;
					return HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never;
				}
				return response(200).json([makeSearchResult()]);
			})
		);
		render(MetricBuilder, {});
		const field = await screen.findByLabelText('Search a table');

		await fireEvent.input(field, { target: { value: 'ord' } });
		await fireEvent.input(field, { target: { value: 'orders' } });
		expect(await screen.findByRole('button', { name: 'sales.orders' })).toBeTruthy();

		release();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(screen.getByRole('button', { name: 'sales.orders' })).toBeTruthy();
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('keeps the results when the bindings of the chosen table cannot be read', async () => {
		let failing = true;
		server.use(
			http.get('/workspaces/{id}/metadata/search', ({ response }) =>
				response(200).json([makeSearchResult()])
			),
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail())
			),
			http.get('/catalogs/{id}/bindings', ({ response }) =>
				failing
					? (HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never)
					: response(200).json([makeCatalogBinding()])
			)
		);
		render(MetricBuilder, {});
		await fireEvent.input(await screen.findByLabelText('Search a table'), {
			target: { value: 'orders' }
		});
		await fireEvent.click(await screen.findByRole('button', { name: 'sales.orders' }));

		expect(await screen.findByRole('alert')).toBeTruthy();
		// The same result can be chosen again without searching.
		failing = false;
		await fireEvent.click(screen.getByRole('button', { name: 'sales.orders' }));
		await screen.findByLabelText('Validation binding');
	});
});

// #1270: the builder previews the metric as it is on screen, only when asked.
describe('MetricBuilder preview', () => {
	const EXEC = '00000000-0000-0000-0000-0000000000e9';
	let previewRenders: { limit?: number | null; binding_id?: string | null }[] = [];
	let runs: { sql: string; target?: { binding_id?: string } }[] = [];

	beforeEach(() => {
		previewRenders = [];
		runs = [];
		workspaceStore.select(makeWorkspace({ id: WS }));
		const ipc = tableToIPC(tableFromArrays({ metric: [7] }), 'stream');
		const body = new Uint8Array(ipc.byteLength);
		body.set(ipc);
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/spaces', ({ response }) => response(200).json([makeSpace()])),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/metadata/search', ({ response }) =>
				response(200).json([makeSearchResult()])
			),
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json(makeTableDetail())
			),
			http.post('/workspaces/{id}/semantic/metrics/render', async ({ request, response }) => {
				const sent = (await request.clone().json()) as { limit?: number | null };
				if (sent.limit) previewRenders.push(sent as never);
				return response(200).json({ sql: sent.limit ? 'SELECT 7 LIMITED' : 'SELECT 7' });
			}),
			http.get('/catalogs/{id}/bindings', ({ response }) =>
				response(200).json([makeCatalogBinding()])
			),
			http.post('/workspaces/{id}/executions', async ({ request, response }) => {
				runs.push((await request.clone().json()) as never);
				return response(202).json({
					id: EXEC,
					workspace_id: WS,
					status: 'finished',
					sql: 'SELECT 7',
					read_only: true
				} as never);
			}),
			http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
				response(200).json({
					id: EXEC,
					workspace_id: WS,
					status: 'finished',
					sql: 'SELECT 7',
					read_only: true
				} as never)
			),
			http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
				response(200).json([
					{
						id: '00000000-0000-0000-0000-0000000000f1',
						execution_id: EXEC,
						position: 1,
						sql: 'SELECT 7',
						status: 'finished',
						result_sets: [{ result_index: 0, rows: 1, bytes: 10, truncated: false }]
					} as never
				])
			),
			mswHttp.get(
				'/api/v1/workspaces/:id/executions/:executionId/statements/:position/results',
				() =>
					new HttpResponse(body.buffer as ArrayBuffer, {
						status: 200,
						headers: { 'Content-Type': 'application/vnd.apache.arrow.stream' }
					})
			)
		);
	});

	it('runs the capped query on the chosen engine only on click, and flags edits as out of date', async () => {
		render(MetricBuilder, {});
		await fireEvent.input(await screen.findByLabelText('Search a table'), {
			target: { value: 'orders' }
		});
		await fireEvent.click(await screen.findByRole('button', { name: 'sales.orders' }));
		await screen.findByLabelText('Validation binding');

		expect(runs).toEqual([]);
		await fireEvent.click(screen.getByRole('button', { name: 'Run preview' }));
		expect((await screen.findByTestId('preview-value')).textContent?.trim()).toBe('7');
		expect(previewRenders).toHaveLength(1);
		expect(previewRenders[0].limit).toBe(100);
		expect(runs).toHaveLength(1);
		expect(runs[0].sql).toBe('SELECT 7 LIMITED');
		expect(runs[0].target?.binding_id).toBe(previewRenders[0].binding_id);

		await fireEvent.change(screen.getByLabelText('Aggregation'), { target: { value: 'count' } });
		expect(await screen.findByText('Out of date')).toBeTruthy();
		expect(screen.getByTestId('preview-value').textContent?.trim()).toBe('7');
		await new Promise((resolve) => setTimeout(resolve, 600));
		expect(runs).toHaveLength(1);
		expect(previewRenders).toHaveLength(1);
	});
});
