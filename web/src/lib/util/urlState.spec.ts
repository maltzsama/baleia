import { describe, expect, it } from 'vitest';
import { readUrlState, urlStateHref, type UrlSpec } from './urlState.svelte';

const spec = {
	tab: { param: 'tab', fallback: 'cluster', allowed: ['cluster', 'queries'] },
	q: { param: 'q', max: 10 },
	range: { param: 'range', fallback: '1h' }
} satisfies UrlSpec;

describe('readUrlState', () => {
	it('reads what the URL says', () => {
		expect(readUrlState(new URL('http://x/m?tab=queries&q=abc&range=7d'), spec)).toEqual({
			tab: 'queries',
			q: 'abc',
			range: '7d'
		});
	});

	it('falls back for what is missing, unknown or too long', () => {
		expect(readUrlState(new URL('http://x/m'), spec)).toEqual({
			tab: 'cluster',
			q: '',
			range: '1h'
		});
		expect(readUrlState(new URL('http://x/m?tab=evil&q=12345678901'), spec)).toEqual({
			tab: 'cluster',
			q: '',
			range: '1h'
		});
	});
});

describe('urlStateHref', () => {
	it('keeps the other parameters and the hash, and never writes a default', () => {
		const url = new URL('http://x/m?ws=w1&tab=queries&q=a#top');
		expect(urlStateHref(url, spec, { tab: 'cluster', q: 'b', range: '1h' })).toBe(
			'/m?ws=w1&q=b#top'
		);
	});

	it('leaves alone what the patch does not name', () => {
		const url = new URL('http://x/m?q=a&range=7d');
		expect(urlStateHref(url, spec, { tab: 'queries' })).toBe('/m?q=a&range=7d&tab=queries');
	});

	it('does not write a value the URL could not carry back', () => {
		const long = 'x'.repeat(11);
		expect(urlStateHref(new URL('http://x/m'), spec, { q: long })).toBe('/m');
		expect(urlStateHref(new URL('http://x/m'), spec, { tab: 'evil' })).toBe('/m');
	});

	it('removes an empty value', () => {
		expect(urlStateHref(new URL('http://x/m?q=a'), spec, { q: '' })).toBe('/m');
	});
});
