import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { editor } from '#lib/stores/editor.svelte.js';
import { http, server } from '../../test/server';
import { makeTableSnapshot } from '../../test/factories';
import TableSnapshots from './TableSnapshots.svelte';

const goto = vi.hoisted(() => vi.fn());
vi.mock('$app/navigation', () => ({ goto }));

const WS = '00000000-0000-0000-0000-000000000001';
const TABLE = '00000000-0000-0000-0000-0000000000d1';
const OTHER = '00000000-0000-0000-0000-0000000000d2';
const BINDING = '00000000-0000-0000-0000-0000000000b1';
const MAX_ID = '9223372036854775807'; // past 2^53: a number would round it

function props(overrides: Record<string, unknown> = {}) {
	return { workspaceId: WS, tableId: TABLE, tableName: 'orders', bindingId: BINDING, ...overrides };
}

const snapshots = [
	makeTableSnapshot({
		snapshot_id: MAX_ID,
		current: true,
		operation: 'append',
		refs: [
			{ name: 'main', type: 'branch' },
			{ name: 'v1', type: 'tag' }
		],
		summary: {
			'added-data-files': '3',
			'total-data-files': '1200',
			'total-files-size': String(5 * 1024 * 1024),
			'changed-partition-count': '2'
		}
	}),
	makeTableSnapshot({
		snapshot_id: '42',
		operation: 'overwrite',
		committed_at: '2025-12-01T00:00:00Z'
	})
];

