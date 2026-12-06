// Typed workbench state (#29, #112). Components read and mutate tabs here
// instead of exchanging `window` CustomEvents. Drafts persist per user ×
// workspace through IndexedDB (#112).
import { untrack } from 'svelte';
import { m } from '#lib/paraglide/messages.js';
import type { components } from '#lib/api/schema.js';
import { loadDrafts, saveDrafts, type PersistedTab } from '#lib/workbench/drafts.js';
import type { DmlKind, GenerateTarget } from '#lib/workbench/sqlTemplates.js';
import { statesFromDefinitions, type ParameterState } from '#lib/workbench/queryParams.js';

export type SavedQuery = components['schemas']['SavedQuery'];
export type ExecutionTarget = components['schemas']['ExecutionTarget'];
export type SavedRef = {
	id: string;
	version: number;
	slug: string;
	space_id: string;
	folder_id: string | null;
};

export type RunStatus = '' | 'queued' | 'running' | 'finished' | 'failed' | 'cancelled';
/** A restored run that cannot be shown: gone, no longer allowed, or not loaded. */
export type RunLost = '' | 'missing' | 'forbidden' | 'unavailable';

export type EditorTab = {
	id: string;
	name: string;
	sql: string;
	savedId: string | null;
	/** The version and location the tab was saved at (#112). */
	savedRef: SavedRef | null;
	/** Where the tab runs (#24): a target binding and an optional schema. */
	bindingId: string;
	schema: string;
	executionId: string;
	/** The target the engine resolved for the last run, as reported by the API. */
	runTarget: ExecutionTarget | null;
	/** The run behind `executionId` was an EXPLAIN (#745): a 1×1 result is the
	 *  plan text and renders as a document. Persisted with the draft (#1205). */
	explain: boolean;
	/** A hash of the tab's SQL when that run started, so the UI can say the SQL
	 *  changed since (#1205). Empty when there is no run. Persisted. */
	runSqlHash: string;
	/** Where the last run stands, for the tab strip (#1206). Not persisted: a
	 *  restored tab asks the API again. */
	runStatus: RunStatus;
	/** Why the restored run cannot be shown (#1205); empty when it can. */
	runLost: RunLost;
	results: unknown[][];
	columns: string[];
	rowCount: number;
	durationMs: number;
	errorMsg: string;
	statusText: string;
	page: number;
	/** The `:name` parameters of the SQL and the values typed for them (#1216).
	 *  Not persisted: a typed value may be a secret. */
	params: Record<string, ParameterState>;
	/** Field errors of the last run, by parameter name. */
	paramErrors: Record<string, string>;
	/** A viewer opens saved content read-only (#112). */
	readOnly: boolean;
	/** The SQL or target differs from the saved snapshot. */
	dirty: boolean;
	savedSql: string;
	savedBindingId: string;
	savedSchema: string;
};

/** "Untitled 1", "Untitled 2": the lowest number no open tab is using. */
function untitledName(taken: string[]): string {
	for (let n = 1; ; n++) {
		const name = m.stores_editorsvelte_untitled({ n });
		if (!taken.includes(name)) return name;
	}
}

export const MAX_TAB_NAME = 80;

function emptyTab(id: string, overrides: Partial<EditorTab> = {}, taken: string[] = []): EditorTab {
	const sql = overrides.sql ?? '';
	return {
		id,
		name: untitledName(taken),
		sql,
		savedId: null,
		savedRef: null,
		bindingId: '',
		schema: '',
		executionId: '',
		runTarget: null,
		explain: false,
		runSqlHash: '',
		runStatus: '',
		runLost: '',
		results: [],
		columns: [],
		rowCount: 0,
		durationMs: 0,
		errorMsg: '',
		statusText: m.stores_editorsvelte_ready(),
		page: 1,
		params: {},
		paramErrors: {},
		readOnly: false,
		dirty: false,
		savedSql: sql,
		savedBindingId: '',
		savedSchema: '',
		...overrides
	};
}

/** The SQL or the target differs from what was last saved. */
function differsFromSaved(tab: EditorTab): boolean {
	return (
		tab.sql !== tab.savedSql ||
		tab.bindingId !== tab.savedBindingId ||
		tab.schema !== tab.savedSchema
	);
}

