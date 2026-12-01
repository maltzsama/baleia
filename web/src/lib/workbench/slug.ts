// Query slugs derived from a name (#1185). The API accepts
// `^[a-z][a-z0-9_]{0,62}$`, so a name written only in CJK, Cyrillic, Arabic or
// another script NFKD does not decompose would otherwise yield no slug at all.

/** The shape the API enforces for `SavedQuery.slug`. */
export const SLUG_PATTERN = /^[a-z][a-z0-9_]{0,62}$/;

/** FNV-1a in base36: a short, stable suffix for names no ASCII rule can read. */
function stableSuffix(value: string): string {
	let hash = 0x811c9dc5;
	for (const char of value) {
		hash ^= char.codePointAt(0) ?? 0;
		hash = Math.imul(hash, 0x01000193) >>> 0;
	}
	return hash.toString(36);
}

/** A usable slug for `name`: its ASCII form when it has one, else a generated
 *  one that is stable for the same name, so a non-Latin name never leaves the
 *  save dialog without a slug. */
export function slugify(name: string): string {
	const base = name
		.toLowerCase()
		.normalize('NFKD')
		// Accents decompose into a base letter plus a mark; the mark is not part
		// of the ASCII slug, so drop it instead of turning it into an underscore.
		.replace(/\p{M}/gu, '')
		.replace(/[^a-z0-9]+/g, '_')
		.replace(/^_+|_+$/g, '')
		.slice(0, 63);
	const derived = base || `q_${stableSuffix(name.trim().toLowerCase())}`;
	return (/^[a-z]/.test(derived) ? derived : `q_${derived}`).slice(0, 63);
}
