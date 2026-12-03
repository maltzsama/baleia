// The cost routing threshold is a byte count the engine's EXPLAIN estimate is
// compared with (#550). People read it in binary units, so the form shows and
// takes GiB and the like; the arithmetic is exact (BigInt), never a float, so
// a value typed or stored in bytes comes back the same (#1258).

export const THRESHOLD_UNITS = [
	{ id: 'B', factor: 1n },
	{ id: 'KiB', factor: 1024n },
	{ id: 'MiB', factor: 1024n ** 2n },
	{ id: 'GiB', factor: 1024n ** 3n },
	{ id: 'TiB', factor: 1024n ** 4n }
] as const;

export type ThresholdUnit = (typeof THRESHOLD_UNITS)[number]['id'];

const factorOf = (unit: ThresholdUnit): bigint =>
	THRESHOLD_UNITS.find((u) => u.id === unit)?.factor ?? 1n;

/** The largest unit that holds the byte count exactly, so nothing is rounded for display. */
export function splitBytes(bytes: number): { value: string; unit: ThresholdUnit } {
	const exact = BigInt(bytes);
	for (const unit of [...THRESHOLD_UNITS].reverse()) {
		if (exact % unit.factor === 0n) return { value: String(exact / unit.factor), unit: unit.id };
	}
	return { value: String(exact), unit: 'B' };
}

export type ParsedThreshold =
	{ ok: true; bytes: number } | { ok: false; reason: 'invalid' | 'fraction' | 'too_large' };

/**
 * Turns "10" of GiB into bytes. A decimal is fine while it makes a whole number
 * of bytes ("1.5" GiB); one that does not is refused, not rounded. The result
 * must stay an integer a JSON number carries exactly.
 */
export function parseThreshold(text: string, unit: ThresholdUnit): ParsedThreshold {
	const match = /^(\d+)(?:\.(\d+))?$/.exec(text.trim());
	if (!match) return { ok: false, reason: 'invalid' };
	const fraction = match[2] ?? '';
	const scaled = BigInt(match[1] + fraction) * factorOf(unit);
	const divisor = 10n ** BigInt(fraction.length);
	if (scaled % divisor !== 0n) return { ok: false, reason: 'fraction' };
	const bytes = scaled / divisor;
	if (bytes < 1n) return { ok: false, reason: 'invalid' };
	if (bytes > BigInt(Number.MAX_SAFE_INTEGER)) return { ok: false, reason: 'too_large' };
	return { ok: true, bytes: Number(bytes) };
}
