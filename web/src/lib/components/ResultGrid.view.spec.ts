import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { tableFromArrays, tableToIPC } from 'apache-arrow';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ResultsStore, RESULT_PAGE_SIZE } from '#lib/results/store.svelte.js';
import { toasts } from '#lib/ui/toasts.svelte.js';
import ResultGrid from './ResultGrid.svelte';

const URL_BASE = '/workspaces/ws/executions/e/statements/1/results';

function ipc(values: Record<string, unknown[]>): ArrayBuffer {
	const bytes = tableToIPC(tableFromArrays(values), 'stream');
	const buffer = new ArrayBuffer(bytes.byteLength);
	new Uint8Array(buffer).set(bytes);
	return buffer;
}

type Answer =
	{ values: Record<string, unknown[]>; total: number } | { status: number; message: string };

/**
 * Serves the stored result of 120 000 rows (the first rows only) and, for each
 * view the grid asks for, the answer `views` gives; every request is recorded.
 */
function serve(views: (view: Record<string, unknown>, offset: number) => Answer) {
	const requests: { view: Record<string, unknown> | null; offset: number }[] = [];
	vi.stubGlobal(
		'fetch',
		vi.fn(async (input: string) => {
			const url = new URL(String(input), 'http://x');
			const raw = url.searchParams.get('view');
			const view = raw ? (JSON.parse(raw) as Record<string, unknown>) : null;
			const offset = Number(url.searchParams.get('offset') ?? 0);
			requests.push({ view, offset });
			const answer: Answer = view
				? views(view, offset)
				: { values: { id: [1, 2, 3], note: ['a', 'b', 'c'] }, total: 120000 };
			if ('status' in answer) {
				return new Response(JSON.stringify({ code: 'validation_error', message: answer.message }), {
					status: answer.status
				});
			}
			return new Response(ipc(answer.values), {
				status: 200,
				headers: { 'X-Total-Rows': String(answer.total) }
			});
		})
	);
	return requests;
}

async function open(truncated = false): Promise<ResultsStore> {
	const store = new ResultsStore();
	await store.load(URL_BASE, 120000);
	render(ResultGrid, { props: { store, truncated } });
	return store;
}

const last = <T>(list: T[]): T => list[list.length - 1];
const headerButton = (name: RegExp) =>
	within(screen.getByRole('columnheader', { name })).getByRole('button');

