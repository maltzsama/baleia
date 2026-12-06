import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('#lib/workbench/drafts.js', () => ({
	loadDrafts: vi.fn(),
	saveDrafts: vi.fn(),
	MAX_DRAFT_TABS: 30,
	MAX_DRAFT_SQL: 1 << 20
}));

import { loadDrafts, saveDrafts } from '#lib/workbench/drafts.js';
import { editor } from './editor.svelte';

const query = {
	id: 'q1',
	name: 'Revenue',
	sql: 'SELECT 1',
	workspace_id: 'ws1',
	space_id: 'sp1',
	slug: 'revenue',
	version: 1,
	folder_id: null,
	created_by: 'u1',
	created_at: '2026-01-01T00:00:00Z',
	updated_at: '2026-01-01T00:00:00Z',
	target: undefined
};

describe('editor store', () => {
	beforeEach(() => {
		editor.resetTabs();
		vi.mocked(loadDrafts).mockReset();
		vi.mocked(saveDrafts).mockReset();
	});

	it('carries the caret of an insert and the scope of the SQL reference (#979)', () => {
		editor.insert('count()', 6);
		expect(editor.pendingInsert).toMatchObject({ text: 'count()', caret: 6 });
		editor.insert('x');
		expect(editor.pendingInsert?.caret).toBeUndefined();

		const scope = { workspaceId: 'w', catalogId: 'c', bindingId: 'b' };
		editor.setReferenceScope(scope);
		expect(editor.referenceScope).toEqual(scope);
		const kept = editor.referenceScope;
		editor.setReferenceScope({ ...scope }); // the same target keeps the same object
		expect(editor.referenceScope).toBe(kept);
		editor.setReferenceScope(null);
		expect(editor.referenceScope).toBeNull();
	});

	it('consumes an insert once and counts every change of the active tab (#1331)', () => {
		editor.insert('SELECT 1', undefined, { tabId: '1', orNewTab: true, bindingId: 'b1' });
		const request = editor.pendingInsert;
		expect(request).toMatchObject({ tabId: '1', orNewTab: true, bindingId: 'b1' });
		editor.consumeInsert((request?.seq ?? 0) + 1); // another request's number: untouched
		expect(editor.pendingInsert).toBe(request);
		editor.consumeInsert(request?.seq ?? 0);
		expect(editor.pendingInsert).toBeNull();

		const before = editor.activations;
		const second = editor.addTab();
		expect(editor.activations).toBe(before + 1);
		editor.activate('1');
		editor.activate(second.id);
		expect(editor.activations).toBe(before + 3);
		editor.activate(second.id); // not a change
		expect(editor.activations).toBe(before + 3);
	});

	it('carries a generate-SQL request, records its tab and consumes it once (#1190)', () => {
		const target = {
			tableId: 't1',
			tableName: 'orders',
			namespace: ['sales'],
			catalogId: 'c1',
			catalog: 'lake'
		};
		editor.generateSql('delete', target);
		expect(editor.pendingGenerate).toMatchObject({
			kind: 'delete',
			target,
			tabId: editor.activeId
		});
		const seq = editor.pendingGenerate?.seq ?? 0;
		editor.generateSql('select', target);
		expect(editor.pendingGenerate?.seq).toBe(seq + 1);

		// Applying the current request clears it; an older seq does not.
		editor.consumeGenerate(seq);
		expect(editor.pendingGenerate?.seq).toBe(seq + 1);
		editor.consumeGenerate(seq + 1);
		expect(editor.pendingGenerate).toBeNull();

		editor.generateSql('delete', target);
		editor.resetTabs();
		expect(editor.pendingGenerate).toBeNull();
	});

	it('opens a saved query in a new tab and focuses it', () => {
		const tab = editor.openSavedQuery(query);
		expect(tab.savedId).toBe('q1');
		expect(tab.name).toBe('Revenue');
		expect(editor.activeId).toBe(tab.id);
	});

	it('focuses the existing tab when the same query is opened twice', () => {
		const first = editor.openSavedQuery(query);
		const tabsBefore = editor.tabs.length;
		const second = editor.openSavedQuery(query);
		expect(second.id).toBe(first.id);
		expect(editor.tabs.length).toBe(tabsBefore);
	});

	it('records the version and opens read-only for a viewer', () => {
		const tab = editor.openSavedQuery(query, true);
		expect(tab.readOnly).toBe(true);
		expect(tab.savedRef).toEqual({
			id: 'q1',
			version: 1,
			slug: 'revenue',
			space_id: 'sp1',
			folder_id: null
		});
	});

	it('never overwrites a dirty open tab', () => {
		const tab = editor.openSavedQuery(query);
		editor.updateSql(tab.id, 'SELECT 2');
		expect(tab.dirty).toBe(true);
		editor.openSavedQuery({ ...query, sql: 'SELECT 3' });
		expect(editor.activeTab.sql).toBe('SELECT 2');
	});

	it('clears dirty and advances the version after a save', () => {
		const tab = editor.openSavedQuery(query);
		editor.updateSql(tab.id, 'SELECT 2');
		editor.markSaved(tab.id, { ...query, version: 2, sql: 'SELECT 2' });
		expect(tab.dirty).toBe(false);
		expect(tab.savedRef?.version).toBe(2);
		expect(tab.savedSql).toBe('SELECT 2');
	});

	it('marks a tab dirty when the target changes', () => {
		const tab = editor.openSavedQuery(query);
		editor.setTarget(tab.id, 'b1', 's1', true);
		expect(tab.dirty).toBe(true);
	});

	it('keeps a tab dirty when the target changed and the SQL is reverted', () => {
		const tab = editor.openSavedQuery(query);
		editor.setTarget(tab.id, 'b1', 's1', true);
		editor.updateSql(tab.id, 'SELECT 2');
		editor.updateSql(tab.id, query.sql);
		expect(tab.dirty).toBe(true);
	});

	it('clears dirty when the target is set back to the saved value', () => {
		const tab = editor.openSavedQuery(query);
		editor.setTarget(tab.id, 'b1', 's1', true);
		expect(tab.dirty).toBe(true);
		editor.setTarget(tab.id, '', '', true);
		expect(tab.dirty).toBe(false);
	});

	it('does not mark a fresh tab dirty from the automatic default target', () => {
		const tab = editor.addTab();
		editor.setTarget(tab.id, 'b1', 's1');
		expect(tab.dirty).toBe(false);
		editor.updateSql(tab.id, 'SELECT 1');
		editor.updateSql(tab.id, '');
		expect(tab.dirty).toBe(false);
	});

	it('marks a tab dirty when only the schema changes', () => {
		const tab = editor.openSavedQuery({
			...query,
			target: { binding_id: 'b1', schema: 's1' }
		});
		editor.setTarget(tab.id, 'b1', 's2', true);
		expect(tab.dirty).toBe(true);
	});

	it('opens a history rerun tab with its target as the baseline', () => {
		const tab = editor.openExecution({ sql: 'SELECT 1', bindingId: 'b1', schema: 's1' });
		expect(tab.dirty).toBe(false);
		editor.updateSql(tab.id, 'SELECT 2');
		expect(tab.dirty).toBe(true);
		editor.updateSql(tab.id, 'SELECT 1');
		expect(tab.dirty).toBe(false);
	});

	it('restores a draft with edits over its saved version as dirty (#979)', async () => {
		vi.mocked(loadDrafts).mockResolvedValueOnce([
			{
				id: '7',
				name: 'Revenue',
				sql: 'SELECT 2',
				savedRef: { id: 'q1', version: 1, slug: 'revenue', space_id: 'sp1', folder_id: null },
				bindingId: 'b1',
				schema: '',
				readOnly: false,
				savedSql: 'SELECT 1',
				savedBindingId: 'b1',
				savedSchema: ''
			}
		]);
		await editor.hydrate('u1', 'ws1');
		const tab = editor.tabs.find((item) => item.id === '7');
		expect(tab?.dirty).toBe(true);

		// And a draft that matches its saved version is not.
		vi.mocked(loadDrafts).mockResolvedValueOnce([
			{
				id: '8',
				name: 'Same',
				sql: 'SELECT 1',
				savedRef: { id: 'q2', version: 1, slug: 'same', space_id: 'sp1', folder_id: null },
				bindingId: 'b1',
				schema: '',
				readOnly: false,
				savedSql: 'SELECT 1',
				savedBindingId: 'b1',
				savedSchema: ''
			}
		]);
		editor.resetTabs();
		await editor.hydrate('u1', 'ws1');
		expect(editor.tabs.find((item) => item.id === '8')?.dirty).toBe(false);
	});

	// #1271: a tab another page opened (History, the assistant) must survive the
	// workbench mounting, which hydrates the drafts.
	it('keeps the tabs in memory when the workbench hydrates the same workspace again', async () => {
		vi.mocked(loadDrafts).mockResolvedValue([
			{
				id: '7',
				name: 'Draft',
				sql: 'SELECT 9',
				savedRef: null,
				bindingId: 'b1',
				schema: '',
				readOnly: false,
				savedSql: 'SELECT 9',
				savedBindingId: '',
				savedSchema: ''
			}
		]);
		expect(await editor.hydrate('u1', 'w1')).toBe(true);
		editor.addTab({ name: 'From the assistant', sql: 'SELECT 1' });

		expect(await editor.hydrate('u1', 'w1')).toBe(false);
		expect(editor.tabs.map((tab) => tab.name)).toEqual(['Draft', 'From the assistant']);

		// Another workspace loads its own drafts.
		expect(await editor.hydrate('u1', 'w2')).toBe(true);
	});

	it('keeps a tab opened before the drafts arrived and shows it', async () => {
		vi.mocked(loadDrafts).mockResolvedValueOnce([
			{
				id: '1',
				name: 'Draft',
				sql: 'SELECT 9',
				savedRef: null,
				bindingId: 'b1',
				schema: '',
				readOnly: false,
				savedSql: 'SELECT 9',
				savedBindingId: '',
				savedSchema: ''
			}
		]);
		editor.addTab({ name: 'From the assistant', sql: 'SELECT 1' });

		expect(await editor.hydrate('u1', 'w1')).toBe(true);
		expect(editor.tabs.map((tab) => tab.name)).toEqual(['Draft', 'From the assistant']);
		expect(editor.activeTab.sql).toBe('SELECT 1');
		// Ids stay unique even when a draft used the one the opened tab had.
		expect(new Set(editor.tabs.map((tab) => tab.id)).size).toBe(2);
	});

	it('hydrates the drafts of a user and workspace', async () => {
		vi.mocked(loadDrafts).mockResolvedValueOnce([
			{
				id: '7',
				name: 'Draft',
				sql: 'SELECT 9',
				savedRef: null,
				bindingId: 'b1',
				schema: 's',
				readOnly: false,
				savedSql: 'SELECT 9',
				savedBindingId: '',
				savedSchema: ''
			}
		]);
		await editor.hydrate('u1', 'w1');
		expect(editor.tabs[0].name).toBe('Draft');
		expect(editor.tabs[0].sql).toBe('SELECT 9');
	});

	// #1206: names that tell new tabs apart, and a rename that is only the tab's.
	it('names new tabs so they can be told apart, using the lowest free number', () => {
		expect(editor.tabs[0].name).toBe('Untitled 1');
		editor.addTab();
		editor.addTab();
		expect(editor.tabs.map((tab) => tab.name)).toEqual(['Untitled 1', 'Untitled 2', 'Untitled 3']);

		editor.closeTab(editor.tabs[1].id);
		editor.addTab();
		expect(editor.tabs.map((tab) => tab.name)).toEqual(['Untitled 1', 'Untitled 3', 'Untitled 2']);
	});

	it('renames a tab, trimmed and limited, and refuses an empty name', () => {
		const id = editor.activeId;
		expect(editor.renameTab(id, '  Revenue  ')).toBe(true);
		expect(editor.tabs[0].name).toBe('Revenue');
		expect(editor.renameTab(id, '   ')).toBe(false);
		expect(editor.tabs[0].name).toBe('Revenue');
		editor.renameTab(id, 'x'.repeat(200));
		expect(editor.tabs[0].name).toHaveLength(80);
	});

	it('renaming a tab with a saved query leaves the saved query alone', () => {
		const tab = editor.openSavedQuery(query);
		editor.renameTab(tab.id, 'My copy');
		expect(tab.name).toBe('My copy');
		expect(tab.savedRef?.slug).toBe('revenue');
		expect(tab.savedId).toBe('q1');
		expect(tab.dirty).toBe(false);
	});

	it("moves a tab, clamps the place, and keeps the active tab and each tab's own state", () => {
		editor.addTab({ sql: 'SELECT 2' });
		editor.addTab({ sql: 'SELECT 3' });
		const [a, b, c] = editor.tabs.map((tab) => tab.id);
		editor.setExecution(a, 'run-a', 'h-a');
		editor.activate(b);

		editor.moveTab(a, 99);
		expect(editor.tabs.map((tab) => tab.id)).toEqual([b, c, a]);
		editor.moveTab(a, -1);
		expect(editor.tabs.map((tab) => tab.id)).toEqual([a, b, c]);
		editor.moveTab('missing', 1);
		expect(editor.tabs.map((tab) => tab.id)).toEqual([a, b, c]);

		expect(editor.activeId).toBe(b);
		expect(editor.tabs[0]).toMatchObject({ id: a, executionId: 'run-a', runSqlHash: 'h-a' });
		expect(editor.tabs.find((tab) => tab.id === c)?.sql).toBe('SELECT 3');
	});

	// #1205: a tab keeps where its last run is, and forgets it on request.
	it('points a tab at its run with the hash of the SQL it ran from, and clears it', () => {
		const id = editor.activeId;
		editor.setExecution(id, 'run-1', 'hash-1');
		editor.tabs[0].explain = true;
		editor.tabs[0].runStatus = 'finished';
		editor.tabs[0].runLost = 'missing';
		editor.setExecution(id, 'run-2', 'hash-2');
		expect(editor.tabs[0]).toMatchObject({
			executionId: 'run-2',
			runSqlHash: 'hash-2',
			runLost: ''
		});

		editor.clearExecution(id);
		expect(editor.tabs[0]).toMatchObject({
			executionId: '',
			explain: false,
			runSqlHash: '',
			runStatus: '',
			runLost: ''
		});
	});

	it('restores the last run of a draft as an id, and treats an older draft as having none', async () => {
		const base = {
			name: 'Draft',
			sql: 'SELECT 9',
			savedRef: null,
			bindingId: 'b1',
			schema: 's',
			readOnly: false,
			savedSql: 'SELECT 9',
			savedBindingId: '',
			savedSchema: ''
		};
		vi.mocked(loadDrafts).mockResolvedValueOnce([
			{ ...base, id: '7', executionId: 'run-7', explain: true, runSqlHash: 'h7' },
			{ ...base, id: '8' }
		]);
		await editor.hydrate('u1', 'w1');

		expect(editor.tabs[0]).toMatchObject({
			executionId: 'run-7',
			explain: true,
			runSqlHash: 'h7',
			runStatus: '',
			runLost: ''
		});
		expect(editor.tabs[1]).toMatchObject({ executionId: '', explain: false, runSqlHash: '' });
	});

	it('persists through the drafts module', async () => {
		await editor.persist('u1', 'w1');
		expect(saveDrafts).toHaveBeenCalledWith('u1', 'w1', editor.tabs);
	});
});
