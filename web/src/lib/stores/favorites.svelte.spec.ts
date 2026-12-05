import { HttpResponse, delay } from 'msw';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { authStore } from './auth.svelte';
import { favorites, type Favorite } from './favorites.svelte';
import { http, server } from '../../test/server';
import { makeMe } from '../../test/factories';

const W1 = '00000000-0000-0000-0000-0000000000a1';
const W2 = '00000000-0000-0000-0000-0000000000a2';
const Q1 = '00000000-0000-0000-0000-0000000000b1';
const T1 = '00000000-0000-0000-0000-0000000000b2';

function favorite(overrides: Partial<Favorite> = {}): Favorite {
	return {
		kind: 'saved_query',
		resource_id: Q1,
		name: 'Revenue',
		created_at: '2026-01-01T00:00:00Z',
		...overrides
	};
}

function serveList(byWorkspace: Record<string, Favorite[]>) {
	server.use(
		http.get('/workspaces/{id}/favorites', ({ params, response }) =>
			response(200).json({ data: byWorkspace[params.id as string] ?? [] })
		)
	);
}

describe('favorites store (#1213)', () => {
	beforeEach(() => authStore.set(makeMe()));
	afterEach(() => favorites.clear());

	it('reads the workspace once and answers for it', async () => {
		serveList({ [W1]: [favorite()] });
		favorites.ensure(W1);
		expect(favorites.status(W1)).toBe('loading');
		await favorites.load(W1);
		expect(favorites.status(W1)).toBe('ready');
		expect(favorites.list(W1).map((item) => item.name)).toEqual(['Revenue']);
		expect(favorites.has(W1, 'saved_query', Q1)).toBe(true);
		expect(favorites.has(W1, 'table', Q1)).toBe(false);
	});

	it('never shows one workspace the items of another, not even for a moment', async () => {
		serveList({ [W1]: [favorite()], [W2]: [] });
		await favorites.load(W1);
		expect(favorites.list(W2)).toEqual([]);
		expect(favorites.has(W2, 'saved_query', Q1)).toBe(false);
		expect(favorites.status(W2)).toBe('idle');
		void favorites.load(W2);
		expect(favorites.list(W1)).toEqual([]);
	});

	it('drops an answer that arrives after the person moved to another workspace', async () => {
		server.use(
			http.get('/workspaces/{id}/favorites', async ({ params, response }) => {
				if (params.id === W1) await delay(50);
				return response(200).json({ data: params.id === W1 ? [favorite()] : [] });
			})
		);
		const slow = favorites.load(W1);
		await favorites.load(W2);
		await slow;
		expect(favorites.list(W2)).toEqual([]);
		expect(favorites.list(W1)).toEqual([]);
		expect(favorites.status(W2)).toBe('ready');
	});

	it('starts from nothing when another person signs in', async () => {
		serveList({ [W1]: [favorite()] });
		await favorites.load(W1);
		authStore.set(makeMe({ id: '00000000-0000-0000-0000-0000000000ff' }));
		expect(favorites.list(W1)).toEqual([]);
		expect(favorites.status(W1)).toBe('idle');
	});

	it('adds at the front and removes, one request per click', async () => {
		serveList({ [W1]: [] });
		await favorites.load(W1);
		let puts = 0;
		server.use(
			http.put('/workspaces/{id}/favorites/{kind}/{resource_id}', ({ params, response }) => {
				puts++;
				return response(200).json(
					favorite({ kind: 'table', resource_id: params.resource_id as string, name: 'orders' })
				);
			}),
			http.delete(
				'/workspaces/{id}/favorites/{kind}/{resource_id}',
				() => new HttpResponse(null, { status: 204 })
			)
		);
		const first = favorites.add(W1, 'table', T1);
		expect(favorites.pending(W1, 'table', T1)).toBe(true);
		await favorites.add(W1, 'table', T1); // a second click while the first is in flight
		expect(await first).toEqual({});
		expect(puts).toBe(1);
		expect(favorites.has(W1, 'table', T1)).toBe(true);
		expect(favorites.pending(W1, 'table', T1)).toBe(false);

		expect(await favorites.remove(W1, 'table', T1)).toEqual({});
		expect(favorites.has(W1, 'table', T1)).toBe(false);
	});

	it('says why it failed and changes nothing', async () => {
		serveList({ [W1]: [favorite()] });
		await favorites.load(W1);
		server.use(
			http.delete('/workspaces/{id}/favorites/{kind}/{resource_id}', () =>
				HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
			),
			http.put('/workspaces/{id}/favorites/{kind}/{resource_id}', () =>
				HttpResponse.json({ code: 'resource_exhausted', message: 'full' }, { status: 422 })
			)
		);
		expect((await favorites.remove(W1, 'saved_query', Q1)).error).toBeTruthy();
		expect(favorites.has(W1, 'saved_query', Q1)).toBe(true);
		const added = await favorites.add(W1, 'table', T1);
		expect(added.error).toBeTruthy();
		expect(favorites.has(W1, 'table', T1)).toBe(false);
		expect(favorites.pending(W1, 'table', T1)).toBe(false);
	});

	it('reports a failed read, keeps nothing and reads again on request', async () => {
		let calls = 0;
		server.use(
			http.get('/workspaces/{id}/favorites', ({ response }) => {
				calls++;
				if (calls === 1)
					return HttpResponse.json({ code: 'internal', message: 'x' }, { status: 500 });
				return response(200).json({ data: [favorite()] });
			})
		);
		await favorites.load(W1);
		expect(favorites.status(W1)).toBe('error');
		expect(favorites.error(W1)).not.toBe('');
		// ensure does not loop on a failure; an explicit load tries again.
		favorites.ensure(W1);
		expect(calls).toBe(1);
		await favorites.load(W1);
		expect(favorites.status(W1)).toBe('ready');
		expect(favorites.list(W1)).toHaveLength(1);
	});

	it('drops an add that answers after the person left the workspace and came back', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.get('/workspaces/{id}/favorites', ({ params, response }) =>
				response(200).json({
					data: params.id === W1 ? [favorite({ kind: 'table', resource_id: T1 })] : []
				})
			),
			http.put('/workspaces/{id}/favorites/{kind}/{resource_id}', async ({ response }) => {
				await gate;
				return response(200).json(favorite({ kind: 'table', resource_id: T1, name: 'orders' }));
			}),
			http.delete(
				'/workspaces/{id}/favorites/{kind}/{resource_id}',
				() => new HttpResponse(null, { status: 204 })
			)
		);
		await favorites.load(W1);
		await favorites.remove(W1, 'table', T1);
		const late = favorites.add(W1, 'table', T1);
		await favorites.load(W2);
		await favorites.load(W1);
		await favorites.remove(W1, 'table', T1);
		expect(favorites.has(W1, 'table', T1)).toBe(false);
		release();
		await late;
		// The answer to the first visit's add must not bring the removed item back.
		expect(favorites.has(W1, 'table', T1)).toBe(false);
	});
});
