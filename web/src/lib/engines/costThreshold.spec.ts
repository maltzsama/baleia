import { describe, expect, it } from 'vitest';
import { parseThreshold, splitBytes } from './costThreshold';

describe('cost threshold units', () => {
	it.each([
		[10737418240, '10', 'GiB'],
		[1024, '1', 'KiB'],
		[1536, '1536', 'B'],
		[1610612736, '1536', 'MiB'],
		[1, '1', 'B'],
		[Number.MAX_SAFE_INTEGER, String(Number.MAX_SAFE_INTEGER), 'B'],
		[3 * 1024 ** 4, '3', 'TiB']
	])('shows %d bytes as %s %s', (bytes, value, unit) => {
		expect(splitBytes(bytes)).toEqual({ value, unit });
	});

	it.each([
		['10', 'GiB', 10737418240],
		['1.5', 'GiB', 1610612736],
		['0.5', 'KiB', 512],
		['1', 'B', 1],
		[' 2 ', 'MiB', 2097152],
		['9007199254740991', 'B', Number.MAX_SAFE_INTEGER]
	] as const)('reads %s %s as %d bytes, exactly', (text, unit, bytes) => {
		expect(parseThreshold(text, unit)).toEqual({ ok: true, bytes });
	});

	it('refuses a decimal that is not a whole number of bytes instead of rounding it', () => {
		expect(parseThreshold('0.3', 'KiB')).toEqual({ ok: false, reason: 'fraction' });
		expect(parseThreshold('1.5', 'B')).toEqual({ ok: false, reason: 'fraction' });
	});

	it.each([
		['', 'B', 'invalid'],
		['abc', 'B', 'invalid'],
		['-1', 'B', 'invalid'],
		['0', 'GiB', 'invalid'],
		['0.0', 'GiB', 'invalid'],
		['1e3', 'B', 'invalid'],
		['1,5', 'GiB', 'invalid'],
		['9007199254740992', 'B', 'too_large'],
		['9000', 'TiB', 'too_large']
	] as const)('refuses %j in %s as %s', (text, unit, reason) => {
		expect(parseThreshold(text, unit)).toEqual({ ok: false, reason });
	});

	it('round-trips what it shows', () => {
		for (const bytes of [1, 1023, 1024, 1025, 10737418240, 5497558138881]) {
			const { value, unit } = splitBytes(bytes);
			expect(parseThreshold(value, unit)).toEqual({ ok: true, bytes });
		}
	});
});
