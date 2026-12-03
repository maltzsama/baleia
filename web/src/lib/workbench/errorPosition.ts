// Where an engine error is in the editor (#1204). The engine reports a 1-based
// line and column inside the statement it ran; the tab holds the whole script.
// Nothing here guesses: when the statement cannot be found in the text that was
// run, or the position does not fall inside it, there is no location.

/** A range of the tab's document. */
export type DocRange = { from: number; to: number };

/**
 * The UTF-16 offset of a 1-based line and column inside `sql`. The column counts
 * characters, as engines do, so an astral character is one column. A column just
 * past the end of the text is allowed: it is where a statement that stops too
 * early went wrong. Anything else outside the text is null.
 */
export function offsetInStatement(sql: string, line: number, column: number): number | null {
	if (!Number.isInteger(line) || !Number.isInteger(column) || line < 1 || column < 1) return null;
	let offset = 0;
	for (let current = 1; current < line; current++) {
		const next = sql.indexOf('\n', offset);
		if (next < 0) return null;
		offset = next + 1;
	}
	for (let remaining = column - 1; remaining > 0; remaining--) {
		if (offset >= sql.length || sql[offset] === '\n') return null;
		offset += (sql.codePointAt(offset) ?? 0) > 0xffff ? 2 : 1;
	}
	return offset;
}

const WORD = /[\p{L}\p{N}_$]/u;

function charAt(text: string, at: number): string {
	return String.fromCodePoint(text.codePointAt(at) ?? 0);
}

/**
 * The end of the token that starts at `from`: a quoted identifier, or a name
 * with its dots (`schema.table`), and one character for anything else. Never
 * empty unless `from` is at the end of the text.
 */
export function tokenEnd(text: string, from: number): number {
	if (from >= text.length) return from;
	const first = text[from];
	if (first === '"' || first === '`') {
		const close = text.indexOf(first, from + 1);
		if (close >= 0) return close + 1;
	}
	let end = from;
	while (end < text.length) {
		const ch = charAt(text, end);
		const dotInName = ch === '.' && end > from && WORD.test(charAt(text, end + 1));
		if (!WORD.test(ch) && !dotInName) break;
		end += ch.length;
	}
	return end > from ? end : from + charAt(text, from).length;
}

export type LocateInput = {
	/** What was sent to run: the tab's text, a selection or one statement, trimmed. */
	submitted: string;
	/** Where `submitted` starts in the tab's document. */
	docFrom: number;
	/** The statements of `submitted`, as offsets into it, in order. */
	spans: { start: number; end: number }[];
	/** The failed statement's 1-based position and the SQL the engine ran for it. */
	position: number;
	sql: string;
	/** The engine's position inside `sql`. */
	line: number;
	column: number;
};

/**
 * The range in the tab's document of the token an engine error points at, or
 * null when it cannot be told reliably: no such statement, SQL that is not in
 * the text that was run (Baleia rewrote it, or the script split differently), or
 * a position outside the statement.
 */
export function locateError(input: LocateInput, doc: string): DocRange | null {
	const span = input.spans[input.position - 1];
	if (!span || !input.sql) return null;
	const inSpan = input.submitted.slice(span.start, span.end).indexOf(input.sql);
	if (inSpan < 0) return null;
	const within = offsetInStatement(input.sql, input.line, input.column);
	if (within === null) return null;
	const start = input.docFrom + span.start + inSpan;
	const at = start + within;
	if (at < 0 || at > doc.length) return null;
	// A position at the end of the statement (it stopped too early) marks the last
	// character of that statement, so it is visible and stays inside what ran, even
	// when the tab goes on after it.
	if (within >= input.sql.length) {
		const end = start + input.sql.trimEnd().length;
		if (end <= start || end > doc.length) return null;
		const lowSurrogate = doc.charCodeAt(end - 1) >= 0xdc00 && doc.charCodeAt(end - 1) <= 0xdfff;
		return { from: lowSurrogate && end - 2 >= start ? end - 2 : end - 1, to: end };
	}
	return { from: at, to: start + tokenEnd(input.sql, within) };
}
