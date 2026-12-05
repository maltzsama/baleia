import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { EditorState } from '@codemirror/state';
import { EditorView } from '@codemirror/view';
import { StandardSQL } from '@maltzsama/lang-sql';
import { clearMetadataCache } from '#lib/metadata/client.js';
import { http, server } from '../../test/server';
import { makeTableDetail } from '../../test/factories';
import type { CompletionScope } from './sqlCompletion';
import { hoverDetails, resolveSymbol } from './hoverInfo';
import { symbolAt } from './sqlContext';

const WS = '00000000-0000-0000-0000-000000000001';
const CATALOG = '00000000-0000-0000-0000-0000000000c1';
const NATION = '00000000-0000-0000-0000-0000000000a1';
const REGION = '00000000-0000-0000-0000-0000000000a2';

const col = (ordinal: number, name: string, type: string, extra = {}) => ({
	ordinal,
	name,
	native_type: type,
	type_system: 'trino',
	display_type: type,
	...extra
});

const details = {
	[NATION]: makeTableDetail({
		id: NATION,
		namespace: ['tiny'],
		name: 'nation',
		comment: 'Countries',
		columns: [
			col(1, 'nationkey', 'bigint', { nullable: false, comment: 'The **key**' }),
			col(2, 'name', 'varchar(25)'),
			col(3, 'regionkey', 'bigint')
		]
	}),
	[REGION]: makeTableDetail({
		id: REGION,
		namespace: ['tiny'],
		name: 'region',
		columns: [col(1, 'regionkey', 'bigint'), col(2, 'name', 'varchar(25)')]
	})
};

const scope: CompletionScope = {
	workspaceId: WS,
	catalogId: CATALOG,
	bindingId: '00000000-0000-0000-0000-0000000000b1',
	engineCatalog: 'tpch',
	namespaceDepth: 1,
	schema: 'tiny',
	dialect: 'trino',
	cmDialect: StandardSQL,
	upperCase: true
};

let tableReads = 0;

beforeEach(() => {
	clearMetadataCache();
	tableReads = 0;
	server.use(
		http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/tables', ({ response }) =>
			response(200).json({
				freshness: {},
				items: [
					{ id: NATION, name: 'nation', kind: 'table' },
					{ id: REGION, name: 'region', kind: 'table' }
				],
				next_cursor: null
			})
		),
		http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ params, response }) => {
			tableReads++;
			return response(200).json(details[params.table_id as keyof typeof details]);
		})
	);
});

async function info(text: string) {
	const pos = text.indexOf('|');
	const doc = text.slice(0, pos) + text.slice(pos + 1);
	const symbol = await symbolAt('trino', doc, pos);
	return symbol ? resolveSymbol(scope, symbol) : null;
}

describe('resolveSymbol (#1217)', () => {
	it('gives a table its details from the stored metadata', async () => {
		const found = await info('SELECT * FROM tpch.tiny.na|tion');
		expect(found).toMatchObject({
			kind: 'table',
			detail: { name: 'nation', comment: 'Countries' }
		});
	});

	it('gives a qualified column its table, type and comment', async () => {
		const found = await info('SELECT n.nation|key FROM tiny.nation n');
		expect(found).toMatchObject({
			kind: 'column',
			column: { name: 'nationkey', nullable: false },
			detail: { name: 'nation' }
		});
	});

	it('finds an unqualified column in the one table that has it', async () => {
		expect(await info('SELECT nation|key FROM tiny.nation')).toMatchObject({
			kind: 'column',
			column: { name: 'nationkey' }
		});
	});

	it('gives no details when the column is in several tables', async () => {
		expect(
			await info('SELECT na|me FROM tiny.nation n JOIN tiny.region r ON n.regionkey = r.regionkey')
		).toBeNull();
	});

	it('gives no details when a table of the statement is unknown', async () => {
		expect(await info('SELECT na|me FROM tiny.nation n JOIN tiny.ghost g ON 1=1')).toBeNull();
		expect(await info('SELECT * FROM tiny.gh|ost')).toBeNull();
	});

	it('reads a quoted table and never asks the engine', async () => {
		const found = await info('SELECT * FROM "tiny"."na|tion"');
		expect(found).toMatchObject({ kind: 'table', detail: { name: 'nation' } });
		// One read of the stored table; a second hover is served from the cache.
		await info('SELECT * FROM "tiny"."na|tion"');
		expect(tableReads).toBe(1);
	});

	it('does not resolve a CTE that shares a table name', async () => {
		expect(await info('WITH nation AS (SELECT 1 a) SELECT * FROM na|tion')).toBeNull();
	});
});