function fromPersisted(tab: PersistedTab): EditorTab {
	const restored = emptyTab(tab.id, {
		name: tab.name,
		sql: tab.sql,
		savedRef: tab.savedRef,
		savedId: tab.savedRef?.id ?? null,
		bindingId: tab.bindingId,
		schema: tab.schema,
		readOnly: tab.readOnly,
		savedSql: tab.savedSql,
		savedBindingId: tab.savedBindingId,
		savedSchema: tab.savedSchema,
		// The last run is only an id here: the editor loads it again (#1205).
		executionId: typeof tab.executionId === 'string' ? tab.executionId : '',
		explain: tab.explain === true,
		runSqlHash: typeof tab.runSqlHash === 'string' ? tab.runSqlHash : ''
	});
	// A draft restored with edits on top of its saved version is still unsaved.
	restored.dirty = differsFromSaved(restored);
	return restored;
}

export type EditorInsert = {
	tabId: string;
	text: string;
	/** Where the cursor lands, as an offset into `text`; the end when unset. */
	caret?: number;
	/** A view-only tab takes no insert; with this, the text opens in a new tab instead. */
	orNewTab?: boolean;
	/** The binding the text was written for; it is dropped if the tab no longer has it. */
	bindingId?: string;
	seq: number;
};

/** "Generate SQL" from a table's context menu (#1190): the kind, the table and
 *  the tab it was requested on, resolved against that tab's dialect by the
 *  editor. */
export type EditorGenerate = {
	kind: DmlKind;
	target: GenerateTarget;
	tabId: string;
	seq: number;
};

/**
 * What the SQL reference needs to ask the API about the active tab's target:
 * the workspace, the catalog and the binding the tab runs on (#979). The editor
 * publishes it; the Inspector reads it.
 */
export type ReferenceScope = { workspaceId: string; catalogId: string; bindingId: string };
export type EditorRun = { tabId: string; seq: number };

