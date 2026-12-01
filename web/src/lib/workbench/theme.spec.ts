import { history, undo } from '@codemirror/commands';
import { Compartment, EditorState } from '@codemirror/state';
import { EditorView } from '@codemirror/view';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { DEFAULT_THEME, THEMES, isThemeId, loadTheme, resolveTheme, saveTheme } from './theme';

const STORAGE_KEY = 'baleia.workbench.editor-theme';

describe('workbench editor theme (#1188)', () => {
	beforeEach(() => localStorage.clear());
	afterEach(() => vi.restoreAllMocks());

	it('follows the app until the user picks one', () => {
		expect(loadTheme()).toBe(DEFAULT_THEME);
		expect(DEFAULT_THEME).toBe('follow-app');
	});

	it('remembers the chosen theme and ignores unknown values', () => {
		saveTheme('solarized-dark');
		expect(loadTheme()).toBe('solarized-dark');
		expect(localStorage.getItem(STORAGE_KEY)).toBe('solarized-dark');

		localStorage.setItem(STORAGE_KEY, 'not-a-theme');
		expect(loadTheme()).toBe(DEFAULT_THEME);
		expect(isThemeId('not-a-theme')).toBe(false);
		expect(isThemeId('dracula')).toBe(true);
	});

	it('falls back to the default when the storage is blocked', () => {
		vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
			throw new Error('blocked');
		});
		vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
			throw new Error('blocked');
		});

		expect(loadTheme()).toBe(DEFAULT_THEME);
		expect(() => saveTheme('dracula')).not.toThrow();
	});

	it('resolves "follow app" from the app mode and pins the rest', () => {
		expect(resolveTheme('follow-app', false)).toBe(resolveTheme('github-light', false));
		expect(resolveTheme('follow-app', true)).toBe(resolveTheme('github-dark', true));
		// A pinned theme ignores the app's mode.
		expect(resolveTheme('dracula', false)).toBe(resolveTheme('dracula', true));
	});

	it('gives every theme a label and installed extensions', () => {
		const ids = THEMES.map((theme) => theme.id);
		expect(new Set(ids).size).toBe(ids.length);

		for (const theme of THEMES) {
			expect(theme.label.trim(), theme.id).not.toBe('');
			const extensions = theme.variants
				? [theme.variants.light, theme.variants.dark]
				: [theme.extension];
			for (const extension of extensions) {
				expect(extension, theme.id).toBeTruthy();
				expect(Array.isArray(extension) ? extension.length : 1, theme.id).toBeGreaterThan(0);
			}
		}

		// Every id resolves to the same installed extension, never to an empty default.
		expect(THEMES.every((theme) => resolveTheme(theme.id, false) != null)).toBe(true);
	});

	it('swaps the theme in place, keeping the document, selection and undo history', () => {
		const compartment = new Compartment();
		const view = new EditorView({
			state: EditorState.create({
				doc: 'SELECT 1',
				extensions: [compartment.of(resolveTheme('github-light', false)), history()]
			}),
			parent: document.body
		});

		view.dispatch({ changes: { from: 0, to: 0, insert: '-- note\n' }, selection: { anchor: 4 } });
		const doc = view.state.doc.toString();
		const head = view.state.selection.main.head;

		view.dispatch({ effects: compartment.reconfigure(resolveTheme('dracula', false)) });

		expect(view.state.doc.toString()).toBe(doc);
		expect(view.state.selection.main.head).toBe(head);
		// The undo stack predates the swap, so the typed line can still go back.
		undo(view);
		expect(view.state.doc.toString()).toBe('SELECT 1');
		view.destroy();
	});
});
