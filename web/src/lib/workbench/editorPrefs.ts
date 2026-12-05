// The SQL editor's personal settings (#1274) as one CodeMirror extension, kept
// in a compartment so a change re-applies it without rebuilding the editor: the
// text, the selection and the undo history stay.
import { indentUnit } from '@codemirror/language';
import { EditorState, type Extension } from '@codemirror/state';
import { EditorView } from '@codemirror/view';

export type EditorSettings = { fontSize: number; tabSize: number; wrap: boolean };

export function editorSettings({ fontSize, tabSize, wrap }: EditorSettings): Extension {
	return [
		EditorState.tabSize.of(tabSize),
		// Tab inserts this much, so the width a tab shows and the width it types agree.
		indentUnit.of(' '.repeat(tabSize)),
		// On the editor element itself: it wins over the stylesheet's default size.
		EditorView.editorAttributes.of({ style: `font-size: ${fontSize}px` }),
		wrap ? EditorView.lineWrapping : []
	];
}
