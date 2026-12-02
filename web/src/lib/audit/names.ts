import { resolveAudit } from './client';

/** The names the caller may see, by id; an id that is not here is unavailable. */
export type Names = {
	users: Record<string, string>;
	workspaces: Record<string, string>;
	connections: Record<string, string>;
	catalogs: Record<string, string>;
};

export type NameRequest = Partial<Record<keyof Names, (string | null | undefined)[]>>;

/** Whatever of the lists is empty is not asked for; an empty request is no request. */
export const noNames = (): Names => ({ users: {}, workspaces: {}, connections: {}, catalogs: {} });

const unique = (ids: (string | null | undefined)[] = []) => [
	...new Set(ids.filter((id): id is string => !!id))
];

/**
 * Names for a screenful of ids in one request (never one per row). The server
 * leaves out what the caller may not see or what no longer exists, so a missing
 * name is the safe fallback and never reveals anything.
 */
export async function resolveNames(request: NameRequest): Promise<Names> {
	const ask = {
		users: unique(request.users),
		workspaces: unique(request.workspaces),
		connections: unique(request.connections),
		catalogs: unique(request.catalogs)
	};
	if (Object.values(ask).every((ids) => ids.length === 0)) return noNames();
	const resolved = await resolveAudit(ask);
	const named = (group?: Record<string, { name: string }>) =>
		Object.fromEntries(Object.entries(group ?? {}).map(([id, value]) => [id, value.name]));
	return {
		users: named(resolved.users),
		workspaces: named(resolved.workspaces),
		connections: named(resolved.connections),
		catalogs: named(resolved.catalogs)
	};
}
