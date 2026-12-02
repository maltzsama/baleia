// DML templates for the table context menu (#1190). This module is pure: it
// turns a table and its columns into a CodeMirror snippet string, so the tests
// can check the quoting, the column list and the mandatory WHERE without an
// editor. The editor applies the snippet; the metadata list only names the
// table.
import type { SQLDialect } from '@maltzsama/lang-sql';
import { identifier } from './sqlCompletion';

/** The statements the table context menu can generate. */
export type DmlKind = 'select' | 'insert' | 'update' | 'delete';

/** Everything a generator needs about the table the menu was opened on. */
export type GenerateTarget = {
	tableId: string;
	tableName: string;
	namespace: string[];
	/** The table's catalog, so the editor resolves its name on the tab's engine. */
	catalogId: string;
	/** The engine catalog name the tree resolved, as a query writes it; empty
	 *  for a flat engine. Used when no binding matches the tab's engine. */
	catalog: string;
};

/** The tab's dialect and casing, plus the columns read from the metadata. */
export type TemplateInput = {
	dialect: SQLDialect;
	upperCase: boolean;
	/** Column names; empty when the metadata is unavailable. */
	columns: string[];
};

/** A snippet template, and whether it fell back because the columns were missing. */
export type GeneratedTemplate = {
	template: string;
	missingColumns: boolean;
};

// The snippet parser reads `{` and `}` as syntax and leaves every other
// backslash alone (it only removes the one that escapes a brace), so only the
// braces are escaped. A backslash before a brace survives because the escaped
// brace adds the second one the parser needs (`\\{` -> `\{`).
const escapeLiteral = (text: string): string => text.replace(/[{}]/g, (char) => `\\${char}`);

/**
 * A tab-stop with a default: `${index:default}`. The parser stops a default at
 * the first brace, so text that holds one is inserted literally instead of
 * corrupting the field. Callers pass the text unescaped.
 */
const field = (index: number, text: string): string =>
	/[{}]/.test(text) ? escapeLiteral(text) : `\${${index}:${text}}`;

/** `catalog.schema.table`, quoting each part for the dialect. The catalog is
 *  the name the drag path inserts (#1189), so a reference generated here names
 *  the same table even when the active tab targets another catalog. */
function qualify(target: GenerateTarget, dialect: SQLDialect): string {
	return [target.catalog, ...target.namespace, target.tableName]
		.filter(Boolean)
		.map((part) => escapeLiteral(identifier(part, dialect)))
		.join('.');
}

/**
 * The snippet the table context menu inserts. Columns come from the metadata,
 * so the statement is valid on the first edit; without them the template keeps
 * a usable shape (`SELECT *`, empty lists) and reports `missingColumns` so the
 * caller can warn.
 */
export function generateDml(
	kind: DmlKind,
	target: GenerateTarget,
	{ dialect, upperCase, columns }: TemplateInput
): GeneratedTemplate {
	const kw = (word: string) => (upperCase ? word.toUpperCase() : word.toLowerCase());
	const table = qualify(target, dialect);
	const quoted = columns.map((column) => identifier(column, dialect));
	const missingColumns = quoted.length === 0;
	const columnList = quoted.join(', ');

	switch (kind) {
		case 'select':
			return {
				// Without columns, `*` keeps the statement valid on first edit.
				template: `${kw('select')} ${field(1, missingColumns ? '*' : columnList)} ${kw('from')} ${table} ${field(2, `${kw('where')} ...`)}`,
				missingColumns
			};
		case 'insert':
			return {
				template: `${kw('insert into')} ${table} (${field(1, missingColumns ? '...' : columnList)}) ${kw('values')} (${field(2, '...')})`,
				missingColumns
			};
		case 'update': {
			// SET lists a value per column, so the statement is valid once the
			// values are filled in.
			const assignments = missingColumns
				? '...'
				: quoted.map((column) => `${column} = ...`).join(', ');
			return {
				template: `${kw('update')} ${table} ${kw('set')} ${field(1, assignments)} ${kw('where')} ${field(2, '...')}`,
				missingColumns
			};
		}
		case 'delete':
			// The WHERE is literal and its condition a mandatory tab-stop, so a
			// DELETE is never inserted bare.
			return {
				template: `${kw('delete from')} ${table} ${kw('where')} ${field(1, '...')}`,
				missingColumns
			};
	}
}

/**
 * A template as plain text, for the path that opens it in a new tab instead of
 * inserting a snippet: every `${n:default}` becomes `default` and every `${n}`
 * disappears.
 */
export function stripSnippet(template: string): string {
	return (
		template
			// A default is brace-free (see `field`), so it ends at the first `}`.
			.replace(/\$\{\d+:([^}]*)\}/g, '$1')
			.replace(/\$\{\d+\}/g, '')
			// Mirror the parser: only the brace escapes are removed, so a name
			// with a backslash comes through unchanged.
			.replace(/\\([{}])/g, '$1')
	);
}