describe('ResultGrid view (#1203)', () => {
	beforeEach(() => {
		Object.defineProperty(navigator, 'clipboard', {
			value: { writeText: vi.fn().mockResolvedValue(undefined) },
			configurable: true
		});
	});
	afterEach(() => vi.unstubAllGlobals());

	it('sorts the whole result from a column header, with the right ARIA state', async () => {
		const requests = serve((view) => ({
			values: {
				id: (view.sort as { desc?: boolean }[])[0].desc ? [3, 2, 1] : [1, 2, 3],
				note: ['x', 'y', 'z']
			},
			total: 120000
		}));
		await open();
		expect(screen.getByRole('columnheader', { name: /^id/ }).getAttribute('aria-sort')).toBe(
			'none'
		);

		await fireEvent.click(headerButton(/^id/));
		await waitFor(() => expect(requests).toHaveLength(2));
		expect(last(requests).view).toEqual({ sort: [{ column: 'id' }] });
		expect(last(requests).offset).toBe(0);
		await waitFor(() =>
			expect(screen.getByRole('columnheader', { name: /^id/ }).getAttribute('aria-sort')).toBe(
				'ascending'
			)
		);
		expect(screen.getByRole('list', { name: 'Active sort, filters and search' })).toBeTruthy();
		expect(screen.getByRole('button', { name: /Remove: Sorted by id, ascending/ })).toBeTruthy();

		await fireEvent.click(headerButton(/^id/));
		await waitFor(() =>
			expect(last(requests).view).toEqual({ sort: [{ column: 'id', desc: true }] })
		);
		await waitFor(() =>
			expect(screen.getByRole('columnheader', { name: /^id/ }).getAttribute('aria-sort')).toBe(
				'descending'
			)
		);

		// A third click is back to the stored order.
		await fireEvent.click(headerButton(/^id/));
		await waitFor(() => expect(last(requests).view).toBeNull());
		expect(screen.queryByRole('list', { name: 'Active sort, filters and search' })).toBeNull();
	});

	it('sorts by another column too with Shift', async () => {
		const requests = serve(() => ({ values: { id: [1], note: ['a'] }, total: 1 }));
		await open();
		await fireEvent.click(headerButton(/^id/));
		await waitFor(() => expect(requests).toHaveLength(2));
		await fireEvent.click(headerButton(/^note/), { shiftKey: true });
		await waitFor(() => expect(requests).toHaveLength(3));
		expect(last(requests).view).toEqual({ sort: [{ column: 'id' }, { column: 'note' }] });
	});

	it('reads later pages of the view, not of the stored result', async () => {
		const requests = serve((_view, offset) => ({
			values: { id: [offset + 1], note: ['p'] },
			total: 3 * RESULT_PAGE_SIZE
		}));
		const store = await open();
		await fireEvent.click(headerButton(/^id/));
		await waitFor(() => expect(store.rowCount).toBe(3 * RESULT_PAGE_SIZE));
		await waitFor(() => expect(store.viewLoading).toBe(false));

		await store.ensurePage(2);
		expect(last(requests).offset).toBe(2 * RESULT_PAGE_SIZE);
		expect(last(requests).view).toEqual({ sort: [{ column: 'id' }] });
		expect(store.cell(2 * RESULT_PAGE_SIZE, 0)).toBe(2 * RESULT_PAGE_SIZE + 1);
	});

	it('filters with a condition on a column, shows it, and clears it', async () => {
		const requests = serve(() => ({ values: { id: [30], note: ['c'] }, total: 1 }));
		const store = await open();
		await fireEvent.click(screen.getByRole('button', { name: 'Filter' }));
		const form = screen.getByRole('form', { name: 'Add a filter' });

		// Without a value there is nothing to compare with.
		await fireEvent.change(within(form).getByLabelText('Condition'), { target: { value: 'gte' } });
		await fireEvent.click(within(form).getByRole('button', { name: 'Add filter' }));
		expect(screen.getByRole('alert').textContent).toContain('Enter a value');
		expect(requests).toHaveLength(1);

		await fireEvent.input(within(form).getByLabelText('Value'), { target: { value: '30' } });
		await fireEvent.click(within(form).getByRole('button', { name: 'Add filter' }));
		await waitFor(() => expect(requests).toHaveLength(2));
		expect(last(requests).view).toEqual({ filters: [{ column: 'id', op: 'gte', value: '30' }] });
		await waitFor(() => expect(store.rowCount).toBe(1));
		expect(await screen.findByText('1 of 120,000 stored rows')).toBeTruthy();
		expect(screen.getByText('id is at least “30”')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Remove: id is at least “30”' }));
		await waitFor(() => expect(last(requests).view).toBeNull());
		await waitFor(() => expect(store.rowCount).toBe(120000));
	});

	it('offers a filter without a value for NULL', async () => {
		const requests = serve(() => ({ values: { id: [1], note: [null] }, total: 1 }));
		await open();
		await fireEvent.click(screen.getByRole('button', { name: 'Filter' }));
		const form = screen.getByRole('form', { name: 'Add a filter' });
		await fireEvent.change(within(form).getByLabelText('Column'), { target: { value: 'note' } });
		await fireEvent.change(within(form).getByLabelText('Condition'), {
			target: { value: 'is_null' }
		});
		expect(within(form).queryByLabelText('Value')).toBeNull();
		await fireEvent.click(within(form).getByRole('button', { name: 'Add filter' }));
		await waitFor(() => expect(requests).toHaveLength(2));
		expect(last(requests).view).toEqual({ filters: [{ column: 'note', op: 'is_null' }] });
	});

	it('finds a value in the whole result and says when nothing matches', async () => {
		const requests = serve(() => ({
			values: { id: [] as number[], note: [] as string[] },
			total: 0
		}));
		await open();
		const box = screen.getByRole('searchbox', { name: 'Find in the results' });
		await fireEvent.input(box, { target: { value: 'zzz' } });
		await fireEvent.keyDown(box, { key: 'Enter' });
		await waitFor(() => expect(requests).toHaveLength(2));
		expect(last(requests).view).toEqual({ search: { query: 'zzz' } });
		expect(await screen.findByText('No rows match the current filters and search.')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: /Remove: Search: “zzz”/ }));
		await waitFor(() => expect(last(requests).view).toBeNull());
		expect((box as HTMLInputElement).value).toBe('');
	});

	it('says what the server refused', async () => {
		serve(() => ({ status: 422, message: 'unknown column "id"' }));
		await open();
		await fireEvent.click(headerButton(/^id/));
		const alert = await screen.findByRole('alert');
		expect(alert.textContent).toContain('Could not apply this view.');
		expect(alert.textContent).toContain('unknown column "id"');
	});

	it('says the view covers only the rows kept when the result was truncated', async () => {
		serve(() => ({ values: { id: [1], note: ['a'] }, total: 1 }));
		await open(true);
		expect(screen.queryByText(/cut at its row limit/)).toBeNull();
		const box = screen.getByRole('searchbox', { name: 'Find in the results' });
		await fireEvent.input(box, { target: { value: 'a' } });
		await fireEvent.keyDown(box, { key: 'Enter' });
		expect(await screen.findByText(/cut at its row limit/)).toBeTruthy();
	});

	it('hides and pins columns without asking the server again', async () => {
		const requests = serve(() => ({ values: { id: [1], note: ['a'] }, total: 1 }));
		await open();
		const headers = () => screen.getAllByRole('columnheader').map((h) => h.textContent ?? '');
		expect(headers()[0]).toMatch(/^\s*id/);

		await fireEvent.click(screen.getByRole('button', { name: /Columns/ }));
		await fireEvent.click(screen.getByRole('button', { name: 'Pin note' }));
		expect(headers()[0]).toMatch(/^\s*note/);
		expect(screen.getByRole('button', { name: 'Unpin note' }).getAttribute('aria-pressed')).toBe(
			'true'
		);

		await fireEvent.click(screen.getByRole('checkbox', { name: 'Show id' }));
		expect(headers().some((text) => /^\s*id/.test(text))).toBe(false);
		expect(screen.getByRole('grid').getAttribute('aria-colcount')).toBe('1');
		// The last column shown cannot be hidden.
		expect((screen.getByRole('checkbox', { name: 'Show note' }) as HTMLInputElement).disabled).toBe(
			true
		);

		await fireEvent.click(screen.getByRole('button', { name: 'Show all columns' }));
		expect(screen.getByRole('grid').getAttribute('aria-colcount')).toBe('2');
		expect(requests).toHaveLength(1);
	});

	it('copies a selected range, with or without the headers', async () => {
		serve(() => ({ values: {}, total: 0 }));
		await open();
		const grid = screen.getByRole('grid');
		await fireEvent.focus(grid);
		await fireEvent.keyDown(grid, { key: 'ArrowDown', shiftKey: true });
		await fireEvent.keyDown(grid, { key: 'ArrowRight', shiftKey: true });
		expect(grid.querySelectorAll('[role="gridcell"][aria-selected="true"]')).toHaveLength(4);

		await fireEvent.click(screen.getByRole('button', { name: 'Copy selection' }));
		await waitFor(() => expect(navigator.clipboard.writeText).toHaveBeenCalledWith('1\ta\n2\tb'));
		await fireEvent.click(screen.getByRole('button', { name: 'Copy with headers' }));
		await waitFor(() =>
			expect(navigator.clipboard.writeText).toHaveBeenLastCalledWith('id\tnote\n1\ta\n2\tb')
		);

		// Without Shift the selection is one cell again.
		await fireEvent.keyDown(grid, { key: 'ArrowDown' });
		expect(grid.querySelectorAll('[role="gridcell"][aria-selected="true"]')).toHaveLength(1);
		expect(screen.getByRole('button', { name: 'Copy cell' })).toBeTruthy();
	});

	it('ends the selection when a column is hidden, so it never names other cells', async () => {
		serve(() => ({ values: {}, total: 0 }));
		await open();
		const grid = screen.getByRole('grid');
		await fireEvent.focus(grid);
		await fireEvent.keyDown(grid, { key: 'ArrowRight' });
		expect(grid.getAttribute('aria-activedescendant')).toContain('-c1');

		await fireEvent.click(screen.getByRole('button', { name: /Columns/ }));
		await fireEvent.click(screen.getByRole('checkbox', { name: 'Show id' }));
		expect(grid.getAttribute('aria-activedescendant')).toBeNull();
		expect((screen.getByRole('button', { name: 'Copy cell' }) as HTMLButtonElement).disabled).toBe(
			true
		);
	});

	it('copies nothing when the rows change while it reads', async () => {
		serve(() => ({ values: { id: [9, 8], note: ['z', 'y'] }, total: 2 }));
		const store = await open();
		const grid = screen.getByRole('grid');
		await fireEvent.focus(grid);
		await fireEvent.keyDown(grid, { key: 'ArrowDown', shiftKey: true });

		// Another sort lands while the copy waits for its page.
		const ensure = store.ensurePage.bind(store);
		let armed = true;
		store.ensurePage = (page: number, isFirst?: boolean) => {
			if (armed) {
				armed = false;
				store.setView({ ...store.view, search: 'z' });
			}
			return ensure(page, isFirst);
		};
		await fireEvent.click(screen.getByRole('button', { name: 'Copy selection' }));
		await waitFor(() =>
			expect(toasts.items.some((item) => /nothing was copied/.test(item.message))).toBe(true)
		);
		expect(navigator.clipboard.writeText).not.toHaveBeenCalled();
	});

	it('does not search after the bar is gone', async () => {
		vi.useFakeTimers();
		try {
			const requests = serve(() => ({ values: { id: [1], note: ['a'] }, total: 1 }));
			const store = await open();
			const box = screen.getByRole('searchbox', { name: 'Find in the results' });
			await fireEvent.input(box, { target: { value: 'late' } });
			cleanup();
			await vi.advanceTimersByTimeAsync(1000);
			expect(requests).toHaveLength(1);
			expect(store.view.search).toBe('');
		} finally {
			vi.useRealTimers();
		}
	});

	it('leaves the keys of a header button to the button', async () => {
		serve(() => ({ values: {}, total: 0 }));
		await open();
		const grid = screen.getByRole('grid');
		await fireEvent.focus(grid);
		const before = grid.getAttribute('aria-activedescendant');
		await fireEvent.keyDown(headerButton(/^id/), { key: 'ArrowDown' });
		expect(grid.getAttribute('aria-activedescendant')).toBe(before);
	});
});
