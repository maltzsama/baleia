import { describe, expect, it } from 'vitest';
import { formatInZone } from './zones';

describe('formatInZone', () => {
	it('shows one instant at the hour of each zone', () => {
		const instant = '2026-10-18T06:00:00Z';
		expect(formatInZone(instant, 'UTC', 'en')).toContain('6:00');
		expect(formatInZone(instant, 'America/Sao_Paulo', 'en')).toContain('3:00');
	});

	it('follows daylight saving: one local hour, two UTC offsets', () => {
		// 03:00 in New York is 08:00 UTC in winter and 07:00 UTC in summer.
		expect(formatInZone('2026-01-15T08:00:00Z', 'America/New_York', 'en')).toContain('3:00');
		expect(formatInZone('2026-07-15T07:00:00Z', 'America/New_York', 'en')).toContain('3:00');
	});

	it('falls back to UTC for a zone this browser does not know', () => {
		expect(formatInZone('2026-10-18T06:00:00Z', 'Mars/Olympus', 'en')).toContain('6:00');
	});
});
