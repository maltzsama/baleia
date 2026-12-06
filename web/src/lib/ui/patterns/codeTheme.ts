// The syntax styling shared by the read-only and embedded code surfaces
// (#1332). "Follow the app" keeps the AA-safe accessible palette (#1188); a
// pinned theme uses its own installed palette.
import type { Extension } from '@codemirror/state';
import { resolveTheme, type ThemeId } from '#lib/workbench/theme.js';
import { accessibleHighlight } from './codeHighlight';

export function codeTheme(id: ThemeId, appDark: boolean): Extension {
	return id === 'follow-app' ? accessibleHighlight : resolveTheme(id, appDark);
}

/** The theme for the editable workbench editor, which has its own AA check. */
export function editorThemeExtension(id: ThemeId, appDark: boolean): Extension {
	return resolveTheme(id, appDark);
}
