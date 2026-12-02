import { describe, expect, it } from 'vitest';
import { withParams } from './urlParams';

describe('withParams', () => {
	it('sets a parameter and keeps the path, the other parameters and the hash', () => {
		const url = new URL('http://localhost/engines/1?ws=w1&tab=overview#top');
		expect(withParams(url, { tab: 'catalogs' })).toBe('/engines/1?ws=w1&tab=catalogs#top');
	});

	it('adds a parameter that was not there', () => {
		expect(withParams(new URL('http://localhost/a?ws=w1'), { tab: 'x' })).toBe('/a?ws=w1&tab=x');
	});

	it.each([[''], [null], [undefined]])('removes a parameter set to %j', (value) => {
		expect(withParams(new URL('http://localhost/a?ws=w1&tab=x'), { tab: value })).toBe('/a?ws=w1');
	});

	it('returns just the path when nothing is left', () => {
		expect(withParams(new URL('http://localhost/a?tab=x'), { tab: null })).toBe('/a');
	});

	it('does not change the URL it is given', () => {
		const url = new URL('http://localhost/a?tab=x');
		withParams(url, { tab: 'y' });
		expect(url.search).toBe('?tab=x');
	});
});
