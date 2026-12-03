// Search and type filter of the connection list (#1259).
import type { CatalogConnection } from './api';

/** The address a connection dials: its host, or the url it was given. */
export function connectionAddress(connection: CatalogConnection): string {
	const config = connection.config ?? {};
	return [config.host, config.url, connection.url].filter(Boolean).join(' ');
}

/**
 * Whether a connection matches a search typed by a person: every word must
 * appear in its name, its type (kind or the provider's label) or its address,
 * in any case.
 */
export function matchesConnection(
	connection: CatalogConnection,
	query: string,
	typeLabel: string | undefined
): boolean {
	const words = query.toLowerCase().split(/\s+/).filter(Boolean);
	if (words.length === 0) return true;
	const haystack = [
		connection.name,
		connection.type,
		typeLabel ?? '',
		connectionAddress(connection)
	]
		.join(' ')
		.toLowerCase();
	return words.every((word) => haystack.includes(word));
}

/** The connections a search and a type filter leave, in their order. */
export function filterConnections(
	connections: CatalogConnection[],
	query: string,
	type: string,
	typeLabel: (kind: string) => string | undefined
): CatalogConnection[] {
	return connections.filter(
		(connection) =>
			(!type || connection.type === type) &&
			matchesConnection(connection, query, typeLabel(connection.type))
	);
}
