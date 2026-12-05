import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { http as mswHttp, HttpResponse } from 'msw';
import { tableFromArrays, tableToIPC } from 'apache-arrow';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import { makeWorkspace } from '../../test/factories';
import FilterValueEditor from './FilterValueEditor.svelte';
import type { FieldNode } from './explore';

const WS = '00000000-0000-0000-0000-000000000001';
const EXEC = '00000000-0000-0000-0000-0000000000e9';
const BINDING = '00000000-0000-0000-0000-0000000000b1';

function dim(type: FieldNode['type'], name = 'status'): FieldNode {
	return { name, label: 'Status', kind: 'dimension', type, grains: [], model: 'orders' };
}

type Serve = {
	values?: (string | null)[];
	failure?: { code: string; message: string };
	compiled?: (body: unknown) => void;
	cancelled?: () => void;
	/** The first this many cancel requests fail. */
	cancelFailures?: number;
	/** The run stays running until the test ends. */
	hang?: boolean;
};

function serve({
	values = ['a', 'b'],
	failure,
	compiled,
	cancelled,
	cancelFailures = 0,
	hang
}: Serve = {}) {
	let cancelAsked = 0;
	const ipc = tableToIPC(tableFromArrays({ status: values }), 'stream');
	const body = new Uint8Array(ipc.byteLength);
	body.set(ipc);
	const run = (status: string) =>
		({ id: EXEC, workspace_id: WS, status, sql: 'SELECT 1', read_only: true }) as never;
	server.use(
		http.post('/workspaces/{id}/semantic/explore/compile', async ({ request, response }) => {
			compiled?.(await request.clone().json());
			return response(200).json({ sql: 'SELECT status FROM t', notes: [] } as never);
		}),
		http.post('/workspaces/{id}/executions', ({ response }) => response(202).json(run('queued'))),
		http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
			response(200).json(run(hang ? 'running' : failure ? 'failed' : 'finished'))
		),
		http.post('/workspaces/{id}/executions/{execution_id}/cancel', () => {
			if (cancelAsked++ < cancelFailures) {
				return HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never;
			}
			cancelled?.();
			return HttpResponse.json(run('cancelled')) as never;
		}),
		http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
			response(200).json([
				{
					id: '00000000-0000-0000-0000-0000000000f1',
					execution_id: EXEC,
					position: 1,
					sql: 'SELECT 1',
					status: failure ? 'failed' : 'finished',
					error_code: failure?.code,
					error_message: failure?.message,
					result_sets: failure
						? []
						: [{ result_index: 0, rows: values.length, bytes: 10, truncated: false }]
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
}

function props(overrides: Record<string, unknown> = {}) {
	return {
		field: dim('string'),
		op: 'in',
		values: [] as unknown[],
		workspaceId: WS,
		model: 'orders',
		bindingId: BINDING,
		onchange: vi.fn(),
		...overrides
	} as never;
}

describe('FilterValueEditor (#1272)', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
	});
	afterEach(() => cleanup());

	describe('typed entry', () => {
		it('keeps a value with a comma as one value', async () => {
			const p = props();
			render(FilterValueEditor, { props: p });
			await fireEvent.input(screen.getByLabelText('Value'), { target: { value: 'Doe, Jane' } });
			await fireEvent.click(screen.getByRole('button', { name: 'Add value' }));
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenCalledWith([
				'Doe, Jane'
			]);
		});

		it('adds with Enter, keeps spaces and does not add the same value twice', async () => {
			const p = props({ values: [' x '] });
			render(FilterValueEditor, { props: p });
			const input = screen.getByLabelText('Value');
			await fireEvent.input(input, { target: { value: ' x ' } });
			await fireEvent.keyDown(input, { key: 'Enter' });
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenCalledWith([' x ']);
		});

		it('chooses the empty string on purpose and shows it as such', async () => {
			const p = props({ op: '=', values: [''] });
			render(FilterValueEditor, { props: p });
			expect(screen.getByLabelText('Value').getAttribute('placeholder')).toBe('empty string');
			await fireEvent.click(screen.getByRole('button', { name: 'Empty string' }));
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenCalledWith(['']);
		});

		it('renders a link that repeats a value without breaking', async () => {
			render(FilterValueEditor, { props: props({ values: ['paid', 'paid'] }) });
			expect(screen.getAllByRole('button', { name: 'Remove paid' })).toHaveLength(2);
		});

		it('shows each chip, with the empty string and removal by name', async () => {
			const p = props({ values: ['a', ''] });
			render(FilterValueEditor, { props: p });
			expect(screen.getByRole('list', { name: 'Chosen values' }).textContent).toContain(
				'empty string'
			);
			await fireEvent.click(screen.getByRole('button', { name: 'Remove a' }));
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenCalledWith(['']);
		});

		it('types an integer, keeping digits a number cannot hold', async () => {
			const p = props({ field: dim('int64'), op: '=' });
			render(FilterValueEditor, { props: p });
			const onchange = (p as { onchange: ReturnType<typeof vi.fn> }).onchange;
			await fireEvent.input(screen.getByLabelText('Value'), { target: { value: '42' } });
			expect(onchange).toHaveBeenLastCalledWith([42]);
			await fireEvent.input(screen.getByLabelText('Value'), {
				target: { value: '9007199254740993' }
			});
			expect(onchange).toHaveBeenLastCalledWith(['9007199254740993']);
		});

		it('says what is wrong with an integer and sends no value', async () => {
			const p = props({ field: dim('int64'), op: '=' });
			render(FilterValueEditor, { props: p });
			await fireEvent.input(screen.getByLabelText('Value'), { target: { value: '12abc' } });
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenLastCalledWith([]);
			expect(await screen.findByText('Enter a whole number.')).toBeTruthy();
		});

		it('uses a date input and sends the date as text', async () => {
			const p = props({ field: dim('date'), op: '>=' });
			render(FilterValueEditor, { props: p });
			const input = screen.getByLabelText('Value') as HTMLInputElement;
			expect(input.type).toBe('date');
			await fireEvent.input(input, { target: { value: '2026-01-31' } });
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenLastCalledWith([
				'2026-01-31'
			]);
		});

		it('reads a time zone free timestamp as typed and a timestamptz as UTC', async () => {
			const a = props({ field: dim('timestamp'), op: '<' });
			render(FilterValueEditor, { props: a });
			await fireEvent.input(screen.getByLabelText('Value'), {
				target: { value: '2026-01-31T10:30' }
			});
			expect((a as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenLastCalledWith([
				'2026-01-31T10:30'
			]);
			cleanup();
			const b = props({ field: dim('timestamptz'), op: '<' });
			render(FilterValueEditor, { props: b });
			await fireEvent.input(screen.getByLabelText('Value'), {
				target: { value: '2026-01-31T10:30' }
			});
			expect((b as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenLastCalledWith([
				'2026-01-31T10:30:00Z'
			]);
		});

		it('picks a boolean from a list', async () => {
			const p = props({ field: dim('boolean'), op: '=' });
			render(FilterValueEditor, { props: p });
			await fireEvent.change(screen.getByLabelText('Value'), { target: { value: 'false' } });
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenLastCalledWith([
				false
			]);
		});
	});

	describe('suggested values', () => {
		it('looks nothing up until asked, then asks for one dimension, ordered, with one row over the cap', async () => {
			let body: unknown;
			serve({ compiled: (b) => (body = b) });
			render(FilterValueEditor, { props: props() });
			await new Promise((resolve) => setTimeout(resolve, 50));
			expect(body).toBeUndefined();

			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			expect(await screen.findByRole('button', { name: 'a' })).toBeTruthy();
			expect(body).toMatchObject({
				binding_id: BINDING,
				query: {
					model: 'orders',
					dimensions: ['status'],
					sorts: [{ field: 'status' }],
					limit: 51
				}
			});
		});

		it('adds a suggestion to the list and marks the chosen ones', async () => {
			serve({ values: ['a', 'b'] });
			const p = props({ values: ['a'] });
			render(FilterValueEditor, { props: p });
			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			const b = await screen.findByRole('button', { name: 'b' });
			expect(screen.getByRole('button', { name: 'a' }).getAttribute('aria-pressed')).toBe('true');
			await fireEvent.click(b);
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenCalledWith([
				'a',
				'b'
			]);
		});

		it('turns a NULL suggestion into IS NULL, or IS NOT NULL for a negated filter', async () => {
			serve({ values: ['a', null] });
			const p = props({ op: 'in' });
			render(FilterValueEditor, { props: p });
			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			await fireEvent.click(await screen.findByRole('button', { name: 'NULL (no value)' }));
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenCalledWith(
				[],
				'is_null'
			);
			cleanup();
			const n = props({ op: 'not_in' });
			render(FilterValueEditor, { props: n });
			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			await fireEvent.click(await screen.findByRole('button', { name: 'NULL (no value)' }));
			expect((n as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenCalledWith(
				[],
				'is_not_null'
			);
		});

		it('says the suggestions are incomplete when the field has more values', async () => {
			serve({ values: Array.from({ length: 51 }, (_, i) => `v${String(i).padStart(2, '0')}`) });
			render(FilterValueEditor, { props: props() });
			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			expect(await screen.findByText(/Only the first 50 values are shown/)).toBeTruthy();
			expect(screen.queryByRole('button', { name: 'v50' })).toBeNull();
		});

		it('says nothing is incomplete when every value fit', async () => {
			serve({ values: ['a', 'b'] });
			render(FilterValueEditor, { props: props() });
			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			await screen.findByRole('button', { name: 'a' });
			expect(screen.queryByText(/Only the first/)).toBeNull();
		});

		it('says so when the field has no values', async () => {
			serve({ values: [] });
			render(FilterValueEditor, { props: props() });
			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			expect(await screen.findByText('The field has no values to suggest.')).toBeTruthy();
		});

		it('reports a failed lookup and still takes typed values', async () => {
			serve({ failure: { code: 'query_failed', message: 'boom' } });
			const p = props();
			render(FilterValueEditor, { props: p });
			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			const alert = await screen.findByRole('alert');
			expect(alert.textContent).toContain('You can still type them.');
			await fireEvent.input(screen.getByLabelText('Value'), { target: { value: 'x' } });
			await fireEvent.click(screen.getByRole('button', { name: 'Add value' }));
			expect((p as { onchange: ReturnType<typeof vi.fn> }).onchange).toHaveBeenCalledWith(['x']);
		});

		it('cancels a lookup, stops the run on the engine and says so', async () => {
			let cancelled = 0;
			serve({ hang: true, cancelled: () => cancelled++ });
			render(FilterValueEditor, { props: props() });
			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			expect(await screen.findByText('Looking up values…')).toBeTruthy();
			await waitFor(() => expect(screen.getByRole('button', { name: 'Cancel' })).toBeTruthy());
			// The run exists only after it was started: wait for the poll to have begun.
			await new Promise((resolve) => setTimeout(resolve, 100));
			await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
			expect(await screen.findByText('Lookup cancelled. You can still type values.')).toBeTruthy();
			await waitFor(() => expect(cancelled).toBe(1));
		});

		it('does not say a lookup was stopped when the engine could not be asked, and lets it try again', async () => {
			let cancelled = 0;
			serve({ hang: true, cancelFailures: 1, cancelled: () => cancelled++ });
			render(FilterValueEditor, { props: props() });
			await fireEvent.click(screen.getByRole('button', { name: 'Suggest values' }));
			await screen.findByText('Looking up values…');
			await new Promise((resolve) => setTimeout(resolve, 100));
			await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
			const alert = await screen.findByRole('alert');
			expect(alert.textContent).toContain('could not be stopped on the engine');
			expect(screen.queryByText('Lookup cancelled. You can still type values.')).toBeNull();

			await fireEvent.click(screen.getByRole('button', { name: 'Try to stop it again' }));
			expect(await screen.findByText('Lookup cancelled. You can still type values.')).toBeTruthy();
			expect(cancelled).toBe(1);
		});

		it('offers no lookup for a boolean, a measure or without an engine', async () => {
			const a = render(FilterValueEditor, { props: props({ field: dim('boolean'), op: '=' }) });
			expect(screen.queryByRole('button', { name: 'Suggest values' })).toBeNull();
			a.unmount();
			const measure: FieldNode = { ...dim('int64'), kind: 'metric' };
			const b = render(FilterValueEditor, { props: props({ field: measure, op: '>' }) });
			expect(screen.queryByRole('button', { name: 'Suggest values' })).toBeNull();
			b.unmount();
			render(FilterValueEditor, { props: props({ bindingId: '' }) });
			expect(
				(screen.getByRole('button', { name: 'Suggest values' }) as HTMLButtonElement).disabled
			).toBe(true);
			expect(screen.getByText('Choose an engine to look up values.')).toBeTruthy();
		});
	});
});
