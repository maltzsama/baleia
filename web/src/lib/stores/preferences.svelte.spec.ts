import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
	DEFAULT_FONT_SIZE,
	DEFAULT_TAB_SIZE,
	applyMode,
	parseLanding,
	parseTheme,
	preferences,
	readLanding
} from './preferences.svelte';

// A controllable `prefers-color-scheme: dark`.
function mockSystem(initial: boolean) {
	let matches = initial;
	const listeners = new Set<(event: MediaQueryListEvent) => void>();
	vi.stubGlobal(
		'matchMedia',
		vi.fn(() => ({
			get matches() {
				return matches;
			},
			addEventListener: (_: string, fn: (event: MediaQueryListEvent) => void) => listeners.add(fn),
			removeEventListener: (_: string, fn: (event: MediaQueryListEvent) => void) =>
				listeners.delete(fn)
		}))
	);
	return {
		set(next: boolean) {
			matches = next;
			for (const fn of listeners) fn({ matches: next } as MediaQueryListEvent);
		},
		listeners: () => listeners.size
	};
}

describe('preferences (#1274)', () => {
	beforeEach(() => {
		localStorage.clear();
	});
	afterEach(() => {
		vi.unstubAllGlobals();
		preferences.reset();
	});

	it('is System with the default editor on first use', () => {
		mockSystem(false);
		preferences.load();
		expect(preferences.theme).toBe('system');
		expect(preferences.dark).toBe(false);
		expect(preferences.fontSize).toBe(DEFAULT_FONT_SIZE);
		expect(preferences.tabSize).toBe(DEFAULT_TAB_SIZE);
		expect(preferences.wrap).toBe(false);
		expect(preferences.changed).toBe(false);
	});

	it('follows the operating system on first use', () => {
		mockSystem(true);
		preferences.load();
		expect(preferences.dark).toBe(true);
	});

	it.each([
		['dark', true],
		['light', false]
	])('keeps an existing %s choice whatever the system says', (stored, dark) => {
		mockSystem(!dark);
		localStorage.setItem('theme', stored);
		preferences.load();
		expect(preferences.theme).toBe(stored);
		expect(preferences.dark).toBe(dark);
	});

	it('uses the defaults for invalid stored values', () => {
		mockSystem(false);
		localStorage.setItem('theme', 'sepia');
		localStorage.setItem('baleia.editor.font-size', '999');
		localStorage.setItem('baleia.editor.tab-size', 'wide');
		localStorage.setItem('baleia.editor.wrap', 'maybe');
		preferences.load();
		expect(preferences.theme).toBe('system');
		expect(preferences.fontSize).toBe(DEFAULT_FONT_SIZE);
		expect(preferences.tabSize).toBe(DEFAULT_TAB_SIZE);
		expect(preferences.wrap).toBe(false);
	});

	it('uses the defaults when storage cannot be read', () => {
		mockSystem(false);
		vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
			throw new Error('blocked');
		});
		preferences.load();
		expect(preferences.theme).toBe('system');
		expect(preferences.fontSize).toBe(DEFAULT_FONT_SIZE);
		vi.restoreAllMocks();
	});

	it('still applies a choice when storage cannot be written', () => {
		mockSystem(false);
		vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
			throw new Error('blocked');
		});
		preferences.setTheme('dark');
		expect(preferences.dark).toBe(true);
		vi.restoreAllMocks();
	});

	it('follows changes of the system without a reload, only in System mode', () => {
		const system = mockSystem(false);
		preferences.load();
		const stop = preferences.start();
		expect(system.listeners()).toBe(1);

		system.set(true);
		expect(preferences.dark).toBe(true);
		system.set(false);
		expect(preferences.dark).toBe(false);

		preferences.setTheme('light');
		system.set(true);
		expect(preferences.dark).toBe(false);

		stop();
		expect(system.listeners()).toBe(0);
	});

	it('remembers each choice and checks it', () => {
		mockSystem(false);
		preferences.setTheme('dark');
		preferences.setFontSize(16);
		preferences.setTabSize(8);
		preferences.setWrap(true);
		expect(localStorage.getItem('theme')).toBe('dark');
		expect(localStorage.getItem('baleia.editor.font-size')).toBe('16');
		expect(localStorage.getItem('baleia.editor.tab-size')).toBe('8');
		expect(localStorage.getItem('baleia.editor.wrap')).toBe('1');
		expect(preferences.changed).toBe(true);

		preferences.setFontSize(999);
		expect(preferences.fontSize).toBe(DEFAULT_FONT_SIZE);

		preferences.load();
		expect(preferences.theme).toBe('dark');
		expect(preferences.tabSize).toBe(8);
		expect(preferences.wrap).toBe(true);
	});

	it('flips the mode that is shown, as an explicit choice', () => {
		mockSystem(true);
		preferences.load();
		expect(preferences.dark).toBe(true);
		preferences.toggleDark();
		expect(preferences.theme).toBe('light');
		expect(preferences.dark).toBe(false);
		preferences.toggleDark();
		expect(preferences.theme).toBe('dark');
	});

	it('resets every choice and forgets what was stored', () => {
		mockSystem(false);
		preferences.setTheme('dark');
		preferences.setFontSize(18);
		preferences.setWrap(true);

		preferences.reset();

		expect(preferences.theme).toBe('system');
		expect(preferences.fontSize).toBe(DEFAULT_FONT_SIZE);
		expect(preferences.wrap).toBe(false);
		expect(localStorage.getItem('theme')).toBeNull();
		expect(localStorage.getItem('baleia.editor.font-size')).toBeNull();
		expect(preferences.changed).toBe(false);
	});

	it('parses a theme choice', () => {
		expect(parseTheme('dark')).toBe('dark');
		expect(parseTheme(null)).toBe('system');
		expect(parseTheme('x')).toBe('system');
	});

	it('puts the mode on the page', () => {
		applyMode(true);
		expect(document.body.classList.contains('dark')).toBe(true);
		expect(document.documentElement.style.colorScheme).toBe('dark');
		applyMode(false);
		expect(document.body.classList.contains('dark')).toBe(false);
		expect(document.documentElement.style.colorScheme).toBe('light');
	});
});

