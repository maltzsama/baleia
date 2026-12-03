import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse, delay } from 'msw';
import { describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../test/server';
import ResourcePicker from './ResourcePicker.svelte';

const ADA = '00000000-0000-4000-8000-00000000000a';
const BOB = '00000000-0000-4000-8000-00000000000b';
const CAL = '00000000-0000-4000-8000-00000000000c';

type Row = { id: string; name: string; detail?: string };
const rows: Row[] = [
	{ id: ADA, name: 'Ada', detail: 'ada@example.test' },
	{ id: BOB, name: 'Bob', detail: 'bob@example.test' },
	{ id: CAL, name: 'Cal' }
];

/** Serves the rows two at a time, filtered by `q`, and resolves `ids`. */
function serve(log: URL[] = []) {
	server.use(
		http.get('/lookup/resources', ({ request, response }) => {
			const url = new URL(request.url);
			log.push(url);
			const ids = url.searchParams.getAll('ids');
			if (ids.length) return response(200).json({ data: rows.filter((r) => ids.includes(r.id)) });
			const q = (url.searchParams.get('q') ?? '').toLowerCase();
			const matching = rows.filter((r) => r.name.toLowerCase().includes(q));
			const from = Number(url.searchParams.get('cursor') ?? 0);
			const page = matching.slice(from, from + 2);
			const more = from + 2 < matching.length;
			return response(200).json({ data: page, next_cursor: more ? String(from + 2) : null });
		})
	);
}

const box = () => screen.getByRole('combobox');

describe('ResourcePicker', () => {
	it('lists names with their detail and picks one by click, keeping its id', async () => {
		serve();
		const onchange = vi.fn();
		render(ResourcePicker, { props: { kind: 'user', label: 'User', onchange } });
		await fireEvent.focus(box());
		const ada = await screen.findByRole('option', { name: /Ada/ });
		expect(ada.textContent).toContain('ada@example.test');
		await fireEvent.click(ada);
		expect(onchange).toHaveBeenCalledWith(ADA, expect.objectContaining({ name: 'Ada' }));
		expect((box() as HTMLInputElement).value).toBe('Ada');
		expect(screen.queryByRole('listbox')).toBeNull();
	});

	it('searches as the person types, after a pause, and not on every key', async () => {
		const log: URL[] = [];
		serve(log);
		render(ResourcePicker, { props: { kind: 'team', label: 'Team' } });
		await fireEvent.focus(box());
		await screen.findByRole('option', { name: /Ada/ });
		const before = log.length;
		await fireEvent.input(box(), { target: { value: 'b' } });
		await fireEvent.input(box(), { target: { value: 'bo' } });
		// The rows of the text before are cleared at once; the search lands later.
		expect(screen.queryByRole('option', { name: /Ada/ })).toBeNull();
		await screen.findByRole('option', { name: /Bob/ });
		expect(screen.queryByRole('option', { name: /Ada/ })).toBeNull();
		expect(log.length - before).toBe(1);
		expect(log.at(-1)?.searchParams.get('q')).toBe('bo');
	});

	it('drops the answer of an earlier search that lands after the person typed', async () => {
		let first = true;
		server.use(
			http.get('/lookup/resources', async ({ request }) => {
				const q = new URL(request.url).searchParams.get('q') ?? '';
				if (first) {
					first = false;
					await delay(120);
				}
				const data = rows.filter((r) => r.name.toLowerCase().includes(q));
				return HttpResponse.json({ data, next_cursor: null });
			})
		);
		render(ResourcePicker, { props: { kind: 'user', label: 'User' } });
		await fireEvent.focus(box());
		await fireEvent.input(box(), { target: { value: 'bob' } });
		// The first answer (everyone) lands here, before the search for "bob" starts.
		await new Promise((r) => setTimeout(r, 180));
		expect(screen.queryByRole('option', { name: /Ada/ })).toBeNull();
		await screen.findByRole('option', { name: /Bob/ });
		expect(screen.queryByRole('option', { name: /Ada/ })).toBeNull();
	});

	it('loads the next page on demand and keeps the first', async () => {
		serve();
		render(ResourcePicker, { props: { kind: 'user', label: 'User' } });
		await fireEvent.focus(box());
		await screen.findByRole('option', { name: /Bob/ });
		expect(screen.queryByRole('option', { name: /Cal/ })).toBeNull();
		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		await screen.findByRole('option', { name: /Cal/ });
		expect(screen.getAllByRole('option')).toHaveLength(3);
		expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull();
	});

	it('works from the keyboard', async () => {
		serve();
		const onchange = vi.fn();
		render(ResourcePicker, { props: { kind: 'user', label: 'User', onchange } });
		await fireEvent.focus(box());
		await screen.findByRole('option', { name: /Ada/ });
		await fireEvent.keyDown(box(), { key: 'ArrowDown' });
		expect(box().getAttribute('aria-activedescendant')).toMatch(/-opt-1$/);
		await fireEvent.keyDown(box(), { key: 'Enter' });
		expect(onchange).toHaveBeenCalledWith(BOB, expect.anything());
	});

	it('closes on Escape without picking', async () => {
		serve();
		const onchange = vi.fn();
		render(ResourcePicker, { props: { kind: 'user', label: 'User', onchange } });
		await fireEvent.focus(box());
		await screen.findByRole('option', { name: /Ada/ });
		await fireEvent.keyDown(box(), { key: 'Escape' });
		expect(screen.queryByRole('listbox')).toBeNull();
		expect(onchange).not.toHaveBeenCalled();
	});

	it('shows the name of an id it is given, and clears it', async () => {
		serve();
		const onchange = vi.fn();
		render(ResourcePicker, { props: { kind: 'user', label: 'User', value: BOB, onchange } });
		await waitFor(() => expect((box() as HTMLInputElement).value).toBe('Bob'));
		await fireEvent.click(screen.getByRole('button', { name: 'Clear the selection' }));
		expect(onchange).toHaveBeenCalledWith('', null);
		expect((box() as HTMLInputElement).value).toBe('');
	});

	it('says an id is gone, keeps it, and shows it', async () => {
		serve();
		const gone = '00000000-0000-4000-8000-0000000000ff';
		render(ResourcePicker, { props: { kind: 'user', label: 'User', value: gone } });
		expect(await screen.findByText(/No longer exists/)).toBeTruthy();
		expect(screen.getByText(gone)).toBeTruthy();
		expect(box().getAttribute('placeholder')).toBe(gone);
	});

	it('does not look an id up again after picking it', async () => {
		const log: URL[] = [];
		serve(log);
		render(ResourcePicker, { props: { kind: 'user', label: 'User' } });
		await fireEvent.focus(box());
		await fireEvent.click(await screen.findByRole('option', { name: /Ada/ }));
		await new Promise((r) => setTimeout(r, 30));
		expect(log.filter((u) => u.searchParams.has('ids'))).toEqual([]);
	});

	it('says so when the search fails, and when nothing is found', async () => {
		server.use(
			http.get('/lookup/resources', ({ response }) =>
				response(403).json({ code: 'forbidden', message: 'no' })
			)
		);
		const { unmount } = render(ResourcePicker, { props: { kind: 'user', label: 'User' } });
		await fireEvent.focus(box());
		expect(await screen.findByText('Could not look it up')).toBeTruthy();
		unmount();

		serve();
		render(ResourcePicker, { props: { kind: 'user', label: 'User' } });
		await fireEvent.focus(box());
		await screen.findByRole('option', { name: /Ada/ });
		await fireEvent.input(box(), { target: { value: 'zzz' } });
		expect(await screen.findByText('Nothing found')).toBeTruthy();
	});

	it('does not open when disabled', async () => {
		serve();
		render(ResourcePicker, { props: { kind: 'user', label: 'User', disabled: true } });
		await fireEvent.focus(box());
		expect(screen.queryByRole('listbox')).toBeNull();
	});

	it('shows a row once when a later page returns it again', async () => {
		server.use(
			http.get('/lookup/resources', ({ request, response }) => {
				const cursor = new URL(request.url).searchParams.get('cursor');
				// Ada was renamed between the pages and comes back on the second.
				return cursor
					? response(200).json({ data: [rows[0], rows[2]], next_cursor: null })
					: response(200).json({ data: [rows[0], rows[1]], next_cursor: 'c2' });
			})
		);
		render(ResourcePicker, { props: { kind: 'user', label: 'User' } });
		await fireEvent.focus(box());
		await screen.findByRole('option', { name: /Bob/ });
		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		await screen.findByRole('option', { name: /Cal/ });
		expect(screen.getAllByRole('option').map((o) => o.querySelector('span')?.textContent)).toEqual([
			'Ada',
			'Bob',
			'Cal'
		]);
	});

	it('does not pick a row of the text before while the new search is pending', async () => {
		serve();
		const onchange = vi.fn();
		render(ResourcePicker, { props: { kind: 'user', label: 'User', onchange } });
		await fireEvent.focus(box());
		await screen.findByRole('option', { name: /Ada/ });
		await fireEvent.input(box(), { target: { value: 'bob' } });
		await fireEvent.keyDown(box(), { key: 'Enter' });
		expect(onchange).not.toHaveBeenCalled();
		expect(screen.queryByRole('option', { name: /Ada/ })).toBeNull();
	});

	it('keeps what was picked when a slower resolution of the old value lands', async () => {
		server.use(
			http.get('/lookup/resources', async ({ request }) => {
				const url = new URL(request.url);
				if (url.searchParams.getAll('ids').length) {
					await delay(120);
					return HttpResponse.json({ data: [rows[0]] });
				}
				return HttpResponse.json({ data: [rows[1]], next_cursor: null });
			})
		);
		render(ResourcePicker, { props: { kind: 'user', label: 'User', value: ADA } });
		await fireEvent.focus(box());
		await fireEvent.click(await screen.findByRole('option', { name: /Bob/ }));
		await new Promise((r) => setTimeout(r, 200));
		expect((box() as HTMLInputElement).value).toBe('Bob');
	});

	it('says when a stored id could not be looked up, and tries again on request', async () => {
		let fail = true;
		server.use(
			http.get('/lookup/resources', ({ request, response }) => {
				if (fail) return response(403).json({ code: 'forbidden', message: 'no' });
				const ids = new URL(request.url).searchParams.getAll('ids');
				return response(200).json({ data: rows.filter((r) => ids.includes(r.id)) });
			})
		);
		render(ResourcePicker, { props: { kind: 'user', label: 'User', value: BOB } });
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.getByText('Could not look it up')).toBeTruthy();
		// The id is still the value: nothing was dropped.
		expect(box().getAttribute('placeholder')).toBe(BOB);
		fail = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
		await waitFor(() => expect((box() as HTMLInputElement).value).toBe('Bob'));
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('scrolls the active option into view as the arrow keys move', async () => {
		const scroll = vi.fn();
		Element.prototype.scrollIntoView = scroll;
		serve();
		render(ResourcePicker, { props: { kind: 'user', label: 'User' } });
		await fireEvent.focus(box());
		await screen.findByRole('option', { name: /Ada/ });
		scroll.mockClear();
		await fireEvent.keyDown(box(), { key: 'ArrowDown' });
		await waitFor(() => expect(scroll).toHaveBeenCalledWith({ block: 'nearest' }));
		expect(scroll.mock.contexts.at(-1)).toBe(screen.getAllByRole('option')[1]);
	});

	it('stays open while focus is inside it and closes when focus leaves', async () => {
		serve();
		render(ResourcePicker, { props: { kind: 'user', label: 'User' } });
		await fireEvent.focus(box());
		await screen.findByRole('option', { name: /Ada/ });
		const more = screen.getByRole('button', { name: 'Load more' });
		// Tab moves focus from the input to the button inside the popup.
		await fireEvent.focusOut(box(), { relatedTarget: more });
		expect(screen.queryByRole('listbox')).not.toBeNull();
		await fireEvent.focusOut(more, { relatedTarget: document.body });
		expect(screen.queryByRole('listbox')).toBeNull();
	});

	it('offers a typed id as it is when the kind allows it', async () => {
		serve();
		const gone = '00000000-0000-4000-8000-0000000000ff';
		const onchange = vi.fn();
		render(ResourcePicker, { props: { kind: 'user', label: 'Actor', allowId: true, onchange } });
		await fireEvent.focus(box());
		await fireEvent.input(box(), { target: { value: gone.toUpperCase() } });
		await fireEvent.click(await screen.findByRole('button', { name: `Use id ${gone}` }));
		expect(onchange).toHaveBeenCalledWith(gone, { id: gone, name: gone });
	});

	it('does not offer a typed id unless asked to', async () => {
		serve();
		render(ResourcePicker, { props: { kind: 'user', label: 'User' } });
		await fireEvent.focus(box());
		await fireEvent.input(box(), {
			target: { value: '00000000-0000-4000-8000-0000000000ff' }
		});
		await screen.findByText('Nothing found');
		expect(screen.queryByRole('button', { name: /Use id/ })).toBeNull();
	});
});