describe('TableSnapshots (#1215)', () => {
	beforeEach(() => {
		goto.mockReset();
		editor.tabs.splice(1);
	});

	it('lists the snapshots newest first with their id, operation, refs and summary', async () => {
		let url = new URL('http://localhost');
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ request, response }) => {
				url = new URL(request.url);
				return response(200).json({ data: snapshots, next_cursor: null, binding_id: BINDING });
			})
		);
		render(TableSnapshots, { props: props() });

		// The 64-bit id arrives and shows whole.
		expect(await screen.findByText(MAX_ID)).toBeTruthy();
		expect(screen.getByText('42')).toBeTruthy();
		expect(screen.getByText('Current')).toBeTruthy();
		expect(screen.getByText('Branch main')).toBeTruthy();
		expect(screen.getByText('Tag v1')).toBeTruthy();
		expect(screen.getByText('append')).toBeTruthy();
		expect(screen.getByText('overwrite')).toBeTruthy();
		expect(screen.getByText('5.0 MiB')).toBeTruthy();
		expect(screen.getByText('1,200')).toBeTruthy();
		expect(url.searchParams.get('binding_id')).toBe(BINDING);
		expect(url.searchParams.get('limit')).toBe('25');
	});

	it('waits for the binding before it reads anything', async () => {
		let reads = 0;
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ response }) => {
				reads++;
				return response(200).json({ data: snapshots, next_cursor: null });
			})
		);
		const view = render(TableSnapshots, { props: props({ current: false }) });
		expect(await screen.findByRole('status', { name: 'Loading the snapshots' })).toBeTruthy();
		expect(reads).toBe(0);
		await view.rerender(props({ current: true }));
		expect(await screen.findByText('42')).toBeTruthy();
		expect(reads).toBe(1);
	});

	it('pages, and keeps what it has when a page fails', async () => {
		const cursors: (string | null)[] = [];
		let failNext = false;
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ request, response }) => {
				const cursor = new URL(request.url).searchParams.get('cursor');
				cursors.push(cursor);
				if (cursor && failNext)
					return HttpResponse.json({ code: 'internal', message: 'x' }, { status: 500 });
				return cursor
					? response(200).json({ data: [snapshots[1]], next_cursor: null })
					: response(200).json({ data: [snapshots[0]], next_cursor: 'next-1' });
			})
		);
		render(TableSnapshots, { props: props() });
		await screen.findByText(MAX_ID);

		failNext = true;
		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		expect((await screen.findByRole('alert')).textContent).toContain(
			'Could not load more snapshots'
		);
		expect(screen.getByText(MAX_ID)).toBeTruthy();

		failNext = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		expect(await screen.findByText('42')).toBeTruthy();
		expect(screen.getByText(MAX_ID)).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull();
		expect(cursors).toEqual([null, 'next-1', 'next-1']);
	});

	it('says so for a table that is not supported and for one the engine denies', async () => {
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ response }) =>
				response(422).json({ code: 'not_supported', message: 'only Iceberg', errors: [] })
			)
		);
		const first = render(TableSnapshots, { props: props() });
		expect(await screen.findByText('Snapshots are not available for this table')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Open query' })).toBeNull();
		first.unmount();

		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ response }) =>
				response(422).json({ code: 'permission_denied', message: 'denied', errors: [] })
			)
		);
		render(TableSnapshots, { props: props() });
		expect(await screen.findByText("You cannot read this table's snapshots")).toBeTruthy();
		expect(screen.queryByText('Snapshots are not available for this table')).toBeNull();
	});

	it('offers a retry after a failure and explains a table with no snapshot', async () => {
		let mode: 'fail' | 'empty' = 'fail';
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ response }) =>
				mode === 'fail'
					? HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
					: response(200).json({ data: [], next_cursor: null })
			)
		);
		render(TableSnapshots, { props: props() });
		expect(await screen.findByText('Could not load the snapshots')).toBeTruthy();
		mode = 'empty';
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(await screen.findByText('No snapshots yet')).toBeTruthy();
	});

	it('opens an editable time-travel query in the workbench without running it', async () => {
		let asked = new URL('http://localhost');
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ response }) =>
				response(200).json({ data: snapshots, next_cursor: null })
			),
			http.get(
				'/workspaces/{id}/metadata/tables/{table_id}/snapshots/{snapshot_id}/query',
				({ request, response }) => {
					asked = new URL(request.url);
					return response(200).json({
						snapshot_id: MAX_ID,
						sql: `SELECT *\nFROM "lake"."sales"."orders" FOR VERSION AS OF ${MAX_ID}`,
						binding_id: BINDING
					});
				}
			)
		);
		render(TableSnapshots, { props: props() });
		await screen.findByText(MAX_ID);
		const before = editor.tabs.length;

		await fireEvent.click(screen.getAllByRole('button', { name: 'Open query' })[0]);
		await waitFor(() => expect(goto).toHaveBeenCalled());

		expect(asked.pathname).toContain(`/snapshots/${MAX_ID}/query`);
		expect(asked.searchParams.get('binding_id')).toBe(BINDING);
		expect(editor.tabs).toHaveLength(before + 1);
		const tab = editor.tabs.at(-1);
		expect(tab?.sql).toBe(`SELECT *\nFROM "lake"."sales"."orders" FOR VERSION AS OF ${MAX_ID}`);
		expect(tab?.bindingId).toBe(BINDING);
		expect(tab?.name).toBe(`orders @ ${MAX_ID}`);
		// Never submitted: the tab holds the SQL and no run (an unmocked POST would fail the test).
		expect(tab?.runStatus).toBe('');
		expect(tab?.executionId).toBe('');
	});

	it('says when the snapshot expired after the list was read, and opens nothing', async () => {
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ response }) =>
				response(200).json({ data: snapshots, next_cursor: null })
			),
			http.get(
				'/workspaces/{id}/metadata/tables/{table_id}/snapshots/{snapshot_id}/query',
				({ response }) => response(404).json({ code: 'snapshot_expired', message: 'gone' })
			)
		);
		render(TableSnapshots, { props: props() });
		await screen.findByText(MAX_ID);
		const before = editor.tabs.length;

		await fireEvent.click(screen.getAllByRole('button', { name: 'Open query' })[1]);
		const alert = await screen.findByRole('alert');
		expect(alert.textContent).toContain('Snapshot expired');
		expect(alert.textContent).toContain('after the list was loaded');
		expect(editor.tabs).toHaveLength(before);
		expect(goto).not.toHaveBeenCalled();
	});

	it('drops an open that was still in flight when the binding changed', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}/snapshots', ({ response }) =>
				response(200).json({ data: snapshots, next_cursor: null })
			),
			http.get(
				'/workspaces/{id}/metadata/tables/{table_id}/snapshots/{snapshot_id}/query',
				async ({ response }) => {
					await gate;
					return response(200).json({ snapshot_id: MAX_ID, sql: 'SELECT 1', binding_id: BINDING });
				}
			)
		);
		const view = render(TableSnapshots, { props: props() });
		await screen.findByText(MAX_ID);
		const before = editor.tabs.length;

		await fireEvent.click(screen.getAllByRole('button', { name: 'Open query' })[0]);
		// The detail of another binding is still loading: the list waits for it.
		await view.rerender(props({ current: false }));
		release();
		await new Promise((resolve) => setTimeout(resolve, 50));

		expect(editor.tabs).toHaveLength(before);
		expect(goto).not.toHaveBeenCalled();
	});

	it("never shows another table's snapshots while the next one loads", async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get(
				'/workspaces/{id}/metadata/tables/{table_id}/snapshots',
				async ({ params, response }) => {
					if (params.table_id === OTHER) await gate;
					return response(200).json({
						data: [makeTableSnapshot({ snapshot_id: params.table_id === OTHER ? '222' : '111' })],
						next_cursor: null
					});
				}
			)
		);
		const view = render(TableSnapshots, { props: props() });
		await screen.findByText('111');

		await view.rerender(props({ tableId: OTHER }));
		await waitFor(() => expect(screen.queryByText('111')).toBeNull());
		release();
		expect(await screen.findByText('222')).toBeTruthy();
		expect(screen.queryByText('111')).toBeNull();
	});
});
