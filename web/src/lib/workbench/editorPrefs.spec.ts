import { history, undo } from '@codemirror/commands';
import { indentUnit } from '@codemirror/language';
import { Compartment, EditorSelection, EditorState } from '@codemirror/state';
import { EditorView } from '@codemirror/view';
import { afterEach, describe, expect, it } from 'vitest';
import { editorSettings } from './editorPrefs';

const views: EditorView[] = [];
afterEach(() => {
	while (views.length) views.pop()?.destroy();
});

function mount(settings = { fontSize: 13, tabSize: 2, wrap: false }) {
	const compartment = new Compartment();
	const view = new EditorView({
		state: EditorState.create({
			doc: 'SELECT 1',
			extensions: [history(), compartment.of(editorSettings(settings))]
		}),
		parent: document.body
	});
	views.push(view);
	return { view, compartment };
}

describe('editor settings (#1274)', () => {
	it('sets the tab size and what a tab types', () => {
		const { view } = mount({ fontSize: 13, tabSize: 8, wrap: false });
		expect(view.state.tabSize).toBe(8);
		expect(view.state.facet(indentUnit)).toBe('        ');
	});

	it('sets the font size on the editor', () => {
		const { view } = mount({ fontSize: 18, tabSize: 2, wrap: false });
		expect(view.dom.style.fontSize).toBe('18px');
	});

	it('wraps lines only when asked', () => {
		expect(mount().view.contentDOM.classList.contains('cm-lineWrapping')).toBe(false);
		expect(
			mount({ fontSize: 13, tabSize: 2, wrap: true }).view.contentDOM.classList.contains(
				'cm-lineWrapping'
			)
		).toBe(true);
	});

	it('applies a change without losing text, selection or undo history', () => {
		const { view, compartment } = mount();
		view.dispatch({ changes: { from: 8, insert: ' + 2' }, selection: EditorSelection.cursor(5) });
		const before = view.state.doc.toString();

		view.dispatch({
			effects: compartment.reconfigure(editorSettings({ fontSize: 20, tabSize: 4, wrap: true }))
		});

		expect(view.state.doc.toString()).toBe(before);
		expect(view.state.selection.main.head).toBe(5);
		expect(view.dom.style.fontSize).toBe('20px');
		expect(view.state.tabSize).toBe(4);
		expect(undo(view)).toBe(true);
		expect(view.state.doc.toString()).toBe('SELECT 1');
	});
});
