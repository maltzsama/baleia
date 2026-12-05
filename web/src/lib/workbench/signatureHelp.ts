// Function signature help (#790): with the cursor inside a function call, show
// the engine's signature for that function. The catalog is the same runtime one
// the completion reads; it is loaded on demand and cached.
import { StateEffect, StateField, type Extension } from '@codemirror/state';
import { EditorView, showTooltip } from '@codemirror/view';
import { m } from '#lib/paraglide/messages.js';
import { loadBindingFunctions } from '#lib/engines/client.js';
import { usesHashComments } from './sqlingo';
import type { CompletionScope } from './sqlCompletion';

/** The innermost function call around the cursor, and its 0-based argument. */
export type CallContext = { name: string; argIndex: number };

const isWord = (ch: string) => /[\w$]/.test(ch);

// A word before `name (` that opens a table context, not a call: `INSERT INTO
// count (` names columns, it does not call `count`.
const TABLE_CONTEXT = new Set(['INTO', 'FROM', 'JOIN', 'TABLE', 'COPY', 'REFERENCES', 'UPDATE']);

// `$$` or `$tag$`: PostgreSQL dollar-quoted strings (#1184).
const DOLLAR_QUOTE = /\$\$|\$[A-Za-z_][A-Za-z0-9_]*\$/y;

/** Mask strings and comments while preserving offsets and line breaks. `#`
 *  opens a line comment only for the dialects that say so (#1184), and a
 *  dollar-quoted string is masked like any other string. */
function maskIgnored(doc: string, dialect?: string | null): string {
	const chars = doc.split('');
	const hashComment = usesHashComments(dialect);
	let quote = '';
	let dollar = '';
	let lineComment = false;
	let blockComment = false;
	for (let i = 0; i < chars.length; i++) {
		const current = chars[i];
		const next = chars[i + 1];
		if (lineComment) {
			if (current === '\n' || current === '\r') lineComment = false;
			else chars[i] = ' ';
			continue;
		}
		if (blockComment) {
			if (current === '*' && next === '/') {
				chars[i] = ' ';
				chars[++i] = ' ';
				blockComment = false;
			} else if (current !== '\n' && current !== '\r') {
				chars[i] = ' ';
			}
			continue;
		}
		if (dollar) {
			if (doc.startsWith(dollar, i)) {
				for (let k = 0; k < dollar.length; k++) chars[i + k] = ' ';
				i += dollar.length - 1;
				dollar = '';
			} else if (current !== '\n' && current !== '\r') {
				chars[i] = ' ';
			}
			continue;
		}
		if (quote) {
			if (current === quote && next === quote) {
				chars[i] = ' ';
				chars[++i] = ' ';
			} else if (current === quote) {
				chars[i] = ' ';
				quote = '';
			} else if (current !== '\n' && current !== '\r') {
				chars[i] = ' ';
			}
			continue;
		}
		if (current === '$') {
			DOLLAR_QUOTE.lastIndex = i;
			const tag = DOLLAR_QUOTE.exec(doc);
			if (tag) {
				dollar = tag[0];
				for (let k = 0; k < dollar.length; k++) chars[i + k] = ' ';
				i += dollar.length - 1;
				continue;
			}
		}
		if ((current === '-' && next === '-') || (current === '#' && hashComment)) {
			chars[i] = ' ';
			if (current === '-') chars[++i] = ' ';
			lineComment = true;
		} else if (current === '/' && next === '*') {
			chars[i] = ' ';
			chars[++i] = ' ';
			blockComment = true;
		} else if (current === "'" || current === '"' || current === '`') {
			chars[i] = ' ';
			quote = current;
		}
	}
	return chars.join('');
}

/** The word ending at `end` (exclusive), or "" when there is not one. */
function wordBefore(doc: string, end: number): string {
	let i = end - 1;
	while (i >= 0 && /\s/.test(doc[i])) i--;
	const stop = i + 1;
	while (i >= 0 && isWord(doc[i])) i--;
	return doc.slice(i + 1, stop);
}

/**
 * callAt returns the innermost function call containing `pos` and the argument
 * the cursor is in, or null. Strings and comments are masked before scanning,
 * so punctuation in them cannot create a false function call; the dialect says
 * whether `#` opens a comment (#1184).
 */
