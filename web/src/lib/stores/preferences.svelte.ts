// Appearance and SQL editor preferences (#1274). They are personal, per
// browser choices, like the editor's syntax theme (#1188) and the results split
// (#395): the theme has to be known before anyone signs in, so nothing here
// waits for the account, and a second device keeps its own.
//
// Every stored value is checked on read; a missing, invalid or unreadable one
// is the default, and `reset()` forgets the choices.

export type ThemeChoice = 'light' | 'dark' | 'system';
/** Where `/` opens (#1213): the home page, or straight into the SQL editor. */
export type LandingChoice = 'home' | 'sql';

export const THEME_CHOICES: readonly ThemeChoice[] = ['system', 'light', 'dark'];
export const FONT_SIZES: readonly number[] = [11, 12, 13, 14, 16, 18, 20];
export const TAB_SIZES: readonly number[] = [2, 3, 4, 8];

export const DEFAULT_THEME: ThemeChoice = 'system';
export const DEFAULT_FONT_SIZE = 13;
export const DEFAULT_TAB_SIZE = 2;
export const DEFAULT_WRAP = false;
export const LANDING_CHOICES: readonly LandingChoice[] = ['home', 'sql'];
export const DEFAULT_LANDING: LandingChoice = 'home';

// `theme` is the key the app has always used, so existing choices stay.
const KEYS = {
	theme: 'theme',
	fontSize: 'baleia.editor.font-size',
	tabSize: 'baleia.editor.tab-size',
	wrap: 'baleia.editor.wrap',
	landing: 'baleia.landing'
} as const;

function read(key: string): string | null {
	try {
		return localStorage.getItem(key);
	} catch {
		return null;
	}
}

/** Whether storage took the value; when it did not, the choice applies until the page closes. */
function write(key: string, value: string | null): boolean {
	try {
		if (value === null) localStorage.removeItem(key);
		else localStorage.setItem(key, value);
		return true;
	} catch {
		return false;
	}
}

// A landing choice storage refused, kept for this page only. A key that is missing
// from storage that works is different: another tab reset it, and that means the default.
let sessionLanding: LandingChoice | null = null;

export function parseTheme(value: string | null): ThemeChoice {
	return value === 'light' || value === 'dark' || value === 'system' ? value : DEFAULT_THEME;
}

export function parseLanding(value: string | null): LandingChoice {
	return value === 'sql' || value === 'home' ? value : DEFAULT_LANDING;
}

/**
 * The landing choice, for the route that decides where `/` goes before anything
 * mounts: the stored one, and the one made in this session only when storage cannot
 * be read at all. A key that is simply missing (another tab reset the preferences)
 * means the default.
 */
export function readLanding(): LandingChoice {
	try {
		const stored = localStorage.getItem(KEYS.landing);
		return stored === null ? (sessionLanding ?? DEFAULT_LANDING) : parseLanding(stored);
	} catch {
		return preferences.landing;
	}
}

function parseChoice(value: string | null, allowed: readonly number[], fallback: number): number {
	const n = value === null ? NaN : Number(value);
	return allowed.includes(n) ? n : fallback;
}

const DARK_QUERY = '(prefers-color-scheme: dark)';

function systemPrefersDark(): boolean {
	return typeof matchMedia === 'function' && matchMedia(DARK_QUERY).matches;
}

class Preferences {
	theme = $state<ThemeChoice>(DEFAULT_THEME);
	fontSize = $state(DEFAULT_FONT_SIZE);
	tabSize = $state(DEFAULT_TAB_SIZE);
	wrap = $state(DEFAULT_WRAP);
	landing = $state<LandingChoice>(DEFAULT_LANDING);
	// What the operating system asks for now; it follows the system without a reload.
	systemDark = $state(false);

	/** The mode the app shows: the choice, or the system's when it is `system`. */
	readonly dark = $derived(this.theme === 'dark' || (this.theme === 'system' && this.systemDark));

	/** True when any choice differs from its default. */
	readonly changed = $derived(
		this.theme !== DEFAULT_THEME ||
			this.fontSize !== DEFAULT_FONT_SIZE ||
			this.tabSize !== DEFAULT_TAB_SIZE ||
			this.wrap !== DEFAULT_WRAP ||
			this.landing !== DEFAULT_LANDING
	);

	constructor() {
		this.load();
	}

	/** Reads the stored choices again (first use, tests). */
	load(): void {
		this.theme = parseTheme(read(KEYS.theme));
		this.fontSize = parseChoice(read(KEYS.fontSize), FONT_SIZES, DEFAULT_FONT_SIZE);
		this.tabSize = parseChoice(read(KEYS.tabSize), TAB_SIZES, DEFAULT_TAB_SIZE);
		this.wrap = read(KEYS.wrap) === '1';
		this.landing = parseLanding(read(KEYS.landing));
		this.systemDark = systemPrefersDark();
	}

	/**
	 * Follows the operating system's mode and puts the mode on the page. Call it
	 * once, from the root layout; the returned function stops it.
	 */
	start(): () => void {
		this.systemDark = systemPrefersDark();
		const query = typeof matchMedia === 'function' ? matchMedia(DARK_QUERY) : null;
		const onChange = (event: MediaQueryListEvent) => (this.systemDark = event.matches);
		query?.addEventListener('change', onChange);
		return () => query?.removeEventListener('change', onChange);
	}

	setTheme(choice: ThemeChoice): void {
		this.theme = choice;
		write(KEYS.theme, choice);
	}

	/** The header and login switch: flips the mode shown, as an explicit choice. */
	toggleDark(): void {
		this.setTheme(this.dark ? 'light' : 'dark');
	}

	setFontSize(size: number): void {
		this.fontSize = parseChoice(String(size), FONT_SIZES, DEFAULT_FONT_SIZE);
		write(KEYS.fontSize, String(this.fontSize));
	}

	setTabSize(size: number): void {
		this.tabSize = parseChoice(String(size), TAB_SIZES, DEFAULT_TAB_SIZE);
		write(KEYS.tabSize, String(this.tabSize));
	}

	setWrap(wrap: boolean): void {
		this.wrap = wrap;
		write(KEYS.wrap, wrap ? '1' : '0');
	}

	setLanding(choice: LandingChoice): void {
		this.landing = parseLanding(choice);
		sessionLanding = write(KEYS.landing, this.landing) ? null : this.landing;
	}

	/** Forgets every choice: the theme follows the system again. */
	reset(): void {
		for (const key of Object.values(KEYS)) write(key, null);
		this.theme = DEFAULT_THEME;
		this.fontSize = DEFAULT_FONT_SIZE;
		this.tabSize = DEFAULT_TAB_SIZE;
		this.wrap = DEFAULT_WRAP;
		this.landing = DEFAULT_LANDING;
		sessionLanding = null;
	}
}

export const preferences = new Preferences();

/** Puts the shown mode on the page body, where the stylesheet looks for it. */
export function applyMode(dark: boolean): void {
	document.body.classList.toggle('dark', dark);
	document.documentElement.style.colorScheme = dark ? 'dark' : 'light';
}