describe('hoverDetails by keyboard (#1217)', () => {
	const views: EditorView[] = [];
	afterEach(() => {
		for (const v of views.splice(0)) v.destroy();
	});

	function editor(
		doc: string,
		anchor: number,
		opts: { tab?: () => string; open?: () => void } = {}
	) {
		const parent = document.createElement('div');
		document.body.append(parent);
		const view = new EditorView({
			parent,
			state: EditorState.create({
				doc,
				selection: { anchor },
				extensions: [
					hoverDetails(() => scope, {
						tabKey: opts.tab ?? (() => 't1'),
						openTable: opts.open ?? (() => {})
					})
				]
			})
		});
		views.push(view);
		return view;
	}
	const press = (view: EditorView, key: string, init: KeyboardEventInit = {}) =>
		view.contentDOM.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, ...init }));
	const tooltip = () => document.querySelector('.cm-baleia-hover');

	it('shows the details with Alt+I and closes them with Escape', async () => {
		const doc = 'SELECT * FROM tiny.nation';
		const view = editor(doc, doc.indexOf('nation') + 2);
		press(view, 'i', { altKey: true });
		await vi.waitFor(() => expect(tooltip()).not.toBeNull());
		expect(tooltip()?.textContent).toContain('Countries');
		press(view, 'Escape');
		await vi.waitFor(() => expect(tooltip()).toBeNull());
	});

	it('shows nothing for a name that does not resolve', async () => {
		const doc = 'SELECT * FROM tiny.ghost';
		const view = editor(doc, doc.indexOf('ghost') + 2);
		press(view, 'i', { altKey: true });
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(tooltip()).toBeNull();
	});

	it('drops an answer when the tab changed while the metadata loaded', async () => {
		let tab = 't1';
		const doc = 'SELECT * FROM tiny.nation';
		const view = editor(doc, doc.indexOf('nation') + 2, { tab: () => tab });
		press(view, 'i', { altKey: true });
		tab = 't2';
		await new Promise((resolve) => setTimeout(resolve, 100));
		expect(tooltip()).toBeNull();
	});

	it('opens the table in the Inspector with Enter, and renders descriptions as sanitized Markdown', async () => {
		details[NATION].comment = 'Countries <img src=x onerror=alert(1)> [docs](https://example.com)';
		let opened = '';
		const doc = 'SELECT * FROM tiny.nation';
		const view = editor(doc, doc.indexOf('nation') + 2, { open: () => (opened = 'yes') });
		press(view, 'i', { altKey: true });
		await vi.waitFor(() => expect(tooltip()).not.toBeNull());
		expect(tooltip()?.querySelector('img')).toBeNull();
		expect(tooltip()?.querySelector('a')?.getAttribute('rel')).toContain('noopener');
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) => response(200).json([]))
		);
		press(view, 'Enter');
		await vi.waitFor(() => expect(opened).toBe('yes'));
	});

	it('never opens details that belong to another tab', async () => {
		let tab = 't1';
		let opened = '';
		const doc = 'SELECT * FROM tiny.nation';
		const view = editor(doc, doc.indexOf('nation') + 2, {
			tab: () => tab,
			open: () => (opened = 'yes')
		});
		press(view, 'i', { altKey: true });
		await vi.waitFor(() => expect(tooltip()).not.toBeNull());
		tab = 't2';
		press(view, 'Enter');
		await vi.waitFor(() => expect(tooltip()).toBeNull());
		expect(opened).toBe('');
	});
});