export function callAt(doc: string, pos: number, dialect?: string | null): CallContext | null {
	doc = maskIgnored(doc, dialect);
	let depth = 0;
	for (let i = pos - 1; i >= 0; i--) {
		const ch = doc[i];
		if (ch === ')') {
			depth++;
		} else if (ch === '(') {
			if (depth > 0) {
				depth--;
				continue;
			}
			let j = i - 1;
			while (j >= 0 && /\s/.test(doc[j])) j--;
			const end = j + 1;
			while (j >= 0 && isWord(doc[j])) j--;
			const name = doc.slice(j + 1, end);
			if (!name || TABLE_CONTEXT.has(wordBefore(doc, j + 1).toUpperCase())) return null;
			let argIndex = 0;
			let inner = 0;
			for (let k = i + 1; k < pos; k++) {
				const c = doc[k];
				if (c === '(') inner++;
				else if (c === ')') inner--;
				else if (c === ',' && inner === 0) argIndex++;
			}
			return { name, argIndex };
		}
	}
	return null;
}

type Help = {
	name: string;
	signature: string;
	argIndex: number;
	pos: number;
	/** The dialect the call was found in, so a later edit masks the same way. */
	dialect: string;
} | null;

const setHelp = StateEffect.define<Help>();

const helpField = StateField.define<Help>({
	create: () => null,
	update(value, tr) {
		for (const effect of tr.effects) if (effect.is(setHelp)) return effect.value;
		if (!value || (!tr.docChanged && !tr.selection)) return value;
		// Keep the help while the cursor stays in the same call, updating the
		// argument and position; clear it when the call is left.
		const pos = tr.state.selection.main.head;
		const ctx = callAt(tr.state.doc.toString(), pos, value.dialect);
		if (!ctx || ctx.name.toLowerCase() !== value.name.toLowerCase()) return null;
		return { ...value, argIndex: ctx.argIndex, pos };
	}
});

/** The signature-help extension; `scope` reads the active tab's target. */
export function signatureHelp(scope: () => CompletionScope | null): Extension {
	let seq = 0;

	const listener = EditorView.updateListener.of((update) => {
		if (!update.docChanged && !update.selectionSet) return;
		// Bump first: any edit or move invalidates an in-flight lookup, including
		// one that leaves the call.
		const ticket = ++seq;
		const view = update.view;
		const pos = update.state.selection.main.head;
		const current = scope();
		const ctx = callAt(update.state.doc.toString(), pos, current?.dialect);
		if (!ctx) {
			if (view.state.field(helpField)) view.dispatch({ effects: setHelp.of(null) });
			return;
		}
		if (!current?.workspaceId) return;
		void loadBindingFunctions(current.workspaceId, current.catalogId, current.bindingId)
			.then((refs) => {
				if (!view.dom.isConnected || ticket !== seq) return; // a newer edit or destroy superseded this
				const fn = refs?.find((row) => row.name.toLowerCase() === ctx.name.toLowerCase());
				if (!fn?.signature) {
					if (view.state.field(helpField)) view.dispatch({ effects: setHelp.of(null) });
					return;
				}
				if (view.state.selection.main.head !== pos) return;
				view.dispatch({
					effects: setHelp.of({
						name: ctx.name,
						signature: fn.signature,
						argIndex: ctx.argIndex,
						pos,
						dialect: current.dialect
					})
				});
			})
			.catch(() => {
				// Signature help is optional; a failed function lookup should not
				// create an unhandled rejection or disturb the editor.
				if (view.dom.isConnected && ticket === seq && view.state.field(helpField)) {
					view.dispatch({ effects: setHelp.of(null) });
				}
			});
	});

	const tooltip = showTooltip.computeN([helpField], (state) => {
		const help = state.field(helpField);
		if (!help) return [];
		return [
			{
				pos: help.pos,
				above: true,
				arrow: false,
				create: () => {
					const dom = document.createElement('div');
					dom.className = 'cm-signature-help';
					const sig = document.createElement('span');
					sig.className = 'cm-signature-help-text';
					sig.textContent = help.signature;
					const arg = document.createElement('span');
					arg.className = 'cm-signature-help-arg';
					arg.textContent = m.workbench_signature_help_arg({ n: help.argIndex + 1 });
					dom.append(sig, arg);
					return { dom };
				}
			}
		];
	});

	return [helpField, listener, tooltip];
}
