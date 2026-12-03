// The names behind a workload rule's ids (#1257), so the list says "Team: Data"
// and not "Team: 3f9a1c2e". One request per kind, never one per rule.
import { resolveResources, type LookupItem, type LookupKind } from '$lib/lookup/client';
import type { WorkloadRule, WorkloadRuleMatch } from './admin';

/** The match field that holds an id of each kind a picker serves. */
export const MATCH_KINDS = {
	workspace_id: 'workspace',
	team_id: 'team',
	user_id: 'user',
	agent_id: 'agent',
	engine_id: 'engine',
	saved_query_id: 'saved_query'
} as const satisfies Record<string, LookupKind>;

export type MatchIdField = keyof typeof MATCH_KINDS;

/**
 * What was found, by kind. A kind that is missing here could not be asked (the
 * request failed), which is not the same as an id that is gone: only a kind that
 * was asked can say an id no longer exists.
 */
export type RuleNames = Partial<Record<LookupKind, Record<string, LookupItem>>>;

export function referencedIds(rules: WorkloadRule[]): Partial<Record<LookupKind, string[]>> {
	const out: Partial<Record<LookupKind, string[]>> = {};
	for (const rule of rules) {
		for (const field of Object.keys(MATCH_KINDS) as MatchIdField[]) {
			const id = rule.match[field];
			if (!id) continue;
			const kind = MATCH_KINDS[field];
			(out[kind] ??= []).push(id);
		}
	}
	return out;
}

export async function resolveRuleNames(rules: WorkloadRule[]): Promise<RuleNames> {
	const asked = Object.entries(referencedIds(rules)) as [LookupKind, string[]][];
	const answers = await Promise.allSettled(asked.map(([kind, ids]) => resolveResources(kind, ids)));
	const names: RuleNames = {};
	asked.forEach(([kind], i) => {
		const answer = answers[i];
		if (answer.status === 'fulfilled') names[kind] = answer.value;
	});
	return names;
}

export type NamedMatch = { field: MatchIdField; id: string; name: string | null; known: boolean };

/**
 * The id fields a match sets, each with its name. `known` is false when the kind
 * was not resolved, so the caller falls back to the id instead of calling it gone.
 */
export function namedMatch(match: WorkloadRuleMatch, names: RuleNames): NamedMatch[] {
	const out: NamedMatch[] = [];
	for (const field of Object.keys(MATCH_KINDS) as MatchIdField[]) {
		const id = match[field];
		if (!id) continue;
		const resolved = names[MATCH_KINDS[field]];
		out.push({ field, id, name: resolved?.[id]?.name ?? null, known: resolved !== undefined });
	}
	return out;
}
