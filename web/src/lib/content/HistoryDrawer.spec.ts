import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { delay } from 'msw';
import { describe, expect, it } from 'vitest';
import { http, server } from '../../test/server';
import HistoryDrawer from './HistoryDrawer.svelte';

// CodeMirror wraps highlighted SQL in token spans, so a whole line never sits in
// one text node; read the merged content instead of matching a single node.
function diffText(): string {
	return document.querySelector('.cm-mergeView')?.textContent ?? '';
}

const WS = '00000000-0000-0000-0000-000000000001';
const Q1 = '00000000-0000-0000-0000-0000000000a1';
const Q2 = '00000000-0000-0000-0000-0000000000a2';

function version(n: number, change: 'create' | 'update' = 'update') {
	return { version: n, change_kind: change, created_at: '2026-01-01T00:00:00Z' };
}

function detail(n: number, sql: string) {
	return { ...version(n), snapshot: { sql } };
}

type Handlers = {
	versions?: Record<string, number[] | 'fail'>;
	delays?: Record<string, number>;
	restores?: { query: string; version: number }[];
};

function serve({ versions = {}, delays = {}, restores = [] }: Handlers) {
	server.use(
		http.get('/workspaces/{id}/queries/{query_id}/versions', async ({ params, response }) => {
			const id = String(params.query_id);
			await delay(delays[id] ?? 0);
			const list = versions[id];
			if (list === 'fail') {
				return response(404).json({ code: 'not_found', message: 'gone' });
			}
			return response(200).json((list ?? []).map((n) => version(n)));
		}),
		http.get(
			'/workspaces/{id}/queries/{query_id}/versions/{version}',
			async ({ params, response }) => {
				const n = Number(params.version);
				await delay(delays[`${params.query_id}@${n}`] ?? 0);
				return response(200).json(
					detail(n, params.query_id === Q1 ? `SELECT ${n} -- q1` : `SELECT ${n} -- q2`)
				);
			}
		),
		http.post(
			'/workspaces/{id}/queries/{query_id}/versions/{version}/restore',
			({ params, response }) => {
				restores.push({ query: String(params.query_id), version: Number(params.version) });
				return response(200).json({} as never);
			}
		)
	);
	return restores;
}

const props = (entityId: string, canRestore = true) => ({
	open: true,
	kind: 'saved_query' as const,
	entityId,
	workspaceId: WS,
	canRestore
});

// #1224: nothing of the previous item survives a switch, and only the diff of
// the chosen version can be restored.
describe('history drawer (#1224)', () => {
	it("does not keep the previous item's versions when the next history fails", async () => {
		const restores = serve({ versions: { [Q1]: [2, 1], [Q2]: 'fail' } });
		const view = render(HistoryDrawer, { props: props(Q1) });
		expect(await screen.findByText(/v2 · update/)).toBeTruthy();
		await screen.findByRole('button', { name: 'Restore this version' });

		await view.rerender(props(Q2));

		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByText(/v2 · update/)).toBeNull();
		expect(screen.queryByRole('button', { name: 'Restore this version' })).toBeNull();
		expect(restores).toEqual([]);
	});

	it("ignores the previous item's late history", async () => {
		serve({ versions: { [Q1]: [5], [Q2]: [1] }, delays: { [Q1]: 250 } });
		const view = render(HistoryDrawer, { props: props(Q1) });
		await view.rerender(props(Q2));
		expect(await screen.findByText(/v1 · update/)).toBeTruthy();

		await new Promise((resolve) => setTimeout(resolve, 400));
		expect(screen.queryByText(/v5 · update/)).toBeNull();
		expect(screen.getByText(/v1 · update/)).toBeTruthy();
	});

	it('restores only the chosen version of the item on screen', async () => {
		const restores = serve({ versions: { [Q1]: [2, 1], [Q2]: [3, 2] } });
		const view = render(HistoryDrawer, { props: props(Q1) });
		await screen.findByText(/v2 · update/);
		await view.rerender(props(Q2));
		await screen.findByText(/v3 · update/);
		await waitFor(() =>
			expect(
				screen.getByRole<HTMLButtonElement>('button', { name: 'Restore this version' }).disabled
			).toBe(false)
		);

		await fireEvent.click(screen.getByRole('button', { name: 'Restore this version' }));
		await waitFor(() => expect(restores).toEqual([{ query: Q2, version: 3 }]));
	});

	it('keeps Restore off until the diff of the chosen version arrives, and drops a late older one', async () => {
		serve({
			versions: { [Q1]: [2, 1] },
			delays: { [`${Q1}@2`]: 300, [`${Q1}@1`]: 0 }
		});
		render(HistoryDrawer, { props: props(Q1) });
		// v2 is chosen first and is slow; the user clicks v1 meanwhile.
		await screen.findByText(/v1 · update/);
		await fireEvent.click(screen.getByText(/v1 · update/));
		await waitFor(() => expect(diffText()).toContain('SELECT 1 -- q1'));

		await new Promise((resolve) => setTimeout(resolve, 450));
		// The late v2 answer changed nothing: the diff on screen is still v1's.
		expect(diffText()).not.toContain('SELECT 2 -- q1');
		expect(
			screen.getByRole<HTMLButtonElement>('button', { name: 'Restore this version' }).disabled
		).toBe(false);
	});

	it('shows no Restore unless the server lets the user edit the item', async () => {
		serve({ versions: { [Q1]: [2, 1] } });
		render(HistoryDrawer, { props: props(Q1, false) });
		// The diff of v2 against v1 is on screen.
		await screen.findByText(/vs v1/);

		expect(screen.queryByRole('button', { name: 'Restore this version' })).toBeNull();
	});
});
