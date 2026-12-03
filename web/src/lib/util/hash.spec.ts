import { describe, expect, it } from 'vitest';
import { hashText } from './hash';

describe('hashText', () => {
	it('is the same for the same text and differs when the text changes', () => {
		expect(hashText('SELECT 1')).toBe(hashText('SELECT 1'));
		expect(hashText('SELECT 1')).not.toBe(hashText('SELECT 2'));
		expect(hashText('SELECT 1')).not.toBe(hashText('SELECT 1 '));
	});

	it('hashes the empty text and large text to a short string', () => {
		expect(hashText('')).toMatch(/^[0-9a-z]+$/);
		expect(hashText('x'.repeat(1 << 20)).length).toBeLessThan(16);
	});
});
