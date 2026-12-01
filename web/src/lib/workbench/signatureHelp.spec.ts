import { describe, expect, it } from 'vitest';
import { callAt } from './signatureHelp';

// `|` marks the cursor.
const at = (text: string, dialect?: string) => {
	const pos = text.indexOf('|');
	return callAt(text.slice(0, pos) + text.slice(pos + 1), pos, dialect);
};

describe('callAt (#790)', () => {
	it('reads the function name and the argument the cursor is in', () => {
		expect(at('SELECT count(|')).toEqual({ name: 'count', argIndex: 0 });
		expect(at('SELECT coalesce(a, |')).toEqual({ name: 'coalesce', argIndex: 1 });
		expect(at('SELECT coalesce(a, b, |')).toEqual({ name: 'coalesce', argIndex: 2 });
	});

	it('counts only top-level commas', () => {
		expect(at('SELECT f(g(1, 2), |')).toEqual({ name: 'f', argIndex: 1 });
	});

	it('reads the innermost call', () => {
		expect(at('SELECT f(g(|')).toEqual({ name: 'g', argIndex: 0 });
	});

	it('does not mistake a table column list for a call', () => {
		expect(at('INSERT INTO count (|')).toBeNull();
		expect(at('INSERT INTO t (a, |')).toBeNull();
	});

	it('ignores parentheses inside strings and comments', () => {
		expect(at("SELECT 'call(|'")).toBeNull();
		expect(at('SELECT /* call(| */ 1')).toBeNull();
		expect(at('SELECT 1 -- call(|')).toBeNull();
	});

	// #1184: `#` is the bitwise XOR outside the MySQL family, not a comment.
	it('treats # as an operator where the dialect has no hash comments', () => {
		expect(at('SELECT a # f(|', 'postgresql')).toEqual({ name: 'f', argIndex: 0 });
		expect(at('SELECT a # f(|', 'trino')).toEqual({ name: 'f', argIndex: 0 });
	});

	it('treats # as a line comment in MySQL and MariaDB', () => {
		expect(at('SELECT a # f(|', 'mysql')).toBeNull();
		expect(at('SELECT a # f(|', 'mariadb')).toBeNull();
	});

	it('masks dollar-quoted strings', () => {
		expect(at('SELECT $$ f(| $$')).toBeNull();
		expect(at('SELECT $tag$ f(| $tag$')).toBeNull();
		expect(at('SELECT f($$ | $$)')).toEqual({ name: 'f', argIndex: 0 });
	});

	it('returns null outside a call', () => {
		expect(at('SELECT count(*) FROM t|')).toBeNull();
		expect(at('SELECT 1|')).toBeNull();
		expect(at('SELECT count|')).toBeNull();
	});
});
