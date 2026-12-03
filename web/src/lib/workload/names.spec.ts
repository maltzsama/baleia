import { describe, expect, it } from 'vitest';
import { http, server } from '../../test/server';
import type { WorkloadRule } from './admin';
import { namedMatch, referencedIds, resolveRuleNames } from './names';

const T1 = '00000000-0000-4000-8000-000000000001';
const T2 = '00000000-0000-4000-8000-000000000002';
const U1 = '00000000-0000-4000-8000-000000000003';

const rule = (match: WorkloadRule['match']): WorkloadRule => ({
	id: crypto.randomUUID(),
	position: 1,
	enabled: true,
	match,
	class: 'heavy',
	weight: 1,
	created_at: '2026-01-01T00:00:00Z',
	updated_at: '2026-01-01T00:00:00Z'
});

describe('workload rule names', () => {
	it('collects the ids of each kind, from every rule', () => {
		const ids = referencedIds([
			rule({ team_id: T1 }),
			rule({ team_id: T2, user_id: U1 }),
			rule({})
		]);
		expect(ids).toEqual({ team: [T1, T2], user: [U1] });
	});

	it('asks once per kind and says a missing id is gone', async () => {
		const asked: string[] = [];
		server.use(
			http.get('/lookup/resources', ({ request, response }) => {
				const url = new URL(request.url);
				asked.push(url.searchParams.get('kind') ?? '');
				return response(200).json({ data: [{ id: T1, name: 'Data' }] });
			})
		);
		const rules = [rule({ team_id: T1 }), rule({ team_id: T2 }), rule({ user_id: U1 })];
		const names = await resolveRuleNames(rules);
		expect(asked.sort()).toEqual(['team', 'user']);
		expect(namedMatch(rules[0].match, names)).toEqual([
			{ field: 'team_id', id: T1, name: 'Data', known: true }
		]);
		expect(namedMatch(rules[1].match, names)).toEqual([
			{ field: 'team_id', id: T2, name: null, known: true }
		]);
	});

	it('does not call an id gone when its kind could not be asked', async () => {
		server.use(
			http.get('/lookup/resources', ({ request, response }) =>
				new URL(request.url).searchParams.get('kind') === 'team'
					? response(403).json({ code: 'forbidden', message: 'no' })
					: response(200).json({ data: [{ id: U1, name: 'Ada' }] })
			)
		);
		const rules = [rule({ team_id: T1, user_id: U1 })];
		const names = await resolveRuleNames(rules);
		expect(namedMatch(rules[0].match, names)).toEqual([
			{ field: 'team_id', id: T1, name: null, known: false },
			{ field: 'user_id', id: U1, name: 'Ada', known: true }
		]);
	});

	it('asks nothing for rules that name nothing', async () => {
		expect(await resolveRuleNames([rule({ origin: 'editor' })])).toEqual({});
	});

	it('does not call a new id gone while its own lookup is pending', async () => {
		server.use(
			http.get('/lookup/resources', ({ response }) =>
				response(200).json({ data: [{ id: T1, name: 'Data' }] })
			)
		);
		const before = [rule({ team_id: T1 })];
		const names = await resolveRuleNames(before);
		// Rule B names another team; the names are still those of the old list.
		const added = rule({ team_id: T2 });
		expect(namedMatch(added.match, names)).toEqual([
			{ field: 'team_id', id: T2, name: null, known: false }
		]);
	});
});
