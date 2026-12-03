import { EditorState } from '@codemirror/state';
import { describe, expect, it } from 'vitest';
import { currentErrorMark, errorMarkExtension, setErrorMark } from './errorMark';

const mark = { from: 7, to: 14, message: 'Column regionn cannot be resolved' };

function start(doc = 'SELECT regionn FROM t') {
	return EditorState.create({ doc, extensions: errorMarkExtension });
}

describe('error mark', () => {
	it('starts without a mark and holds the one it is given', () => {
		const state = start();
		expect(currentErrorMark(state)).toBeNull();
		expect(currentErrorMark(state.update({ effects: setErrorMark.of(mark) }).state)).toEqual(mark);
	});

	it('is cleared by any edit of the document', () => {
		const marked = start().update({ effects: setErrorMark.of(mark) }).state;
		const edited = marked.update({ changes: { from: 0, insert: ' ' } }).state;
		expect(currentErrorMark(edited)).toBeNull();
	});

	it('survives a change of selection, which does not edit', () => {
		const marked = start().update({ effects: setErrorMark.of(mark) }).state;
		const moved = marked.update({ selection: { anchor: 3 } }).state;
		expect(currentErrorMark(moved)).toEqual(mark);
	});

	// Switching tabs replaces the text: the old tab's mark must not stay over
	// another tab's text, and the tab being opened gets its own.
	it('drops the mark when the document is swapped without one', () => {
		const marked = start().update({ effects: setErrorMark.of(mark) }).state;
		const other = marked.update({
			changes: { from: 0, to: marked.doc.length, insert: 'SELECT 2' }
		}).state;
		expect(currentErrorMark(other)).toBeNull();
	});

	it('restores the mark of the tab being opened in the same swap', () => {
		const marked = start().update({ effects: setErrorMark.of(mark) }).state;
		const other = { from: 7, to: 8, message: 'other' };
		const swapped = marked.update({
			changes: { from: 0, to: marked.doc.length, insert: 'SELECT 2' },
			effects: setErrorMark.of(other)
		}).state;
		expect(currentErrorMark(swapped)).toEqual(other);
	});

	it('can be cleared on purpose', () => {
		const marked = start().update({ effects: setErrorMark.of(mark) }).state;
		expect(currentErrorMark(marked.update({ effects: setErrorMark.of(null) }).state)).toBeNull();
	});
});