// #1213: where `/` opens is this browser's choice, like the rest.
describe('landing choice (#1213)', () => {
	beforeEach(() => localStorage.clear());
	afterEach(() => preferences.reset());

	it('opens the SQL editor unless the browser chose the home page', () => {
		expect(readLanding()).toBe('sql');
		preferences.setLanding('home');
		expect(readLanding()).toBe('home');
		expect(localStorage.getItem('baleia.landing')).toBe('home');
		expect(preferences.changed).toBe(true);
	});

	it('takes any other stored value as the SQL editor, and reset forgets the choice', () => {
		expect(parseLanding('dashboard')).toBe('sql');
		expect(parseLanding(null)).toBe('sql');
		preferences.setLanding('home');
		preferences.reset();
		expect(preferences.landing).toBe('sql');
		expect(readLanding()).toBe('sql');
	});

	it('survives a blocked store: the choice applies until the page closes', () => {
		const original = Storage.prototype.getItem;
		Storage.prototype.getItem = () => {
			throw new Error('blocked');
		};
		try {
			expect(readLanding()).toBe('sql');
		} finally {
			Storage.prototype.getItem = original;
		}
	});

	it('answers with the choice made in this session when storage is blocked', () => {
		const set = Storage.prototype.setItem;
		const get = Storage.prototype.getItem;
		Storage.prototype.setItem = () => {
			throw new Error('blocked');
		};
		Storage.prototype.getItem = () => {
			throw new Error('blocked');
		};
		try {
			preferences.setLanding('home');
			expect(readLanding()).toBe('home');
		} finally {
			Storage.prototype.setItem = set;
			Storage.prototype.getItem = get;
		}
	});

	it('goes back to the SQL editor when another tab reset the preferences', () => {
		preferences.setLanding('home');
		localStorage.removeItem('baleia.landing');
		expect(readLanding()).toBe('sql');
	});

	it('keeps the choice of this page when storage refuses to save it but still reads', () => {
		const set = Storage.prototype.setItem;
		Storage.prototype.setItem = () => {
			throw new Error('full');
		};
		try {
			preferences.setLanding('home');
		} finally {
			Storage.prototype.setItem = set;
		}
		expect(readLanding()).toBe('home');
		// A choice that was stored and then reset elsewhere is the default again.
		preferences.setLanding('home');
		localStorage.removeItem('baleia.landing');
		expect(readLanding()).toBe('sql');
	});
});
