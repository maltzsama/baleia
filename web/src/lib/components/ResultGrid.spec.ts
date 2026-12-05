import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { tableFromArrays, tableToIPC } from 'apache-arrow';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ResultsStore } from '#lib/results/store.svelte.js';
import ResultGrid from './ResultGrid.svelte';

function ipc(values: Record<string, unknown[]>): ArrayBuffer {
	const bytes = tableToIPC(tableFromArrays(values), 'stream');
	const buffer = new ArrayBuffer(bytes.byteLength);
	new Uint8Array(buffer).set(bytes);
	return buffer;
}

// Arrow results are not JSON: like the store's own tests, serve the bytes
// from a stubbed fetch.
async function loaded(values: Record<string, unknown[]>): Promise<ResultsStore> {
	vi.stubGlobal(
		'fetch',
		vi.fn(async () => new Response(ipc(values), { status: 200 }))
	);
	const store = new ResultsStore();
	await store.load('/workspaces/ws/executions/e/statements/1/results');
	return store;
}

// #471: the grid is entered with Tab and navigated with the keyboard.
describe('ResultGrid keyboard', () => {
	afterEach(() => vi.unstubAllGlobals());

	it('starts on the first cell when focused and moves with the arrows', async () => {
		const store = await loaded({ id: [1, 2, 3], note: ['a', 'b', 'c'] });
		render(ResultGrid, { props: { store } });
		const grid = screen.getByRole('grid');
		expect(grid.getAttribute('aria-rowcount')).toBe('4');
		expect(grid.getAttribute('aria-colcount')).toBe('2');

		await fireEvent.focus(grid);
		const first = document.getElementById(grid.getAttribute('aria-activedescendant')!)!;
		expect(first.textContent?.trim()).toBe('1');
		expect(first.getAttribute('aria-colindex')).toBe('1');
		expect(first.parentElement?.getAttribute('aria-rowindex')).toBe('2');

		await fireEvent.keyDown(grid, { key: 'ArrowDown' });
		await fireEvent.keyDown(grid, { key: 'ArrowRight' });
		const active = document.getElementById(grid.getAttribute('aria-activedescendant')!)!;
		expect(active.textContent?.trim()).toBe('b');
		expect(active.getAttribute('aria-selected')).toBe('true');

		// Moving past the edges stays on the last row and column.
		await fireEvent.keyDown(grid, { key: 'ArrowDown' });
		await fireEvent.keyDown(grid, { key: 'ArrowDown' });
		await fireEvent.keyDown(grid, { key: 'Home' });
		const edge = document.getElementById(grid.getAttribute('aria-activedescendant')!)!;
		expect(edge.textContent?.trim()).toBe('3');
	});

	it('does not take keys pressed in other controls', async () => {
		const store = await loaded({ id: [1, 2] });
		render(ResultGrid, { props: { store } });
		const grid = screen.getByRole('grid');
		await fireEvent.focus(grid);
		const before = grid.getAttribute('aria-activedescendant');

		const outside = document.createElement('input');
		document.body.append(outside);
		await fireEvent.keyDown(outside, { key: 'ArrowDown' });
		expect(grid.getAttribute('aria-activedescendant')).toBe(before);
		outside.remove();
	});

	it('has no active cell in an empty grid', async () => {
		const store = await loaded({ id: [] as number[] });
		render(ResultGrid, { props: { store } });
		const grid = screen.getByRole('grid');
		await fireEvent.focus(grid);
		expect(grid.getAttribute('aria-activedescendant')).toBeNull();
	});

	it('clears the active cell when the result is reset', async () => {
		const store = await loaded({ id: [1], note: ['a'] });
		render(ResultGrid, { props: { store } });
		const grid = screen.getByRole('grid');

		await fireEvent.focus(grid);
		await fireEvent.keyDown(grid, { key: 'ArrowRight' });
		expect(grid.getAttribute('aria-activedescendant')).not.toBeNull();

		store.reset();
		await waitFor(() => expect(grid.getAttribute('aria-activedescendant')).toBeNull());
	});
});

// #1205: a page that was removed from storage cannot be fetched again.
describe('ResultGrid pages that fail', () => {
	afterEach(() => vi.unstubAllGlobals());

	async function failingPage(status: number): Promise<ResultsStore> {
		const store = await loaded({ id: [1, 2, 3] });
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => new Response(JSON.stringify({ code: 'x', message: 'nope' }), { status }))
		);
		await store.ensurePage(1).catch(() => {});
		return store;
	}

	it('offers a retry when a later page failed for a reason that may pass', async () => {
		const store = await failingPage(500);
		render(ResultGrid, { props: { store } });
		expect(screen.getByRole('button', { name: 'Retry' })).toBeTruthy();
		expect(screen.queryByText(/no longer stored/)).toBeNull();
	});

	it('says the results are gone, with no retry, when a later page is gone', async () => {
		const store = await failingPage(404);
		render(ResultGrid, { props: { store } });
		expect(screen.getByText(/These results are no longer stored/)).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull();
	});
});
