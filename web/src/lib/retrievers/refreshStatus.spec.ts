import { describe, expect, it } from 'vitest';
import { refreshStatus } from './refreshStatus';

describe('refreshStatus', () => {
	it.each(['running', 'finished', 'failed'])('keeps %s', (status) => {
		expect(refreshStatus(status)).toBe(status);
	});

	it.each([['cancelled'], [''], [null], [undefined]])('reads %j as unknown', (status) => {
		expect(refreshStatus(status)).toBe('unknown');
	});
});
