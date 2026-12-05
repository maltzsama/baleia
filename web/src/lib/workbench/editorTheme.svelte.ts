// The workbench syntax theme (#1188) as a shared, reactive choice (#1332): the
// editor and every read-only code surface read it, so a change in the profile
// reaches all of them without a reload. The choice is personal and per browser,
// like the results split (#395); the app's mode comes from the preferences store.
import { preferences } from '#lib/stores/preferences.svelte.js';
import { codeTheme, editorThemeExtension } from '#lib/ui/patterns/codeTheme.js';
import { DEFAULT_THEME, THEME_STORAGE_KEY, loadTheme, saveTheme, type ThemeId } from './theme';

class EditorTheme {
	themeId = $state<ThemeId>(DEFAULT_THEME);

	/** The installed theme for the editable workbench editor. */
	readonly editorExtension = $derived(editorThemeExtension(this.themeId, preferences.dark));

	/** The theme for read-only and embedded surfaces; AA-safe for "follow app". */
	readonly codeExtension = $derived(codeTheme(this.themeId, preferences.dark));

	constructor() {
		this.load();
		// Another tab can change the choice; follow its storage event so a
		// returning consumer sees it without a reload (the singleton would
		// otherwise keep the value it read at boot).
		if (typeof window !== 'undefined') {
			window.addEventListener('storage', (event) => {
				if (event.key === THEME_STORAGE_KEY) this.load();
			});
		}
	}

	/** Reads the stored choice again (first use, tests). */
	load(): void {
		this.themeId = loadTheme();
	}

	set(id: ThemeId): void {
		this.themeId = id;
		saveTheme(id);
	}
}

export const editorTheme = new EditorTheme();
