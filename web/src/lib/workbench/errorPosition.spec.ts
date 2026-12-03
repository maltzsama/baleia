import { describe, expect, it } from 'vitest';
import { locateError, offsetInStatement, tokenEnd, type LocateInput } from './errorPosition';

describe('offsetInStatement', () => {
	it.each([
		['the first character', 'SELECT 1', 1, 1, 0],
		['later on the first line', 'SELECT 1', 1, 8, 7],
		['the start of the second line', 'SELECT a,\n  b', 2, 1, 10],
		['inside the second line', 'SELECT a,\n  regionn', 2, 3, 12],
		['just past the end', 'SELECT', 1, 7, 6],
		// An astral character is one column and two UTF-16 units.
		['after an astral character', "SELECT '😀', x", 1, 12, 12]
	])('finds %s', (_, sql, line, column, expected) => {
		expect(offsetInStatement(sql, line, column)).toBe(expected);
	});

	it.each([
		['a line that does not exist', 'SELECT 1', 2, 1],
		['a column past the end of the line', 'SELECT 1\nFROM t', 1, 20],
		['a column past the end of the text', 'SELECT', 1, 8],
		['line zero', 'SELECT', 0, 1],
		['column zero', 'SELECT', 1, 0],
		['a fractional line', 'SELECT', 1.5, 1]
	])('reports nothing for %s', (_, sql, line, column) => {
		expect(offsetInStatement(sql, line, column)).toBeNull();
	});
});

describe('tokenEnd', () => {
	it.each([
		['a word', 'SELECT regionn FROM t', 7, 14],
		['a qualified name', 'SELECT t.regionn FROM t', 7, 16],
		['a quoted identifier', 'SELECT "my col" FROM t', 7, 15],
		['an accented name', 'SELECT região FROM t', 7, 13],
		['a number', 'SELECT 42, 1', 7, 9]
	])('ends %s', (_, text, from, end) => {
		expect(tokenEnd(text, from)).toBe(end);
	});

	it('takes one character when it is not a name', () => {
		expect(tokenEnd('SELECT ,', 7)).toBe(8);
		// A dot that does not join two names is not part of the token.
		expect(tokenEnd('SELECT a. FROM t', 7)).toBe(8);
	});

	it('is empty only at the end of the text', () => {
		expect(tokenEnd('SELECT', 6)).toBe(6);
	});
});

describe('locateError', () => {
	function input(overrides: Partial<LocateInput> = {}): LocateInput {
		return {
			submitted: 'SELECT 1;\nSELECT regionn\nFROM t',
			docFrom: 0,
			spans: [
				{ start: 0, end: 9 },
				{ start: 9, end: 31 }
			],
			position: 2,
			sql: 'SELECT regionn\nFROM t',
			line: 1,
			column: 8,
			...overrides
		};
	}
	const doc = 'SELECT 1;\nSELECT regionn\nFROM t';

	it('marks the token in a later statement of a script', () => {
		const range = locateError(input(), doc);
		expect(range).toEqual({ from: 17, to: 24 });
		expect(doc.slice(range!.from, range!.to)).toBe('regionn');
	});

	it('marks a token on a later line of the statement', () => {
		const range = locateError(input({ line: 2, column: 6 }), doc);
		expect(doc.slice(range!.from, range!.to)).toBe('t');
	});

	it('marks the first statement', () => {
		const range = locateError(input({ position: 1, sql: 'SELECT 1;', line: 1, column: 8 }), doc);
		expect(doc.slice(range!.from, range!.to)).toBe('1');
	});

	// A selection or one statement is run alone: the tab holds more text.
	it('adds where the run started in the tab', () => {
		const tab = '-- header\nSELECT regionn';
		const range = locateError(
			{
				submitted: 'SELECT regionn',
				docFrom: 10,
				spans: [{ start: 0, end: 14 }],
				position: 1,
				sql: 'SELECT regionn',
				line: 1,
				column: 8
			},
			tab
		);
		expect(tab.slice(range!.from, range!.to)).toBe('regionn');
	});

	it('finds the statement after leading whitespace in its span', () => {
		const text = 'SELECT 1;\n\n  SELECT regionn';
		const range = locateError(
			{
				submitted: text,
				docFrom: 0,
				spans: [
					{ start: 0, end: 9 },
					{ start: 9, end: 27 }
				],
				position: 2,
				sql: 'SELECT regionn',
				line: 1,
				column: 8
			},
			text
		);
		expect(text.slice(range!.from, range!.to)).toBe('regionn');
	});

	it('marks the last character when the engine points past the end', () => {
		const text = 'SELECT';
		const range = locateError(
			{
				submitted: text,
				docFrom: 0,
				spans: [{ start: 0, end: 6 }],
				position: 1,
				sql: text,
				line: 1,
				column: 7
			},
			text
		);
		expect(range).toEqual({ from: 5, to: 6 });
	});

	// A selection that ends where the engine stopped: the mark stays in the
	// selection, not on the newline or the statement after it.
	it('keeps an end-of-statement mark inside the statement that ran', () => {
		const text = 'SELECT\nSELECT 1;';
		const range = locateError(
			{
				submitted: 'SELECT',
				docFrom: 0,
				spans: [{ start: 0, end: 6 }],
				position: 1,
				sql: 'SELECT',
				line: 1,
				column: 7
			},
			text
		);
		expect(range).toEqual({ from: 5, to: 6 });
	});

	it('marks the last character of a statement that ends in an astral character', () => {
		const text = "SELECT '😀\nSELECT 1";
		const sql = "SELECT '😀";
		const range = locateError(
			{
				submitted: sql,
				docFrom: 0,
				spans: [{ start: 0, end: sql.length }],
				position: 1,
				sql,
				line: 1,
				column: 10
			},
			text
		);
		expect(text.slice(range!.from, range!.to)).toBe('😀');
	});

	// The tab goes on after a selection: the mark ends where the selection does.
	it('keeps the token inside the SQL that ran', () => {
		const text = 'SELECT regionname';
		const range = locateError(
			{
				submitted: 'SELECT regionn',
				docFrom: 0,
				spans: [{ start: 0, end: 14 }],
				position: 1,
				sql: 'SELECT regionn',
				line: 1,
				column: 8
			},
			text
		);
		expect(text.slice(range!.from, range!.to)).toBe('regionn');
	});

	// SQL that Baleia rewrote before running is not what the tab holds.
	it('gives no location when the statement that ran is not in the text', () => {
		expect(
			locateError(input({ sql: 'CREATE VIEW v SECURITY INVOKER AS SELECT regionn' }), doc)
		).toBeNull();
	});

	it('gives no location when there is no such statement', () => {
		expect(locateError(input({ position: 3 }), doc)).toBeNull();
		expect(locateError(input({ position: 0 }), doc)).toBeNull();
	});

	it('gives no location when the position is outside the statement', () => {
		expect(locateError(input({ line: 9, column: 1 }), doc)).toBeNull();
		expect(locateError(input({ line: 1, column: 99 }), doc)).toBeNull();
	});

	it('gives no location for an empty statement', () => {
		expect(locateError(input({ sql: '' }), doc)).toBeNull();
	});
});
