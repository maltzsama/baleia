import { describe, expect, it } from 'vitest';
import { http, server } from '../../test/server';
import { resolveResources, searchResources } from './client';

const item = (id: string, name: string) => ({ id, name });

describe('lookup client', () => {
	it('searches by kind, text and cursor, and returns the next cursor', async () => {
		let seen: URL | undefined;
		server.use(
			http.get('/lookup/resources', ({ request, response }) => {
				seen = new URL(request.url);
				return response(200).json({
					data: [item('00000000-0000-4000-8000-000000000001', 'Ada')],
					next_cursor: 'c2'
				});
			})
		);
		const page = await searchResources('user', 'ad', 'c1');
		expect(seen?.searchParams.get('kind')).toBe('user');
		expect(seen?.searchParams.get('q')).toBe('ad');
		expect(seen?.searchParams.get('cursor')).toBe('c1');
		expect(page).toEqual({
			items: [item('00000000-0000-4000-8000-000000000001', 'Ada')],
			nextCursor: 'c2'
		});
	});

	it('leaves out an empty text and cursor', async () => {
		let seen: URL | undefined;
		server.use(
			http.get('/lookup/resources', ({ request, response }) => {
				seen = new URL(request.url);
				return response(200).json({ data: [] });
			})
		);
		const page = await searchResources('team', '');
		expect(seen?.searchParams.has('q')).toBe(false);
		expect(seen?.searchParams.has('cursor')).toBe(false);
		expect(page.nextCursor).toBeNull();
	});

	it('throws when the server refuses', async () => {
		server.use(
			http.get('/lookup/resources', ({ response }) =>
				response(403).json({ code: 'forbidden', message: 'only an administrator' })
			)
		);
		await expect(searchResources('team', '')).rejects.toThrow(
			'You do not have permission to do this.'
		);
	});

	it('resolves ids once each, 50 a call, and keys the answer by id', async () => {
		const calls: string[][] = [];
		server.use(
			http.get('/lookup/resources', ({ request, response }) => {
				const ids = new URL(request.url).searchParams.getAll('ids');
				calls.push(ids);
				return response(200).json({ data: ids.slice(0, 1).map((id) => item(id, `n-${id}`)) });
			})
		);
		const ids = Array.from(
			{ length: 51 },
			(_, i) => `00000000-0000-4000-8000-${String(i).padStart(12, '0')}`
		);
		const found = await resolveResources('team', [...ids, ids[0], '']);
		expect(calls.map((c) => c.length)).toEqual([50, 1]);
		expect(Object.keys(found)).toEqual([ids[0], ids[50]]);
		expect(found[ids[0]].name).toBe(`n-${ids[0]}`);
	});

	it('asks nothing for no ids', async () => {
		expect(await resolveResources('team', ['', ''])).toEqual({});
	});
});
