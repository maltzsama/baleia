import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import DataTable from './DataTable.svelte';

type Row = Record<string, unknown>;

const columns = [
	{ key: 'name', label: 'Name', sortable: true, primary: true },
	{ key: 'size', label: 'Size', sortable: true, align: 'right' as const },
	{ key: 'note', label: 'Note' }
];

const rows: Row[] = [
	{ id: 'b', name: 'beta', size: 20, note: 'x' },
	{ id: 'a', name: 'alpha', size: 3, note: 'y' },
	{ id: 'c', name: 'gamma', size: null, note: 'z' }
];

function renderTable(props: Record<string, unknown> = {}) {
	return render(DataTable, {
		props: {
			caption: 'Things',
			columns,
			rows,
			rowKey: (row: Row) => String(row.id),
			rowHref: (row: Row) => `/things/${row.id}`,
			...props
		}
	});
}

const names = () =>
	screen
		.getAllByRole('row')
		.slice(1)
		.map((row) => within(row).getAllByRole('cell')[0].textContent?.trim());

describe('DataTable (#1267)', () => {
	it('names the table and makes the main item of every row a real link', () => {
		renderTable();
		expect(screen.getByRole('table', { name: 'Things' })).toBeTruthy();
		const link = screen.getByRole('link', { name: 'alpha' });
		expect(link.getAttribute('href')).toBe('/things/a');
		// Only the main item links: the other cells are plain text.
		expect(screen.getAllByRole('link')).toHaveLength(3);
	});

	it('tells a screen reader which column sorts and how', async () => {
		renderTable();
		const name = screen.getByRole('columnheader', { name: /Name/ });
		const size = screen.getByRole('columnheader', { name: /Size/ });
		expect(name.getAttribute('aria-sort')).toBe('none');
		expect(screen.getByRole('columnheader', { name: 'Note' }).hasAttribute('aria-sort')).toBe(
			false
		);

		await fireEvent.click(within(name).getByRole('button'));
		expect(name.getAttribute('aria-sort')).toBe('ascending');
		expect(size.getAttribute('aria-sort')).toBe('none');
		expect(screen.getByText('Sorted by Name, ascending.')).toBeTruthy();

		await fireEvent.click(within(name).getByRole('button'));
		expect(name.getAttribute('aria-sort')).toBe('descending');
		expect(screen.getByText('Sorted by Name, descending.')).toBeTruthy();
	});

	it('sorts every row by the column, with a missing value last either way', async () => {
		renderTable();
		await fireEvent.click(screen.getByRole('button', { name: /Name/ }));
		expect(names()).toEqual(['alpha', 'beta', 'gamma']);
		await fireEvent.click(screen.getByRole('button', { name: /Name/ }));
		expect(names()).toEqual(['gamma', 'beta', 'alpha']);

		await fireEvent.click(screen.getByRole('button', { name: /Size/ }));
		expect(names()).toEqual(['alpha', 'beta', 'gamma']);
		await fireEvent.click(screen.getByRole('button', { name: /Size/ }));
		expect(names()).toEqual(['beta', 'alpha', 'gamma']);
	});

	it('leaves the order to the server and reports the sort asked for', async () => {
		const onsort = vi.fn();
		renderTable({ serverSort: true, onsort });
		await fireEvent.click(screen.getByRole('button', { name: /Name/ }));
		expect(onsort).toHaveBeenCalledWith({ key: 'name', direction: 'asc' });
		// Not reordered here: the server answers with the new order.
		expect(names()).toEqual(['beta', 'alpha', 'gamma']);
	});

	it('shows the sort the page starts with', () => {
		renderTable({ sort: { key: 'size', direction: 'desc' } });
		expect(screen.getByRole('columnheader', { name: /Size/ }).getAttribute('aria-sort')).toBe(
			'descending'
		);
		expect(names()).toEqual(['beta', 'alpha', 'gamma']);
	});

	it('pages loaded rows and goes back to the first page when the sort changes', async () => {
		const many = Array.from({ length: 5 }, (_, i) => ({
			id: String(i),
			name: `item ${i + 1}`,
			size: i,
			note: ''
		}));
		renderTable({ rows: many, pageSize: 2 });
		expect(names()).toEqual(['item 1', 'item 2']);
		expect(screen.getByText('Showing 2 of 5')).toBeTruthy();
		expect(screen.getByText('Page 1 of 3')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Next' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Next' }));
		expect(names()).toEqual(['item 5']);
		expect((screen.getByRole('button', { name: 'Next' }) as HTMLButtonElement).disabled).toBe(true);

		await fireEvent.click(screen.getByRole('button', { name: /Size/ }));
		await fireEvent.click(screen.getByRole('button', { name: /Size/ }));
		expect(names()).toEqual(['item 5', 'item 4']);
		expect(screen.getByText('Page 1 of 3')).toBeTruthy();
	});

	it('says how many it holds and asks the server for more', async () => {
		const onloadmore = vi.fn();
		renderTable({ count: '3 things', hasMore: true, onloadmore });
		expect(screen.getByText('3 things')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		expect(onloadmore).toHaveBeenCalledOnce();
	});

	it('is busy while it loads, with the titles in place', () => {
		renderTable({ loading: true, rows: [] });
		expect(screen.getByRole('table').getAttribute('aria-busy')).toBe('true');
		expect(screen.getByRole('columnheader', { name: /Name/ })).toBeTruthy();
		expect(screen.getByText('Loading…')).toBeTruthy();
	});

	it('shows an error with a retry instead of an empty list', async () => {
		const onretry = vi.fn();
		renderTable({ rows: [], error: 'down', errorTitle: 'Could not load things', onretry });
		expect(screen.getByText('Could not load things')).toBeTruthy();
		expect(screen.queryByRole('table')).toBeNull();
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(onretry).toHaveBeenCalledOnce();
	});

	it('tells nothing matching from nothing there, and clears the filters', async () => {
		const onclear = vi.fn();
		const { unmount } = renderTable({
			rows: [],
			filtering: true,
			filteredTitle: 'No thing matches',
			emptyTitle: 'No things yet',
			onclear
		});
		expect(screen.getByText('No thing matches')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
		expect(onclear).toHaveBeenCalledOnce();
		unmount();

		renderTable({ rows: [], emptyTitle: 'No things yet', emptyDescription: 'Create one.' });
		expect(screen.getByText('No things yet')).toBeTruthy();
		expect(screen.getByText('Create one.')).toBeTruthy();
	});
});
