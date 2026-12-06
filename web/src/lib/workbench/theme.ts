// Editor syntax themes (#1188). Every palette is a real, installed CodeMirror
// theme: no colors are defined here. The completion/signature-help popups keep
// the app's tokens (they are UI surfaces floating over the editor), so only
// the editor's surface and code colors follow the choice.
//
// The choice is a personal, per-browser preference like the results split
// (#395), set in the profile; a missing or blocked storage falls back to
// following the app's mode.
import type { Extension } from '@codemirror/state';
import { oneDark } from '@codemirror/theme-one-dark';
import { dracula } from '@uiw/codemirror-theme-dracula';
import { githubDark, githubLight } from '@uiw/codemirror-theme-github';
import { monokai } from '@uiw/codemirror-theme-monokai';
import { nord } from '@uiw/codemirror-theme-nord';
import { solarizedDark, solarizedLight } from '@uiw/codemirror-theme-solarized';
import { m } from '#lib/paraglide/messages.js';

export type ThemeId =
	| 'follow-app'
	| 'github-light'
	| 'github-dark'
	| 'one-dark'
	| 'dracula'
	| 'nord'
	| 'monokai'
	| 'solarized-light'
	| 'solarized-dark';

export type Theme = {
	id: ThemeId;
	get label(): string;
	/** The installed theme, for a theme that pins one side. */
	extension?: Extension;
	/** Both sides of the app's mode, for `follow-app`. */
	variants?: { light: Extension; dark: Extension };
};

export const THEME_STORAGE_KEY = 'baleia.workbench.editor-theme';
export const DEFAULT_THEME: ThemeId = 'follow-app';

export const THEMES: Theme[] = [
	{
		id: 'follow-app',
		variants: { light: githubLight, dark: githubDark },
		get label() {
			return m.workbench_theme_follow_app();
		}
	},
	{
		id: 'github-light',
		extension: githubLight,
		get label() {
			return m.workbench_theme_github_light();
		}
	},
	{
		id: 'github-dark',
		extension: githubDark,
		get label() {
			return m.workbench_theme_github_dark();
		}
	},
	{
		id: 'one-dark',
		extension: oneDark,
		get label() {
			return m.workbench_theme_one_dark();
		}
	},
	{
		id: 'dracula',
		extension: dracula,
		get label() {
			return m.workbench_theme_dracula();
		}
	},
	{
		id: 'nord',
		extension: nord,
		get label() {
			return m.workbench_theme_nord();
		}
	},
	{
		id: 'monokai',
		extension: monokai,
		get label() {
			return m.workbench_theme_monokai();
		}
	},
	{
		id: 'solarized-light',
		extension: solarizedLight,
		get label() {
			return m.workbench_theme_solarized_light();
		}
	},
	{
		id: 'solarized-dark',
		extension: solarizedDark,
		get label() {
			return m.workbench_theme_solarized_dark();
		}
	}
];

const BY_ID = new Map(THEMES.map((theme) => [theme.id, theme]));

export function isThemeId(value: string | null | undefined): value is ThemeId {
	return value != null && BY_ID.has(value as ThemeId);
}

/** The installed theme extensions for `id` under the app's current mode. */
export function resolveTheme(id: ThemeId, appDark: boolean): Extension {
	const theme = BY_ID.get(id) ?? BY_ID.get(DEFAULT_THEME)!;
	if (theme.variants) return appDark ? theme.variants.dark : theme.variants.light;
	return theme.extension ?? [];
}

export function loadTheme(): ThemeId {
	try {
		const stored = localStorage.getItem(THEME_STORAGE_KEY);
		return isThemeId(stored) ? stored : DEFAULT_THEME;
	} catch {
		return DEFAULT_THEME;
	}
}

export function saveTheme(id: ThemeId): void {
	try {
		localStorage.setItem(THEME_STORAGE_KEY, id);
	} catch {
		// Storage blocked (private window): the choice just is not remembered.
	}
}
