import { describe, expect, it } from 'vitest';
import { http, server } from '../../test/server';
import { noNames, resolveNames } from './names';

const A = '00000000-0000-0000-0000-0000000000a1';
const B = '00000000-0000-0000-0000-0000000000a2';

// #1251: names come in one batch, without duplicates, and an empty ask asks nothing.
describe('resolveNames', () => {
	it('asks once for every id, without duplicates or empty ones', async () => {
		const asked: Record<string, string[]>[] = [];
		server.use(
			http.post('/audit/resolve', async ({ request, response }) => {
				asked.push((await request.json()) as Record<string, string[]>);
				return response(200).json({ users: { [A]: { name: 'Ada' } } });
			})
		);

		const names = await resolveNames({ users: [A, A, null, undefined, B], catalogs: [B] });

		expect(asked).toEqual([{ users: [A, B], workspaces: [], connections: [], catalogs: [B] }]);
		expect(names.users).toEqual({ [A]: 'Ada' });
		expect(names.catalogs).toEqual({});
	});

	it('does not ask when there is nothing to name', async () => {
		let asked = 0;
		server.use(
			http.post('/audit/resolve', ({ response }) => {
				asked++;
				return response(200).json({});
			})
		);

		expect(await resolveNames({ users: [null, undefined], catalogs: [] })).toEqual(noNames());
		expect(asked).toBe(0);
	});
});
