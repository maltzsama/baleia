import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it, vi } from 'vitest';

// The script at the start of <body> (#1274) runs before the app: it must pick
// the same mode the preferences store will, so nothing flashes.
const script =
	/<script>([\s\S]*?)<\/script>/i.exec(readFileSync('src/app.html', 'utf8'))?.[1] ?? '';

function run(options: { stored?: string | 'throws'; systemDark?: boolean }) {
	vi.stubGlobal('localStorage', {
		getItem: () => {
			if (options.stored === 'throws') throw new Error('blocked');
			return options.stored ?? null;
		}
	});
	vi.stubGlobal('matchMedia', () => ({ matches: options.systemDark ?? false }));
	document.body.classList.remove('dark');
	new Function(script)();
	return document.body.classList.contains('dark');
}

describe('app.html theme script (#1274)', () => {
	afterEach(() => vi.unstubAllGlobals());

	it('has a script to run', () => expect(script).toContain('prefers-color-scheme'));

	it.each([
		['no choice on a dark system', undefined, true, true],
		['no choice on a light system', undefined, false, false],
		['system on a dark system', 'system', true, true],
		['an invalid choice on a dark system', 'sepia', true, true],
		['light on a dark system', 'light', true, false],
		['dark on a light system', 'dark', false, true],
		['blocked storage on a dark system', 'throws', true, true],
		['blocked storage on a light system', 'throws', false, false]
	] as const)('%s', (_name, stored, systemDark, dark) => {
		expect(run({ stored, systemDark })).toBe(dark);
	});
});