function createEditorStore() {
	const tabs = $state<EditorTab[]>([emptyTab('1')]);
	let activeId = $state('1');
	// Counts the changes of the active tab, so a request that waited can tell
	// that the person left its tab and came back.
	let activations = 0;
	function setActiveId(id: string) {
		if (id !== activeId) activations++;
		activeId = id;
	}
	let counter = 1;
	// A pending insert is a typed store channel, never a window event: the
	// editor applies it at the cursor and bumps `seq` (FD rule).
	let insertSeq = 0;
	let pendingInsert = $state<EditorInsert | null>(null);
	// A "Generate SQL" request from the metadata list (#1190). The editor owns
	// the dialect and the metadata, so the request carries only what it chose.
	let generateSeq = 0;
	let pendingGenerate = $state<EditorGenerate | null>(null);
	// The target of the active tab, for the SQL reference in the Inspector (#979).
	let referenceScope = $state<ReferenceScope | null>(null);
	// "Re-run" from history (#36) opens a tab and asks the editor to run it.
	let runSeq = 0;
	let pendingRun = $state<EditorRun | null>(null);
	// Bumped whenever the tabs are replaced wholesale (drafts, reset), so the
	// editor re-mirrors the active tab even when its id did not change.
	let generation = $state(0);

	const activeTab = $derived(tabs.find((tab) => tab.id === activeId) ?? tabs[0]);
	const dirty = $derived(tabs.some((tab) => tab.dirty));

	function activate(id: string) {
		if (tabs.some((tab) => tab.id === id)) setActiveId(id);
	}

	function addTab(overrides: Partial<EditorTab> = {}): EditorTab {
		tabs.push(
			emptyTab(
				String(++counter),
				overrides,
				tabs.map((tab) => tab.name)
			)
		);
		// Return the reactive proxy, not the raw object pushed above.
		const tab = tabs[tabs.length - 1];
		setActiveId(tab.id);
		return tab;
	}

	function closeTab(id: string) {
		if (tabs.length <= 1) return;
		const index = tabs.findIndex((tab) => tab.id === id);
		if (index < 0) return;
		tabs.splice(index, 1);
		if (activeId === id) setActiveId(tabs[Math.max(0, index - 1)].id);
	}

	/** Focuses the tab already linked to this saved query, or opens a new one. */
	function openSavedQuery(query: SavedQuery, readOnly = false): EditorTab {
		const existing = tabs.find((tab) => tab.savedId === query.id);
		if (existing) {
			// Never overwrite local edits of an already-open dirty tab.
			setActiveId(existing.id);
			return existing;
		}
		return addTab({
			name: query.name,
			sql: query.sql,
			savedId: query.id,
			savedRef: {
				id: query.id,
				version: query.version,
				slug: query.slug,
				space_id: query.space_id,
				folder_id: query.folder_id ?? null
			},
			bindingId: query.target?.binding_id ?? '',
			schema: query.target?.schema ?? '',
			readOnly,
			params: statesFromDefinitions(query.parameters),
			savedSql: query.sql,
			savedBindingId: query.target?.binding_id ?? '',
			savedSchema: query.target?.schema ?? ''
		});
	}

	function markSaved(id: string, query: SavedQuery) {
		const tab = tabs.find((item) => item.id === id);
		if (!tab) return;
		tab.savedId = query.id;
		tab.savedRef = {
			id: query.id,
			version: query.version,
			slug: query.slug,
			space_id: query.space_id,
			folder_id: query.folder_id ?? null
		};
		tab.name = query.name;
		tab.savedSql = tab.sql;
		tab.savedBindingId = tab.bindingId;
		tab.savedSchema = tab.schema;
		tab.dirty = false;
		tab.readOnly = false;
	}

	// A tab is dirty when it differs from its saved snapshot in SQL, target or
	// schema. Every mutation recomputes this so a target change is never lost
	// when the SQL is reverted (and vice-versa).
	function isDirty(tab: EditorTab): boolean {
		return differsFromSaved(tab);
	}

	function updateSql(id: string, sql: string) {
		const tab = tabs.find((item) => item.id === id);
		if (!tab) return;
		tab.sql = sql;
		tab.dirty = isDirty(tab);
	}

	/**
	 * Asks the active tab's editor to insert text at the cursor. `caret` moves the
	 * cursor inside the inserted text (a function's parentheses). `tabId` names
	 * the tab the text is for when the caller decided it earlier: the request is
	 * dropped if another tab is active by the time the editor applies it.
	 */
	function insert(
		text: string,
		caret?: number,
		options: { tabId?: string; orNewTab?: boolean; bindingId?: string } = {}
	) {
		if (!text) return;
		pendingInsert = {
			tabId: options.tabId ?? activeId,
			text,
			caret,
			orNewTab: options.orNewTab,
			bindingId: options.bindingId,
			seq: ++insertSeq
		};
	}

	/**
	 * Asks the editor to generate a DML template for a table from the metadata
	 * list (#1190). The editor resolves the columns, quotes for the active tab's
	 * dialect and inserts at the cursor.
	 */
	function generateSql(kind: DmlKind, target: GenerateTarget) {
		pendingGenerate = { kind, target, tabId: activeId, seq: ++generateSeq };
	}

	/** Clears an insert once the editor has handled it, so a remount never
	 *  replays it. A newer request is left untouched. */
	function consumeInsert(seq: number) {
		if (pendingInsert?.seq === seq) pendingInsert = null;
	}

	/** Clears a generate request once the editor has applied it, so a remount
	 *  never replays it (#1190). A newer request is left untouched. */
	function consumeGenerate(seq: number) {
		if (pendingGenerate?.seq === seq) pendingGenerate = null;
	}

	/** The editor reports the target of its active tab; null when it has none. */
	function setReferenceScope(scope: ReferenceScope | null) {
		// Untracked: the editor's effect that calls this must not depend on what it
		// writes.
		const current = untrack(() => referenceScope);
		const same =
			scope?.workspaceId === current?.workspaceId &&
			scope?.catalogId === current?.catalogId &&
			scope?.bindingId === current?.bindingId;
		if (!same) referenceScope = scope;
	}

	/**
	 * Records the target (binding + schema) the tab runs on. A user choice
	 * marks the tab dirty; the automatic default assignment does not.
	 */
	function setTarget(id: string, bindingId: string, schema: string, userChanged = false) {
		const tab = tabs.find((item) => item.id === id);
		if (!tab) return;
		tab.bindingId = bindingId;
		tab.schema = schema;
		if (userChanged) {
			tab.dirty = isDirty(tab);
		} else if (tab.savedRef === null && tab.savedBindingId === '') {
			// The first automatic default becomes the tab's baseline, so a fresh
			// tab is not "dirty" merely from the workspace's default target. A
			// later fallback (a workspace switch) must not reset that baseline.
			tab.savedBindingId = bindingId;
			tab.savedSchema = schema;
		}
	}

	/** Points a tab at its run. `sqlHash` is the hash of the SQL the run started from. */
	function setExecution(id: string, executionId: string, sqlHash = '') {
		const tab = tabs.find((item) => item.id === id);
		if (!tab) return;
		tab.executionId = executionId;
		tab.runSqlHash = sqlHash;
		tab.runLost = '';
	}

	/** Forgets the tab's run: its results, its state and the draft's pointer to it. */
	function clearExecution(id: string) {
		const tab = tabs.find((item) => item.id === id);
		if (!tab) return;
		tab.executionId = '';
		tab.explain = false;
		tab.runSqlHash = '';
		tab.runStatus = '';
		tab.runLost = '';
	}

	/**
	 * Renames a tab (#1206). Only the tab: a saved query keeps its own name until
	 * it is saved again. Returns false for an empty name.
	 */
	function renameTab(id: string, name: string): boolean {
		const tab = tabs.find((item) => item.id === id);
		const next = name.trim().slice(0, MAX_TAB_NAME);
		if (!tab || !next) return false;
		tab.name = next;
		return true;
	}

	/**
	 * Moves a tab to a position in the strip (#1206). Only the order changes: a
	 * tab keeps its SQL, run and edits, and stays the active one if it was.
	 */
	function moveTab(id: string, toIndex: number) {
		const from = tabs.findIndex((tab) => tab.id === id);
		if (from < 0) return;
		const to = Math.max(0, Math.min(tabs.length - 1, toIndex));
		if (from === to) return;
		const [tab] = tabs.splice(from, 1);
		tabs.splice(to, 0, tab);
	}

	/**
	 * Opens the workbench on a new tab with this SQL and target and asks the
	 * editor to run it (#36 "Re-run").
	 */
	function openExecution(query: {
		name?: string;
		sql: string;
		bindingId: string;
		schema: string;
	}): EditorTab {
		const tab = addTab({
			name: query.name ?? 'History',
			sql: query.sql,
			bindingId: query.bindingId,
			schema: query.schema,
			savedBindingId: query.bindingId,
			savedSchema: query.schema
		});
		pendingRun = { tabId: tab.id, seq: ++runSeq };
		return tab;
	}

	// The user × workspace the tabs in memory came from (or were started for).
	let hydratedKey = '';

	/**
	 * Replaces the tabs with the user's drafts for a workspace, once. Coming back to
	 * the workbench keeps the tabs in memory: they are newer than the saved drafts
	 * and may include one another page just opened (#1271). It reports whether it
	 * ran. A tab opened before the drafts arrived stays, after them.
	 */
	async function hydrate(userId: string, workspaceId: string): Promise<boolean> {
		const key = `${userId}.${workspaceId}`;
		if (hydratedKey === key) return false;
		hydratedKey = key;
		const drafts = await loadDrafts(userId, workspaceId);
		if (drafts.length === 0) return true;
		// A tab opened before the drafts arrived (the assistant's SQL on a fresh load)
		// stays, after the drafts, and is the one in front.
		const opened = tabs.filter((tab) => tab.sql.trim() !== '' || tab.savedId || tab.executionId);
		const kept = opened.map((tab) => ({ ...tab }));
		tabs.splice(0, tabs.length, ...drafts.map(fromPersisted));
		counter = Math.max(counter, ...tabs.map((tab) => Number(tab.id) || 0));
		for (const tab of kept) tabs.push({ ...tab, id: String(++counter) });
		setActiveId(tabs[kept.length > 0 ? tabs.length - 1 : 0].id);
		generation++;
		return true;
	}

	/** Persists the current tabs for a user and workspace. Never throws. */
	function persist(userId: string, workspaceId: string): Promise<void> {
		return saveDrafts(userId, workspaceId, tabs);
	}

	function resetTabs() {
		hydratedKey = '';
		tabs.splice(0, tabs.length, emptyTab('1'));
		setActiveId('1');
		counter = 1;
		// An insert, generate or run asked for before the reset must not land in
		// the new tabs.
		pendingInsert = null;
		pendingGenerate = null;
		pendingRun = null;
		generation++;
	}

	return {
		get tabs() {
			return tabs;
		},
		get activeId() {
			return activeId;
		},
		get activeTab() {
			return activeTab;
		},
		get pendingInsert() {
			return pendingInsert;
		},
		get pendingGenerate() {
			return pendingGenerate;
		},
		get pendingRun() {
			return pendingRun;
		},
		get referenceScope() {
			return referenceScope;
		},
		get dirty() {
			return dirty;
		},
		/** How many times the active tab changed; see `setActiveId`. */
		get activations() {
			return activations;
		},
		get generation() {
			return generation;
		},
		activate,
		addTab,
		closeTab,
		openSavedQuery,
		markSaved,
		updateSql,
		insert,
		generateSql,
		consumeGenerate,
		consumeInsert,
		setReferenceScope,
		setTarget,
		setExecution,
		clearExecution,
		renameTab,
		moveTab,
		openExecution,
		hydrate,
		persist,
		resetTabs
	};
}

export const editor = createEditorStore();
