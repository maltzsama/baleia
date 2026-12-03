// The mark an engine error leaves in the editor (#1204): an underline on the
// token the engine pointed at, with the engine's message as its tooltip. It
// lives in the editor state, so it follows the document it was made for:
//   - any change to the document clears it, except the one that carries a mark
//     of its own (switching tabs swaps the whole text and restores that tab's),
//   - so it never shows over another tab's text or over text that was edited.
import { StateEffect, StateField } from '@codemirror/state';
import { Decoration, EditorView, type DecorationSet } from '@codemirror/view';

export type ErrorMark = { from: number; to: number; message: string };

/** Sets the mark (or clears it with null). Sent with a document swap, it wins over the clear. */
export const setErrorMark = StateEffect.define<ErrorMark | null>();

const errorMarkField = StateField.define<ErrorMark | null>({
	create: () => null,
	update(value, tr) {
		let next = tr.docChanged ? null : value;
		for (const effect of tr.effects) if (effect.is(setErrorMark)) next = effect.value;
		return next;
	},
	provide: (field) =>
		EditorView.decorations.from(field, (mark): DecorationSet => {
			if (!mark || mark.to <= mark.from) return Decoration.none;
			return Decoration.set([
				Decoration.mark({
					class: 'cm-engine-error',
					attributes: { title: mark.message }
				}).range(mark.from, mark.to)
			]);
		})
});

const errorMarkTheme = EditorView.baseTheme({
	'.cm-engine-error': {
		textDecoration: 'underline wavy #dc2626',
		textUnderlineOffset: '3px',
		backgroundColor: 'rgba(220, 38, 38, 0.12)'
	}
});

/** The extension to add to the editor; read the current mark with `currentErrorMark`. */
export const errorMarkExtension = [errorMarkField, errorMarkTheme];

export function currentErrorMark(state: import('@codemirror/state').EditorState): ErrorMark | null {
	return state.field(errorMarkField, false) ?? null;
}
