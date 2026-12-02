import { describe, expect, it } from 'vitest';
import { createLatest } from './latest';

describe('createLatest', () => {
	it('keeps only the newest request current', () => {
		const latest = createLatest();
		const first = latest.begin();
		const second = latest.begin();
		expect(first()).toBe(false);
		expect(second()).toBe(true);
	});

	it('makes every request stale on cancel', () => {
		const latest = createLatest();
		const current = latest.begin();
		latest.cancel();
		expect(current()).toBe(false);
	});
});
