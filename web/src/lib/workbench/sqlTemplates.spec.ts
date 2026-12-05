import { describe, expect, it } from 'vitest';
import { EditorState } from '@codemirror/state';
import { snippet } from '@codemirror/autocomplete';
import { MySQL, StandardSQL, type SQLDialect } from '@maltzsama/lang-sql';
import { identifier } from './sqlCompletion';
import { generateDml, stripSnippet, type GenerateTarget, type TemplateInput } from './sqlTemplates';

const target = (overrides: Partial<GenerateTarget> = {}): GenerateTarget => ({
	tableId: '00000000-0000-0000-0000-0000000000d1',
	tableName: 'orders',
	namespace: ['sales'],
	catalogId: '00000000-0000-0000-0000-0000000000c1',
	catalog: 'lake_t',
	...overrides
});

const columns = ['id', 'order_note'];

const input = (overrides: Partial<TemplateInput> = {}): TemplateInput => ({
	dialect: StandardSQL,
	upperCase: true,
	columns,
	...overrides
});

// A dialect value that must quote with backticks; typed as SQLDialect.
const MYSQL: SQLDialect = MySQL;

/** What CodeMirror's snippet parser inserts for a template (the editor path). */
function insert(template: string): string {
	const state = EditorState.create({ doc: '', selection: { anchor: 0 } });
	let out = '';
	snippet(template)(
		{
			state,
			dispatch: (tr: { newDoc: { toString(): string } }) => {
				out = tr.newDoc.toString();
			}
		} as never,
		null,
		0,
		0
	);
	return out;
}

describe('generateDml', () => {
	it('builds each statement with the table qualified and quoted (#1190)', () => {
		expect(generateDml('select', target(), input()).template).toBe(
			'SELECT ${1:id, order_note} FROM lake_t.sales.orders ${2:WHERE ...}'
		);
		expect(generateDml('insert', target(), input()).template).toBe(
			'INSERT INTO lake_t.sales.orders (${1:id, order_note}) VALUES (${2:...})'
		);
		expect(generateDml('update', target(), input()).template).toBe(
			'UPDATE lake_t.sales.orders SET ${1:id = ..., order_note = ...} WHERE ${2:...}'
		);
		expect(generateDml('delete', target(), input()).template).toBe(
			'DELETE FROM lake_t.sales.orders WHERE ${1:...}'
		);
	});

	it('never inserts a bare UPDATE or DELETE: the WHERE clause is in the template', () => {
		const update = generateDml('update', target(), input()).template;
		const remove = generateDml('delete', target(), input()).template;
		expect(update).toContain(' WHERE ${2:');
		expect(remove).toContain(' WHERE ${1:');
	});

	it('quotes names that need it, with the dialect quote (#1190)', () => {
		const reserved = target({ tableName: 'order', namespace: ['My Schema'] });
		expect(generateDml('select', reserved, input()).template).toBe(
			'SELECT ${1:id, order_note} FROM lake_t."My Schema"."order" ${2:WHERE ...}'
		);
		expect(generateDml('select', reserved, input({ dialect: MYSQL })).template).toBe(
			'SELECT ${1:id, order_note} FROM lake_t.`My Schema`.`order` ${2:WHERE ...}'
		);
		// A column that is a reserved word is quoted in the list.
		expect(generateDml('select', target(), input({ columns: ['order'] })).template).toContain(
			'${1:"order"}'
		);
	});

	it('respects the tab keyword casing (#1190)', () => {
		expect(generateDml('select', target(), input({ upperCase: false })).template).toBe(
			'select ${1:id, order_note} from lake_t.sales.orders ${2:where ...}'
		);
	});

	it('falls back to * for SELECT and placeholder lists when columns are missing (#1190)', () => {
		const select = generateDml('select', target(), input({ columns: [] }));
		expect(select.template).toBe('SELECT ${1:*} FROM lake_t.sales.orders ${2:WHERE ...}');
		expect(select.missingColumns).toBe(true);

		const update = generateDml('update', target(), input({ columns: [] }));
		expect(update.missingColumns).toBe(true);
		expect(update.template).toContain('SET ${1:...} WHERE ${2:...}');

		const withColumns = generateDml('select', target(), input());
		expect(withColumns.missingColumns).toBe(false);
	});

	it('inserts a name with braces or backslashes unchanged (#1190)', () => {
		// The snippet parser must not drop a backslash or stop at a brace, and
		// the plain-text path must agree with what the editor inserts.
		for (const column of ['a\\b', 'a\\\\b', 'a}b', 'a{b']) {
			const template = generateDml('select', target(), input({ columns: [column] })).template;
			const expected = `SELECT ${identifier(column, StandardSQL)} FROM lake_t.sales.orders WHERE ...`;
			expect(insert(template)).toBe(expected);
			expect(stripSnippet(template)).toBe(expected);
		}
	});

	it('qualifies a flat-engine table by its catalog and name', () => {
		expect(generateDml('delete', target({ namespace: [] }), input()).template).toBe(
			'DELETE FROM lake_t.orders WHERE ${1:...}'
		);
	});
});

describe('stripSnippet', () => {
	it('keeps the default text and drops the tab-stops', () => {
		const template = generateDml('select', target(), input()).template;
		expect(stripSnippet(template)).toBe('SELECT id, order_note FROM lake_t.sales.orders WHERE ...');
	});

	it('removes empty tab-stops and unescapes literal braces', () => {
		expect(stripSnippet('SELECT ${1:x} FROM ${2:} t \\{a\\}')).toBe('SELECT x FROM  t {a}');
	});
});
