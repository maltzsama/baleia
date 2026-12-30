<script lang="ts">
	import PlusIcon from '@lucide/svelte/icons/plus';
	import XIcon from '@lucide/svelte/icons/x';
	import CircleQuestionMarkIcon from '@lucide/svelte/icons/circle-question-mark';
	import PlayIcon from '@lucide/svelte/icons/play';
	import BanIcon from '@lucide/svelte/icons/ban';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import CircleXIcon from '@lucide/svelte/icons/circle-x';
	import ClockIcon from '@lucide/svelte/icons/clock';
	import LoaderCircleIcon from '@lucide/svelte/icons/loader-circle';
	import { m } from '#lib/paraglide/messages.js';
	import { formatKeys } from '#lib/util/keys.js';
	import { hashText } from '#lib/util/hash.js';
	import { goto } from '$app/navigation';
	import { onMount, untrack } from 'svelte';
	import { browser } from '$app/env';
	import { basicSetup } from 'codemirror';
	import { EditorView, keymap } from '@codemirror/view';
	import { EditorState, Compartment, Prec } from '@codemirror/state';
	import { indentWithTab } from '@codemirror/commands';
	import { sql as sqlLanguage } from '@maltzsama/lang-sql';
	import { autocompletion, closeCompletion, snippet } from '@codemirror/autocomplete';

	import { apiErrorMessage, client } from '#lib/api/client.js';
	import { fieldErrorMessage, type ApiErrorBody } from '#lib/api/errors.js';
	import {
		editor,
		type EditorGenerate,
		type EditorTab,
		type RunStatus
	} from '#lib/stores/editor.svelte.js';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import { savedQueries, type SavedQuery } from '#lib/stores/savedQueries.svelte.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { catalogAccessStore } from '#lib/stores/catalogAccess.svelte.js';
	import { registerProvider, unregisterProvider } from '#lib/palette/registry.js';
	import { modelPaletteProvider } from '#lib/semantic/palette.js';
	import { exploreLinkOf } from '#lib/semantic/explore.js';
	import { MAX_DRAFT_SQL } from '#lib/workbench/drafts.js';
	import type { Conflict } from '#lib/workbench/conflict.js';
	import CommandPalette from '#lib/workbench/CommandPalette.svelte';
	import SaveConflictDialog from '#lib/workbench/SaveConflictDialog.svelte';
	import SaveViewDialog from '#lib/workbench/SaveViewDialog.svelte';
	import { assistantUi, type ContextOffer } from '#lib/assistant/ui.svelte.js';
	import { mayCreateRetriever, startRetriever } from '#lib/retrievers/start.js';
	import SaveQueryDialog from '#lib/workbench/SaveQueryDialog.svelte';
	import EngineNotice from '#lib/workbench/EngineNotice.svelte';
	import { withheldText, type WithheldCatalog } from '#lib/workbench/withheld.js';
	import { plural } from '#lib/i18n/plural.js';
	import SplitHandle from '#lib/workbench/SplitHandle.svelte';
	import ParametersPanel from '#lib/workbench/ParametersPanel.svelte';
	import {
		findParameterNames,
		newState,
		parameterOfField,
		valuesFor
	} from '#lib/workbench/queryParams.js';
	import MenuButton from '#lib/ui/MenuButton.svelte';
	import { SPLIT_DEFAULT, loadSplit } from '#lib/workbench/split.js';
	import { resolveTheme } from '#lib/workbench/theme.js';
	import { editorTheme } from '#lib/workbench/editorTheme.svelte.js';
	import { editorSettings } from '#lib/workbench/editorPrefs.js';
	import { preferences } from '#lib/stores/preferences.svelte.js';
	import {
		codemirrorDialect,
		loadDialect,
		clearEnginesCache,
		loadWorkspaceEngines,
		type Dialect,
		type WorkspaceEngine,
		type WorkspaceTarget
	} from '#lib/engines/client.js';
	import { loadNamespaces, loadTable } from '#lib/metadata/client.js';
	import { searchPaletteProvider } from '#lib/search/palette.js';
	import { sqlCompletionSources, type CompletionScope } from '#lib/workbench/sqlCompletion.js';
	import { generateDml, stripSnippet } from '#lib/workbench/sqlTemplates.js';
	import { signatureHelp } from '#lib/workbench/signatureHelp.js';
	import { hoverDetails } from '#lib/workbench/hoverInfo.js';
	import type { TableRef } from '#lib/metadata/client.js';
	import { statementSpanAt } from '#lib/workbench/sqlContext.js';
	import { TABLE_DRAG_TYPE } from '#lib/workbench/tableDrag.js';
	import {
		DEFAULT_TARGET_DIALECT,
		formatSQL as formatSql,
		defaultTargetDialect,
		SqlToolLoadError,
		statementSpans
	} from '#lib/workbench/sqlingo.js';
	import { completionConfig, completionTheme } from '#lib/workbench/completionTheme.js';
	import ConvertSqlDialog from '#lib/workbench/ConvertSqlDialog.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Input from '#lib/ui/Input.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import ExecutionDetails from '#lib/run/ExecutionDetails.svelte';
	import FavoriteButton from '#lib/favorites/FavoriteButton.svelte';
	import ResultsPanel from './ResultsPanel.svelte';
	import type { Resource } from '#lib/authz/can.js';
	import RunPanel from '#lib/run/RunPanel.svelte';
	import { executionLink } from '#lib/history/link.js';
	import {
		applyEvent,
		engineMessage,
		initialRunState,
		orderedStatements,
		type RunState
	} from '#lib/run/reducer.js';
	import { errorMarkExtension, setErrorMark, type ErrorMark } from '#lib/workbench/errorMark.js';
	import { locateError } from '#lib/workbench/errorPosition.js';
	import {
		terminalStatus,
		subscribeExecution,
		type ExecutionEvent,
		type ExecutionStream
	} from '#lib/results/stream.js';

	let editorView: EditorView;
	// Set on unmount: a pending metadata load must not write to the detached view.
	let unmounted = false;
	let editorEl: HTMLDivElement;
	let editorReady = $state(false);
	const themeCompartment = new Compartment();
	const settingsCompartment = new Compartment();
	const dialectCompartment = new Compartment();
	const readOnlyCompartment = new Compartment();

	const tabs = $derived(editor.tabs);
	const activeIdx = $derived(
		Math.max(
			0,
			editor.tabs.findIndex((tab) => tab.id === editor.activeId)
		)
	);
	let { onopentable }: { onopentable?: (table: TableRef) => void } = $props();

	const activeTab = $derived(editor.activeTab);

	// `:name` parameters of the active tab (#1216): an input for each, created
	// here so the panel only reads. A value typed is kept for the tab's life and
	// never persisted.
	const paramNames = $derived(findParameterNames(activeTab.sql));
	$effect(() => {
		const tab = activeTab;
		const names = paramNames;
		untrack(() => {
			for (const name of names) {
				if (!tab.params[name]) tab.params[name] = newState();
			}
		});
	});

	// Runs are per tab (#413): a run in one tab neither blocks Run nor shows
	// its status in another, and each tab keeps its own event stream.
	let runs = $state<Record<string, RunState>>({});
	let executingTabs = $state<Record<string, boolean>>({});
	// A run that never started: the tab's execution id is still the one before it.
	let notStartedTabs = $state<Record<string, boolean>>({});
	let rerunStartingTabs = $state<Record<string, boolean>>({});
	// Not state: the streams never feed the template.
	const streams: Record<string, ExecutionStream> = {};
	// Runs started here, or found still going, whose end may move their tab (#1451),
	// and the move under way per tab, which the next run waits for.
	// Each keeps the target the tab had when the run started, and how many times
	// the user had picked one: picking another and then the same again is a change.
	type RunStart = { bindingId: string; schema: string; picks: number };
	const followed: Record<string, RunStart> = {};
	// What the API allows on each run, by execution id: it says whether the rows
	// may be asked for.
	let runAccess = $state<Record<string, Resource>>({});
	const settling: Record<string, Promise<void>> = {};
	const picks: Record<string, number> = {};
	// Read out by screen readers: a select changed by code is not.
	let targetMoved = $state('');
	const executing = $derived(!!executingTabs[activeTab.id]);
	// Only the run of the tab's current execution, never a stale one.
	const runState = $derived.by(() => {
		const run = runs[activeTab.id];
		return run && run.executionId === activeTab.executionId ? run : null;
	});
	// Where an engine error is in the tab (#1204). `origins` is what each tab's
	// current run was started from: the text that was sent and where it sits in the
	// tab. `marks` is the place found for the failed statement, kept per tab and
	// put back when the tab is shown again, as long as the text is the one that ran.
	type RunOrigin = {
		executionId: string;
		doc: string;
		submitted: string;
		docFrom: number;
		dialect: string | undefined;
	};
	type PlacedMark = ErrorMark & {
		executionId: string;
		position: number;
		doc: string;
		line: number;
		column: number;
	};
	const origins: Record<string, RunOrigin> = {};
	let marks = $state<Record<string, PlacedMark>>({});
	// Set while the document is swapped for another tab's, which is not an edit.
	let swapping = false;
	// The statements of the active tab's run whose error could be placed in the text.
	const located = $derived.by(() => {
		const mark = marks[activeTab.id];
		return mark && mark.executionId === activeTab.executionId
			? { [mark.position]: { line: mark.line, column: mark.column } }
			: {};
	});
	let baseTitle = '';
	let dark = $state(browser && document.body.classList.contains('dark'));
	let cursorLine = $state(1);
	let cursorCol = $state(1);
	// The results area's share of the workbench height, resizable (#395).
	let resultsPct = $state(browser ? loadSplit() : SPLIT_DEFAULT);
	let rootEl: HTMLDivElement | undefined = $state();

	const workspaceId = $derived(workspaceStore.current?.id || '');
	let targets = $state<WorkspaceTarget[]>([]);
	let engines = $state<WorkspaceEngine[]>([]);
	let targetError = $state('');
	let dialect = $state<Dialect | null>(null);
	let namespaces = $state<string[][]>([]);
	let namespacesError = $state('');
	// Bumped by the retry button of the namespace error surface.
	let namespacesRetry = $state(0);

	let saveOpen = $state(false);
	let detailsOpen = $state(false);
	let convertOpen = $state(false);
	let convertMode = $state<'convert' | 'optimize'>('convert');
	let convertSql = $state('');
	let convertTarget = $state(DEFAULT_TARGET_DIALECT);
	let saveMode = $state<'save' | 'copy'>('save');
	let savePrefill = $state('');
	let conflict = $state<Conflict | null>(null);
	let conflictOpen = $state(false);
	let closingIdx = $state<number | null>(null);
	let closeOpen = $state(false);
	// The tab "Save" on the close dialog closes once it is saved (#411).
	let closeAfterSave: string | null = null;
	let paletteOpen = $state(false);
	let paletteMode = $state<'commands' | 'quick'>('commands');
	let shortcutsOpen = $state(false);
	// The target a tab had before the workspace stopped offering it, and whether
	// its saved query pointed to one that is gone.
	let lostTargets = $state<Record<string, { bindingId: string; saved: boolean }>>({});
	// Catalogs left out of the targets, kept with the workspace they were read for.
	let leftOut = $state<{ workspaceId: string; items: WithheldCatalog[] }>({
		workspaceId: '',
		items: []
	});
	let hydratedFor = $state('');
	const userId = $derived(authStore.user?.id ?? '');

	// ── Target resolution ────────────────────────────────────────────────
	const selectedTarget = $derived(targets.find((t) => t.binding_id === activeTab.bindingId));
	const activeEngineId = $derived(selectedTarget?.engine_id ?? '');
	const selectedEngine = $derived(engines.find((e) => e.id === activeEngineId));
	let leftOutFailed = $state(false);
	let leftOutRetry = $state(0);
	// One that is a target by now is not left out, whatever the last answer says.
	const withheld = $derived(
		leftOut.workspaceId === workspaceId
			? leftOut.items.filter((item) => !targets.some((t) => t.binding_id === item.binding_id))
			: []
	);
	const lostTarget = $derived(lostTargets[activeTab.id]);
	const savedTargetGone = $derived(
		!!lostTarget?.saved && !targets.some((t) => t.binding_id === activeTab.savedBindingId)
	);
	const withheldTarget = $derived(
		withheld.find((item) => item.binding_id === (lostTarget?.bindingId ?? activeTab.bindingId))
	);
	// A query saved from Explore re-opens there (#121).
	const exploreLink = $derived(exploreLinkOf(activeTab?.sql ?? ''));

	function openInExplore() {
		if (!exploreLink) return;
		flushSql();
		// The link is the explore query the tab was saved from, not a route.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(exploreLink);
	}

	const engineChoices = $derived.by(() => {
		const out: { id: string; name: string; kind: string }[] = [];
		for (const target of targets) {
			if (out.some((choice) => choice.id === target.engine_id)) continue;
			out.push({ id: target.engine_id, name: target.engine_name, kind: target.engine_kind });
		}
		return out;
	});

	// Where the document stands: never saved, saved with edits on top, or saved and unchanged.
	const saveState = $derived<'new' | 'modified' | 'saved'>(
		activeTab.savedId === null ? 'new' : activeTab.dirty ? 'modified' : 'saved'
	);

	const catalogChoices = $derived(targets.filter((target) => target.engine_id === activeEngineId));
	const canChooseSchema = $derived((selectedEngine?.capabilities?.namespace_depth ?? 0) > 0);
	const sessionSchema = $derived(selectedEngine?.capabilities?.session_schema ?? true);
	const canExplain = $derived(selectedEngine?.capabilities?.supports_explain ?? true);
	const canCancel = $derived(selectedEngine?.capabilities?.supports_cancel ?? true);

	// The newest targets request wins: a slow response for a workspace the user has
	// left, or an older refresh, must not overwrite what a newer request loaded.
	let targetsRequest = 0;
	// Whether the current workspace has loaded its targets at least once.
	let targetsReady = false;
	// The request that fills `targets`, for what must wait for them.
	let targetsLoading: Promise<void> = Promise.resolve();

	async function loadTargets(wid: string) {
		const request = ++targetsRequest;
		targetsReady = false;
		targets = [];
		targetError = '';
		// Tab ids repeat from one workspace to the next.
		lostTargets = {};
		if (!wid) return;
		try {
			const [{ data, error }, loadedEngines] = await Promise.all([
				client.GET('/workspaces/{id}/targets', { params: { path: { id: wid } } }),
				loadWorkspaceEngines(wid).catch(() => [] as WorkspaceEngine[])
			]);
			if (request !== targetsRequest) return;
			if (error)
				throw new Error(apiErrorMessage(error, m.components_queryeditor_failed_to_load_targets()));
			targets = data ?? [];
			engines = loadedEngines;
			targetsReady = true;
		} catch (e) {
			if (request !== targetsRequest) return;
			targetError = apiErrorMessage(e);
		}
	}

	$effect(() => {
		void workspaceStore.load();
	});

	$effect(() => {
		targetsLoading = loadTargets(workspaceId);
	});

	// Read again after a catalog access change, as the targets are.
	$effect(() => {
		const wid = workspaceId;
		void catalogAccessStore.version;
		void leftOutRetry;
		leftOutFailed = false;
		if (!wid) return;
		let cancelled = false;
		client
			.GET('/workspaces/{id}/withheld-catalogs', { params: { path: { id: wid } } })
			.then(({ data }) => {
				if (cancelled) return;
				if (data) leftOut = { workspaceId: wid, items: data };
				else leftOutFailed = true;
			})
			.catch(() => {
				if (!cancelled) leftOutFailed = true;
			});
		return () => {
			cancelled = true;
		};
	});

	/**
	 * Refetches the targets after a catalog access change, here or in another tab
	 * (#975). The current targets stay on screen meanwhile; a failed refresh keeps
	 * them.
	 */
	async function refreshTargets(wid: string) {
		if (!wid) return;
		const request = ++targetsRequest;
		// A grant can change the dialects and engine functions cached for the session.
		clearEnginesCache();
		try {
			const [{ data }, loadedEngines] = await Promise.all([
				client.GET('/workspaces/{id}/targets', { params: { path: { id: wid } } }),
				loadWorkspaceEngines(wid).catch(() => null)
			]);
			if (request !== targetsRequest) return;
			if (data) {
				targets = data;
				targetsReady = true;
			}
			if (loadedEngines) engines = loadedEngines;
			if (data) return;
		} catch {
			if (request !== targetsRequest) return;
		}
		// The refresh failed. It may have invalidated a first load still in flight:
		// with no targets yet, load them the full way so the editor is not left bare.
		if (!targetsReady) await loadTargets(wid);
	}

	// Only a change after this editor mounted refreshes: the mount loads its own.
	let seenAccessVersion = catalogAccessStore.version;
	$effect(() => {
		const version = catalogAccessStore.version;
		if (version === seenAccessVersion) return;
		seenAccessVersion = version;
		targetsLoading = refreshTargets(untrack(() => workspaceId));
	});

	// Drafts are per user × workspace (#112).
	$effect(() => {
		const uid = userId;
		const wid = workspaceId;
		if (!uid || !wid) return;
		const key = `${uid}.${wid}`;
		if (hydratedFor === key) return;
		hydratedFor = key;
		// The runs come back on every mount: leaving the workbench closed their streams.
		void editor.hydrate(uid, wid).then(() => restoreRuns(wid, editor.generation));
	});

	// Debounced persistence. Reading the fields makes edits reschedule it.
	$effect(() => {
		const uid = userId;
		const wid = workspaceId;
		const snapshot = editor.tabs
			.map(
				(tab) =>
					`${tab.id}:${tab.name}:${tab.sql}:${tab.bindingId}:${tab.schema}:${tab.dirty}:${tab.executionId}:${tab.explain}:${tab.runSqlHash}`
			)
			.join('|');
		void snapshot;
		if (!uid || !wid) return;
		const timer = setTimeout(() => {
			void editor.persist(uid, wid);
		}, 500);
		return () => clearTimeout(timer);
	});

	// A read-only tab still runs queries but cannot edit the SQL.
	$effect(() => {
		if (!editorView) return;
		editorView.dispatch({
			effects: readOnlyCompartment.reconfigure(EditorState.readOnly.of(activeTab.readOnly))
		});
	});

	// A tab without a target starts on the workspace default, else the first.
	$effect(() => {
		const tab = activeTab;
		if (!tab || targets.length === 0) return;
		if (tab.bindingId && targets.some((t) => t.binding_id === tab.bindingId)) return;
		const saved = !!tab.savedBindingId && !targets.some((t) => t.binding_id === tab.savedBindingId);
		const bindingId = tab.bindingId || (saved ? (tab.savedBindingId ?? '') : '');
		if (bindingId) lostTargets[tab.id] = { bindingId, saved };
		const ws = workspaceStore.current;
		const pick = targets.find((t) => t.binding_id === ws?.default_binding_id) ?? targets[0];
		editor.setTarget(tab.id, pick.binding_id, tab.schema || ws?.default_schema || '');
	});

	// The dialect's function list follows the selected engine.
	$effect(() => {
		const name = selectedEngine?.dialect?.name;
		const wid = workspaceId;
		void wid;
		if (!name) {
			dialect = null;
			return;
		}
		let cancelled = false;
		loadDialect(name)
			.then((loaded) => {
				if (!cancelled) dialect = loaded;
			})
			.catch(() => {
				if (!cancelled) dialect = null;
			});
		return () => {
			cancelled = true;
		};
	});

	// Namespaces of the selected catalog feed the schema picker.
	$effect(() => {
		void namespacesRetry;
		const catalogId = selectedTarget?.catalog_id;
		const depth = selectedEngine?.capabilities?.namespace_depth ?? 0;
		namespaces = [];
		namespacesError = '';
		if (!catalogId || depth <= 0 || !workspaceId) return;
		let cancelled = false;
		loadNamespaces(workspaceId, catalogId, [])
			.then((list) => {
				if (!cancelled) namespaces = list.items.map((item) => item.path);
			})
			.catch((e) => {
				if (!cancelled) namespacesError = apiErrorMessage(e);
			});
		return () => {
			cancelled = true;
		};
	});

	/** The user chose where the tab runs. */
	function pickTarget(bindingId: string, schema: string) {
		const id = editor.activeId;
		picks[id] = (picks[id] ?? 0) + 1;
		editor.setTarget(id, bindingId, schema, true);
	}

	function selectEngine(engineId: string) {
		const candidates = targets.filter((t) => t.engine_id === engineId);
		const pick =
			candidates.find((t) => t.catalog_name === selectedTarget?.catalog_name) ?? candidates[0];
		if (pick) pickTarget(pick.binding_id, '');
		delete lostTargets[editor.activeId];
	}

	function selectCatalog(bindingId: string) {
		pickTarget(bindingId, workspaceStore.current?.default_schema ?? '');
		delete lostTargets[editor.activeId];
	}

	function selectSchema(schema: string) {
		pickTarget(activeTab.bindingId, schema);
	}

	function switchTab(idx: number) {
		flushSql();
		editor.activate(tabs[idx].id);
	}

	function newTab() {
		flushSql();
		editor.addTab();
	}

	function closeTab(idx: number) {
		flushSql();
		const tab = tabs[idx];
		if (!tab) return;
		if (tab.dirty) {
			closingIdx = idx;
			closeOpen = true;
			return;
		}
		removeTab(tab.id);
	}

	/** Whether the tab is still open, e.g. after awaiting a request. */
	function isOpen(id: string): boolean {
		return editor.tabs.some((tab) => tab.id === id);
	}

	/** Closes a tab and drops its run and event stream. */
	function removeTab(id: string) {
		if (tabs.length <= 1) return;
		streams[id]?.close();
		delete streams[id];
		delete runs[id];
		delete executingTabs[id];
		delete tabButtons[id];
		delete origins[id];
		delete marks[id];
		editor.closeTab(id);
	}

	function discardAndClose() {
		if (closingIdx === null) return;
		flushSql();
		const id = tabs[closingIdx]?.id;
		if (id) removeTab(id);
		closingIdx = null;
		closeOpen = false;
	}

	// Save opens on the tab being closed, which stays open until it is saved:
	// cancelling the save keeps it and its SQL (#411).
	function saveAndClose() {
		if (closingIdx === null) return;
		const idx = closingIdx;
		const tab = tabs[idx];
		closingIdx = null;
		closeOpen = false;
		if (!tab) return;
		if (tab.id !== editor.activeId) switchTab(idx);
		openSave(tab.readOnly ? 'copy' : 'save');
		closeAfterSave = tab.id;
	}

	// A save that ends without saving (cancelled, or a conflict dismissed)
	// forgets the pending close. A conflict hands over from one dialog to the
	// other, so the check waits for both to settle.
	function settleCloseAfterSave() {
		queueMicrotask(() => {
			if (!saveOpen && !conflictOpen) closeAfterSave = null;
		});
	}

	function isTextTarget(target: EventTarget | null): boolean {
		const el = target as HTMLElement | null;
		if (!el) return false;
		return !!el.closest('input, textarea, select, [contenteditable="true"], .cm-editor');
	}

	// The workbench shortcuts, one list for both places they can fire. Outside the
	// editor the window handler below matches them; inside it the CodeMirror keymap
	// does, at the highest precedence, because the window handler leaves a focused
	// editor alone (#1197). `Mod` is Cmd on a Mac and Ctrl elsewhere, so Ctrl-K, Ctrl-P
	// and Ctrl-E keep CodeMirror's own emacs-style meaning on a Mac.
	type Shortcut = { key: string; run: () => void };
	function shortcuts(): Shortcut[] {
		return [
			{ key: 'Mod-s', run: () => openSave('save') },
			{ key: 'Shift-Mod-s', run: () => openSave('copy') },
			{
				key: 'Mod-p',
				run: () => {
					paletteMode = 'quick';
					paletteOpen = true;
				}
			},
			{
				key: 'Mod-k',
				run: () => {
					paletteMode = 'commands';
					paletteOpen = true;
				}
			},
			{ key: 'Mod-e', run: () => void explainQuery() },
			{ key: 'Shift-Alt-f', run: () => void formatSQL() },
			{ key: 'Alt-n', run: () => newTab() },
			{ key: 'Alt-w', run: () => closeTab(activeIdx) }
		];
	}

	function onGlobalKeydown(event: KeyboardEvent) {
		if (isTextTarget(event.target)) return;
		// A modal dialog keeps its keys: a focused button in it is not a text target,
		// but Alt-N or Alt-W must not change the tabs behind it.
		if (document.querySelector('dialog[open]')) return;
		const mod = event.metaKey || event.ctrlKey;
		const key = event.key.toLowerCase();
		const [save, copy, quick, commands, explain, format, add, close] = shortcuts();
		let match: Shortcut | undefined;
		if (mod && key === 's') match = event.shiftKey ? copy : save;
		else if (mod && key === 'p') match = quick;
		else if (mod && key === 'k') match = commands;
		else if (mod && key === 'e') match = explain;
		else if (event.shiftKey && event.altKey && key === 'f') match = format;
		else if (event.altKey && key === 'n') match = add;
		else if (event.altKey && key === 'w') match = close;
		if (match) {
			event.preventDefault();
			match.run();
		} else if (event.key === '?') {
			shortcutsOpen = true;
		}
	}

	function onBeforeUnload(event: BeforeUnloadEvent) {
		flushSql();
		if (editor.dirty) {
			event.preventDefault();
			event.returnValue = '';
		}
	}

	/** Inserts the SQL a metric renders to, for the active tab's binding. */
	async function insertMetricSql(metricId: string) {
		try {
			const tabBinding = editor.activeTab?.bindingId ?? '';
			const { data: rendered, error } = await client.GET(
				'/workspaces/{id}/semantic/metrics/{metric_id}/sql',
				{
					params: {
						path: { id: workspaceId, metric_id: metricId },
						query: tabBinding ? { binding_id: tabBinding } : {}
					}
				}
			);
			if (error || !rendered?.sql)
				throw new Error(apiErrorMessage(error, m.metrics_detail_could_not_load_the_metric()));
			editor.insert(rendered.sql);
		} catch (e) {
			activeTab.errorMsg = apiErrorMessage(e);
		}
	}

	function registerPalette() {
		registerProvider({
			id: 'actions',
			label: m.components_queryeditor_actions(),
			search: (query) => {
				const q = query.toLowerCase();
				return [
					{ id: 'run-all', label: m.components_queryeditor_run_all(), run: () => void runAll() },
					{
						id: 'run-current',
						label: m.components_queryeditor_run_current_statement(),
						run: () => void runCurrent()
					},
					{ id: 'format', label: m.components_queryeditor_format_sql(), run: formatSQL },
					{
						id: 'convert',
						label: m.components_queryeditor_convert_sql(),
						run: () => openConvert('convert')
					},
					{
						id: 'optimize',
						label: m.components_queryeditor_optimize_sql(),
						run: () => openConvert('optimize')
					},
					{
						id: 'explain',
						label: m.components_queryeditor_explain_current_query(),
						run: () => void explainQuery()
					},
					{ id: 'new-tab', label: m.components_queryeditor_new_tab(), run: newTab },
					{
						id: 'rename-tab',
						label: m.components_queryeditor_rename_tab(),
						run: () => openRename(activeTab)
					},
					{ id: 'save', label: m.components_queryeditor_save(), run: () => openSave('save') },
					{
						id: 'save-view',
						label: m.saveview_action(),
						run: () => void saveAsView()
					},
					{
						id: 'save-copy',
						label: m.components_queryeditor_save_as_a_copy(),
						run: () => openSave('copy')
					},
					{
						id: 'quick-open',
						label: m.components_queryeditor_quick_open_a_saved_query(),
						run: () => {
							paletteMode = 'quick';
							paletteOpen = true;
						}
					},
					{
						id: 'shortcuts',
						label: m.components_queryeditor_keyboard_shortcuts(),
						run: () => (shortcutsOpen = true)
					}
				]
					.filter((action) => action.label.toLowerCase().includes(q))
					.map((action) => ({ ...action, group: m.components_queryeditor_actions() }));
			}
		});
		registerProvider({
			id: 'queries',
			label: m.components_queryeditor_saved_queries(),
			quick: true,
			quickOnly: true,
			search: async (query) => {
				if (workspaceId && savedQueries.workspaceId !== workspaceId)
					await savedQueries.reload(workspaceId);
				const q = query.trim().toLowerCase();
				return savedQueries.list
					.filter(
						(item) =>
							!q || item.name.toLowerCase().includes(q) || item.slug.toLowerCase().includes(q)
					)
					.slice(0, 20)
					.map((item) => ({
						id: `query-${item.id}`,
						label: item.name,
						detail: item.slug,
						group: m.components_queryeditor_saved_queries(),
						run: () => {
							// Switching tabs must flush the pending SQL sync first,
							// or the last keystrokes land on the wrong tab (#729).
							flushSql();
							editor.openSavedQuery(item, !savedQueries.canEdit(item.space_id));
						}
					}));
			}
		});
		registerProvider(
			searchPaletteProvider({
				workspaceId: () => workspaceId,
				insert: (text) => editor.insert(text),
				openSavedQuery: async (id) => {
					if (workspaceId && savedQueries.workspaceId !== workspaceId)
						await savedQueries.reload(workspaceId);
					const query = savedQueries.list.find((item) => item.id === id);
					if (!query) return false;
					// Switching tabs must flush the pending SQL sync first (#729).
					flushSql();
					editor.openSavedQuery(query, !savedQueries.canEdit(query.space_id));
					return true;
				},
				insertMetric: insertMetricSql,
				// The path comes from the search result and may carry a query.
				// eslint-disable-next-line svelte/no-navigation-without-resolve
				navigate: (href) => void goto(href)
			})
		);
		registerProvider(
			modelPaletteProvider({
				workspaceId: () => workspaceId,
				bindingId: () => editor.activeTab?.bindingId ?? '',
				insert: (sql) => editor.insert(sql)
			})
		);
	}

	// Mirrors the store's active tab into CodeMirror when another component
	// (a saved query, the route) changes the selection, or when the drafts
	// replace the tabs under the same id.
	let syncedTabId = $state('');
	let syncedGeneration = 0;
	$effect(() => {
		const id = editor.activeId;
		const generation = editor.generation;
		if (!editorView || (id === syncedTabId && generation === syncedGeneration)) return;
		// A genuine tab switch with a pending SQL sync saves the outgoing tab
		// before the view is replaced, so its last keystrokes are not lost
		// (#729). A drafts generation change replaces the whole document, so it
		// must not flush the stale view back over it.
		if (id !== syncedTabId && generation === syncedGeneration && sqlSyncTimer) flushSql();
		syncedTabId = id;
		syncedGeneration = generation;
		const sql = editor.activeTab?.sql ?? '';
		// The mark belongs to the tab it was found for, and only while the text is the
		// text that ran: the swap carries the new tab's mark, or clears the old one.
		const mark = untrack(() => markFor(id, sql));
		swapping = true;
		try {
			editorView.dispatch({
				changes:
					editorView.state.doc.toString() !== sql
						? { from: 0, to: editorView.state.doc.length, insert: sql }
						: undefined,
				effects: setErrorMark.of(mark)
			});
		} finally {
			swapping = false;
		}
	});

	/** The editor mark of a tab, when the text it would show on is the one that ran. */
	function markFor(tabId: string, doc: string): ErrorMark | null {
		const mark = marks[tabId];
		if (!mark || mark.doc !== doc) return null;
		return { from: mark.from, to: mark.to, message: mark.message };
	}

	function clearMark(tabId: string) {
		delete origins[tabId];
		if (!marks[tabId]) return;
		delete marks[tabId];
		if (tabId === syncedTabId && editorView)
			editorView.dispatch({ effects: setErrorMark.of(null) });
	}

	// Switching engine re-configures the grammar without remounting the editor.
	$effect(() => {
		const base = selectedEngine?.dialect?.codemirror_base;
		void base;
		if (!editorView) return;
		editorView.dispatch({
			effects: dialectCompartment.reconfigure(
				sqlLanguage({ dialect: codemirrorDialect(base), upperCaseKeywords: true })
			)
		});
	});

	// ── Autocomplete (#383) ──────────────────────────────────────────────
	// The source reads the active tab's target on every request, so switching
	// catalog, schema or engine needs no reconfiguration.
	const completionScope = $derived<CompletionScope | null>(
		selectedTarget
			? {
					workspaceId,
					catalogId: selectedTarget.catalog_id,
					bindingId: selectedTarget.binding_id,
					engineCatalog: selectedTarget.engine_catalog_name,
					namespaceDepth: selectedEngine?.capabilities?.namespace_depth ?? 0,
					schema: activeTab.schema || workspaceStore.current?.default_schema || '',
					dialect: dialect?.name ?? '',
					cmDialect: codemirrorDialect(selectedEngine?.dialect?.codemirror_base),
					upperCase: true
				}
			: null
	);
	const complete = sqlCompletionSources(() => completionScope);

	// The Inspector's SQL reference asks the API about the target of the active
	// tab (#979); the editor is the one that knows it.
	$effect(() => {
		editor.setReferenceScope(
			completionScope
				? {
						workspaceId: completionScope.workspaceId,
						catalogId: completionScope.catalogId,
						bindingId: completionScope.bindingId
					}
				: null
		);
	});
	// Only on unmount: a rerun of the effect above must not blank the scope.
	$effect(() => () => editor.setReferenceScope(null));

	// The live document lives in CodeMirror; `tab.sql` is a debounced mirror so a
	// burst of keystrokes does not serialize the whole doc, rebuild the draft
	// snapshot and compare `dirty` on every keypress (#233). It is flushed on blur
	// and before any action that reads or switches the tab (save, close, switch).
	let sqlSyncTimer: ReturnType<typeof setTimeout> | undefined;

	function flushSql() {
		if (!editorView || unmounted) return;
		if (sqlSyncTimer) {
			clearTimeout(sqlSyncTimer);
			sqlSyncTimer = undefined;
		}
		// The view holds the tab it last mirrored, which lags the store's active
		// tab until the sync effect runs: never write one tab's SQL into another.
		editor.updateSql(syncedTabId, editorView.state.doc.toString());
	}

	function scheduleSqlSync() {
		if (sqlSyncTimer) return;
		sqlSyncTimer = setTimeout(() => {
			sqlSyncTimer = undefined;
			// Write to the tab the view is actually mirroring, not the store's
			// active tab: a switch without flush would otherwise mix them (#729).
			if (editorView) editor.updateSql(syncedTabId, editorView.state.doc.toString());
		}, 150);
	}

	onMount(() => {
		registerPalette();
		window.addEventListener('keydown', onGlobalKeydown, true);
		window.addEventListener('beforeunload', onBeforeUnload);
		document.addEventListener('visibilitychange', onVisibility);
		const observer = new MutationObserver(() => {
			dark = document.body.classList.contains('dark');
		});
		observer.observe(document.body, { attributes: true, attributeFilter: ['class'] });

		const extensions = [
			basicSetup,
			// The base theme tints the active line (#cceeff44 in light mode); over
			// an installed palette that tint drops some tokens below WCAG AA
			// (GitHub light's keyword goes 4.57:1 -> 4.33:1), so the line keeps
			// the theme's own background and the gutter carries the cue (#1188).
			EditorView.theme({ '&.cm-editor .cm-activeLine': { backgroundColor: 'transparent' } }),
			// The run keys outrank basicSetup's defaultKeymap, which binds
			// Mod-Enter to insertBlankLine: it won, and ⌘/Ctrl+Enter only added
			// a line (#395).
			Prec.highest(
				keymap.of([
					{
						key: 'Mod-Enter',
						run: () => {
							void runCurrent();
							return true;
						}
					},
					{
						key: 'Shift-Mod-Enter',
						run: () => {
							void runAll();
							return true;
						}
					},
					// Returning true makes CodeMirror cancel the browser's own action
					// (save page, print, search), as the window handler does outside.
					...shortcuts().map(({ key, run }) => ({
						key,
						preventDefault: true,
						run: () => {
							run();
							return true;
						}
					}))
				])
			),
			keymap.of([indentWithTab]),
			dialectCompartment.of(
				sqlLanguage({ dialect: codemirrorDialect(undefined), upperCaseKeywords: true })
			),
			readOnlyCompartment.of(EditorState.readOnly.of(false)),
			autocompletion({ ...completionConfig, override: complete }),
			completionTheme,
			EditorView.domEventHandlers({
				dragover: (event) => {
					if (!event.dataTransfer?.types.includes(TABLE_DRAG_TYPE)) return false;
					event.preventDefault();
					event.dataTransfer.dropEffect = 'copy';
					return true;
				},
				drop: (event, view) => {
					const reference = event.dataTransfer?.getData(TABLE_DRAG_TYPE);
					if (!reference) return false;
					event.preventDefault();
					if (view.state.readOnly) return true;
					const pos = view.posAtCoords({ x: event.clientX, y: event.clientY });
					if (pos == null) return false;
					view.focus();
					view.dispatch({
						changes: { from: pos, insert: reference },
						selection: { anchor: pos + reference.length },
						userEvent: 'input.drop'
					});
					return true;
				}
			}),
			signatureHelp(() => completionScope),
			hoverDetails(() => completionScope, {
				tabKey: () => activeTab.id,
				openTable: (table) => onopentable?.(table)
			}),
			EditorView.contentAttributes.of({ 'aria-label': m.components_queryeditor_sql_editor() }),
			themeCompartment.of(resolveTheme(editorTheme.themeId, dark)),
			settingsCompartment.of(
				editorSettings({
					fontSize: preferences.fontSize,
					tabSize: preferences.tabSize,
					wrap: preferences.wrap
				})
			),
			errorMarkExtension,
			EditorView.updateListener.of((update) => {
				if (update.docChanged) {
					scheduleSqlSync();
					// An edit moves the text the error was found in: the mark is gone with it
					// (the editor clears its own), and so is the way to jump to it.
					if (!swapping && marks[syncedTabId]) delete marks[syncedTabId];
				}
				if (update.focusChanged && !editorView.hasFocus) {
					flushSql();
				}
				if (update.selectionSet || update.docChanged) {
					const head = update.state.selection.main.head;
					const line = update.state.doc.lineAt(head);
					cursorLine = line.number;
					cursorCol = head - line.from + 1;
				}
			})
		];

		const state = EditorState.create({ doc: editor.activeTab?.sql ?? '', extensions });
		editorView = new EditorView({ state, parent: editorEl });
		syncedTabId = editor.activeId;
		syncedGeneration = editor.generation;
		editorReady = true;

		return () => {
			observer.disconnect();
			unmounted = true;
			// A pending SQL sync must not fire after this editor is gone and
			// overwrite a newer edit in the remounted one (#729).
			if (sqlSyncTimer) clearTimeout(sqlSyncTimer);
			window.removeEventListener('keydown', onGlobalKeydown, true);
			window.removeEventListener('beforeunload', onBeforeUnload);
			document.removeEventListener('visibilitychange', onVisibility);
			unregisterProvider('actions');
			unregisterProvider('search');
			unregisterProvider('models');
			unregisterProvider('queries');
			for (const stream of Object.values(streams)) stream.close();
		};
	});

	// Switching app mode or theme re-colors the editor without remounting it
	// (#1188): the compartment swaps the extensions, the view and its undo
	// history stay.
	$effect(() => {
		const theme = resolveTheme(editorTheme.themeId, dark);
		if (editorView) {
			editorView.dispatch({ effects: themeCompartment.reconfigure(theme) });
		}
	});

	// The profile's font size, tab size and wrapping apply the same way: the
	// compartment swaps them, the document and its history stay (#1274).
	$effect(() => {
		const settings = editorSettings({
			fontSize: preferences.fontSize,
			tabSize: preferences.tabSize,
			wrap: preferences.wrap
		});
		if (editorView) editorView.dispatch({ effects: settingsCompartment.reconfigure(settings) });
	});

	// "Insert name in editor" (#23) writes through the typed store, never a
	// window event: apply the pending insert at the cursor of the active tab.
	let appliedInsertSeq = 0;
	$effect(() => {
		const pending = editor.pendingInsert;
		if (!editorView || !pending || pending.seq === appliedInsertSeq) return;
		appliedInsertSeq = pending.seq;
		if (pending.tabId !== editor.activeId) return;
		// Written for one binding: if the tab has another by now, the text would
		// disagree with it.
		if (pending.bindingId !== undefined && pending.bindingId !== activeTab.bindingId) {
			editor.consumeInsert(pending.seq);
			return;
		}
		if (activeTab.readOnly) {
			// A view-only tab takes no insert: the caller may ask for a new tab,
			// which keeps the source tab's target (#1331). The request is consumed
			// first, so a remount never opens it again.
			if (pending.orNewTab) {
				editor.consumeInsert(pending.seq);
				flushSql();
				editor.addTab({
					sql: pending.text,
					bindingId: activeTab.bindingId,
					schema: activeTab.schema,
					savedBindingId: activeTab.bindingId,
					savedSchema: activeTab.schema
				});
			}
			return;
		}
		const { from, to } = editorView.state.selection.main;
		editorView.dispatch({
			changes: { from, to, insert: pending.text },
			selection: { anchor: from + (pending.caret ?? pending.text.length) }
		});
		editorView.focus();
	});

	// "Generate SQL" from a table's context menu (#1190): the metadata list
	// names the table; the editor resolves the columns, quotes for the active
	// tab's dialect and inserts a snippet at the cursor.
	$effect(() => {
		const request = editor.pendingGenerate;
		if (!request) return;
		// One-shot: consume it before the metadata load, so a remount (or a
		// second editor) never replays the request (#1190).
		editor.consumeGenerate(request.seq);
		void applyGeneratedSql(request);
	});

	async function applyGeneratedSql(request: EditorGenerate) {
		// The tab or the whole tab set changed before the request ran.
		if (editor.activeId !== request.tabId) return;
		const tabId = request.tabId;
		const generation = editor.generation;
		// The dialect we quote for: if the tab changes target while the metadata
		// loads, these no longer describe it, so the result is dropped.
		const bindingId = activeTab.bindingId;
		const scope = completionScope;
		let columns: string[] = [];
		// Column metadata is best effort: without it the template still inserts,
		// with placeholders, and the toast says why (#1190).
		let metadataFailed = !scope;
		if (scope) {
			try {
				// No binding id: the columns do not depend on which engine renders
				// the table, and it may come from a catalog other than the tab's.
				const detail = await loadTable(scope.workspaceId, request.target.tableId);
				columns = detail.columns.map((column) => column.name);
			} catch {
				metadataFailed = true;
			}
		}
		// The tabs were replaced, the tab was closed/switched, or its target
		// changed while the metadata loaded: never write the template into a
		// buffer that no longer matches.
		if (editor.generation !== generation) return;
		if (!isOpen(tabId) || editor.activeId !== tabId) return;
		if (activeTab.bindingId !== bindingId) return;

		// The table's catalog as *this engine* names it, not as the tree's own
		// binding does (#1190); fall back to the tree's name and warn when the
		// catalog is not bound to this tab's engine.
		const engineId = selectedTarget?.engine_id ?? '';
		const bound = targets.find(
			(target) => target.catalog_id === request.target.catalogId && target.engine_id === engineId
		);
		const target = {
			...request.target,
			catalog: bound?.engine_catalog_name || request.target.catalog
		};
		const { template, missingColumns } = generateDml(request.kind, target, {
			dialect: scope?.cmDialect ?? codemirrorDialect(undefined),
			upperCase: scope?.upperCase ?? true,
			columns
		});
		if (metadataFailed || missingColumns) {
			toasts.error(m.components_datasourcetree_generate_sql_without_columns());
		}
		if (engineId && request.target.catalogId && !bound) {
			toasts.error(m.components_datasourcetree_generate_sql_other_engine());
		}
		// A view-only tab, a missing view or an unmounted editor opens the
		// statement in a new tab, keeping the source tab's target so a
		// destructive statement is not run against the workspace default (#1190).
		if (unmounted || !editorView || activeTab.readOnly) {
			flushSql();
			editor.addTab({
				sql: stripSnippet(template),
				bindingId: activeTab.bindingId,
				schema: activeTab.schema,
				savedBindingId: activeTab.bindingId,
				savedSchema: activeTab.schema
			});
			return;
		}
		const { from, to } = editorView.state.selection.main;
		editorView.focus();
		snippet(template)(editorView, null, from, to);
	}

	// "Re-run" from history (#36): run the tab the store opened.
	let appliedRunSeq = 0;
	$effect(() => {
		const run = editor.pendingRun;
		if (!editorReady || !run || run.seq === appliedRunSeq) return;
		appliedRunSeq = run.seq;
		if (run.tabId !== editor.activeId) return;
		void runAll();
	});

	// ── Running ──────────────────────────────────────────────────────────
	/** `explain` marks the run as an EXPLAIN (#745): its flag is written only
	 *  together with the execution id, so the two always describe the same run. */
	async function submit(
		sqlText: string,
		opts?: { explain?: boolean; docFrom?: number; doc?: string }
	) {
		const text = sqlText.trim();
		if (!text) return;
		const runningTab = tabs[activeIdx];
		if (executingTabs[runningTab.id]) return;
		// A run is not a completion choice: drop an open suggestion list.
		if (editorView) closeCompletion(editorView);
		const idx = activeIdx;
		const tab = tabs[idx];
		if (!tab.bindingId) {
			tab.errorMsg = m.components_queryeditor_choose_an_engine_and_catalog_to_run_on();
			tab.statusText = m.components_queryeditor_no_target();
			return;
		}
		// The values go with the run, never inside the SQL (#1216).
		const parameters = valuesFor(text, tab.params);
		tab.paramErrors = {};
		executingTabs[tab.id] = true;
		tab.errorMsg = '';
		tab.results = [];
		tab.statusText = m.components_queryeditor_running();
		targetMoved = '';
		clearMark(tab.id);
		// Where the text sits in the tab, for placing an engine error. An Explain
		// runs SQL that is not in the tab, so it has no place to mark.
		// The text the position is worked out against is the one the target was read
		// from, and the dialect that splits it is the one the run started with: both
		// can change while the request is on its way.
		const docAtRun = opts?.doc ?? (editorView ? editorView.state.doc.toString() : tab.sql);
		const dialectAtRun = selectedEngine?.dialect?.name;
		const docFrom =
			opts?.docFrom == null || opts.explain
				? null
				: opts.docFrom + (sqlText.length - sqlText.trimStart().length);
		try {
			const wid = workspaceId;
			if (!(await settled(tab, wid))) return;
			const from = runStart(tab);
			const { data, error } = await client.POST('/workspaces/{id}/executions', {
				params: { path: { id: wid } },
				body: {
					workspace_id: wid,
					sql: text,
					target: {
						binding_id: tab.bindingId,
						...(tab.schema ? { schema: tab.schema } : {})
					},
					...(parameters ? { parameters } : {})
				}
			});
			if (error || !data) {
				showParameterErrors(tab, error);
				throw new Error(
					apiErrorMessage(error, m.components_queryeditor_failed_to_start_execution())
				);
			}
			// Closed while the run was starting: keep no state, open no stream.
			if (!isOpen(tab.id)) return;
			tab.runTarget = data.target ?? null;
			runAccess[data.id] = data;
			editor.setExecution(tab.id, data.id, hashText(docAtRun));
			notStartedTabs[tab.id] = false;
			tab.explain = opts?.explain ?? false;
			tab.runStatus = runStatusOf(data.status);
			runs[tab.id] = initialRunState(data.id);
			if (docFrom !== null) {
				origins[tab.id] = {
					executionId: data.id,
					doc: docAtRun,
					submitted: text,
					docFrom,
					dialect: dialectAtRun
				};
			}
			if (mayMove(data.sql)) followed[data.id] = from;
			connectWS(data.id, tab);
		} catch (e) {
			if (!isOpen(tab.id)) return;
			tab.errorMsg = apiErrorMessage(e);
			executingTabs[tab.id] = false;
			notStartedTabs[tab.id] = true;
			tab.runStatus = 'failed';
			tab.statusText = m.components_queryeditor_error();
		}
	}

	/** A 422 names the parameters at fault as `parameters.<name>`; each input
	 *  shows its own error. */
	function showParameterErrors(tab: EditorTab, error: unknown) {
		const fields = (error as ApiErrorBody | undefined)?.fields ?? [];
		const errors: Record<string, string> = {};
		for (const f of fields) {
			const name = parameterOfField(f.field);
			if (name) errors[name] = fieldErrorMessage(f) ?? f.code;
		}
		tab.paramErrors = errors;
	}

	async function runAll() {
		if (!editorView) return;
		await submit(editorView.state.doc.toString(), { docFrom: 0 });
	}

	/**
	 * What Run and Explain act on: the selection, or the statement at the cursor,
	 * split on the client with sqlingo (#395, #756). It never falls back to the
	 * whole script, which is Run all's job: when the statement cannot be
	 * determined (unterminated input, a failed dialect load) it reports on the tab
	 * and returns null, so nothing runs in its place.
	 */
	async function currentTarget(): Promise<{
		text: string;
		selected: boolean;
		from: number;
		/** The tab's text the target was read from. */
		doc: string;
	} | null> {
		if (!editorView) return null;
		const selection = editorView.state.selection.main;
		const doc = editorView.state.doc;
		if (!selection.empty) {
			return {
				text: doc.sliceString(selection.from, selection.to),
				selected: true,
				from: selection.from,
				doc: doc.toString()
			};
		}
		const full = doc.toString();
		const name = selectedEngine?.dialect?.name;
		let span: { start: number; end: number } | null;
		try {
			span = await statementSpanAt(name, full, selection.head);
		} catch {
			const tab = activeTab;
			if (tab) tab.errorMsg = m.components_queryeditor_could_not_split_the_script();
			return null;
		}
		return span
			? { text: full.slice(span.start, span.end), selected: false, from: span.start, doc: full }
			: null;
	}

	async function runCurrent() {
		const target = await currentTarget();
		if (target) await submit(target.text, { docFrom: target.from, doc: target.doc });
	}

	async function cancelExecution() {
		const tab = activeTab;
		if (!tab?.executionId || rerunStartingTabs[tab.id]) return;
		try {
			tab.statusText = m.components_queryeditor_cancelling();
			const { error } = await client.POST('/workspaces/{id}/executions/{execution_id}/cancel', {
				params: { path: { id: workspaceId, execution_id: tab.executionId } }
			});
			if (error)
				throw new Error(apiErrorMessage(error, m.components_queryeditor_could_not_cancel()));
		} catch (e) {
			tab.errorMsg = apiErrorMessage(e);
		}
	}

	// The results load once the run ended, from its state, never from the
	// translated status line (#387).
	const runEnded = $derived(
		!!runState && ['finished', 'failed', 'cancelled'].includes(runState.status)
	);
	const runHasResults = $derived(
		!!runState && Object.values(runState.statements).some((statement) => statement.resultCount > 0)
	);

	function executionStatusText(status: string): string {
		switch (status) {
			case 'queued':
				return m.components_queryeditor_queued();
			case 'finished':
				return m.components_queryeditor_complete();
			case 'failed':
				return m.components_queryeditor_failed();
			case 'cancelled':
				return m.components_queryeditor_cancelled();
			default:
				return m.components_queryeditor_running();
		}
	}

	function notifyBackground(status: string) {
		if (typeof document === 'undefined' || !document.hidden) return;
		if (!baseTitle) baseTitle = document.title;
		document.title = `${status === 'finished' ? '✓' : '✗'} ${baseTitle}`;
	}

	function onVisibility() {
		if (typeof document !== 'undefined' && !document.hidden && baseTitle) {
			document.title = baseTitle;
			baseTitle = '';
		}
	}

	/**
	 * Finds where the engine's error is in the tab and marks it (#1204). Only for
	 * the text that ran, and only when the statement the engine ran is found in it
	 * unchanged: otherwise nothing is marked and no place is guessed.
	 */
	async function placeMark(tabId: string, execId: string) {
		const origin = origins[tabId];
		const run = runs[tabId];
		if (!origin || origin.executionId !== execId || run?.executionId !== execId) return;
		const failed = orderedStatements(run).find(
			(s) => s.status === 'failed' && s.errorLine != null && s.errorColumn != null
		);
		const placed = marks[tabId];
		if (!failed || (placed?.executionId === execId && placed.position === failed.position)) return;
		let spans: { start: number; end: number }[];
		try {
			spans = await statementSpans(origin.dialect, origin.submitted);
		} catch {
			return;
		}
		// The run, the tab or its text may have moved on while the splitter loaded.
		const tab = tabs.find((t) => t.id === tabId);
		if (origins[tabId] !== origin || !tab || tab.executionId !== execId) return;
		const doc = tabId === syncedTabId && editorView ? editorView.state.doc.toString() : tab.sql;
		if (doc !== origin.doc) return;
		const range = locateError(
			{
				submitted: origin.submitted,
				docFrom: origin.docFrom,
				spans,
				position: failed.position,
				sql: failed.sql,
				line: failed.errorLine!,
				column: failed.errorColumn!
			},
			doc
		);
		if (!range) return;
		const before = doc.slice(0, range.from);
		const lineStart = before.lastIndexOf('\n') + 1;
		const message = m.editor_error_position_marker({
			message: engineMessage(failed.errorCode ?? '', failed.errorMessage) ?? ''
		});
		marks[tabId] = {
			...range,
			message,
			executionId: execId,
			position: failed.position,
			doc,
			line: before.split('\n').length,
			column: range.from - lineStart + 1
		};
		if (tabId === syncedTabId && editorView) {
			editorView.dispatch({ effects: setErrorMark.of({ ...range, message }) });
		}
	}

	/** Moves the cursor to the marked error and focuses the editor, so a keyboard or
	 *  screen-reader user lands on it. */
	function locateInEditor(position: number) {
		const mark = marks[activeTab.id];
		if (!editorView || !mark || mark.position !== position) return;
		if (editorView.state.doc.toString() !== mark.doc) return;
		editorView.focus();
		editorView.dispatch({
			selection: { anchor: mark.from, head: mark.to },
			scrollIntoView: true
		});
	}

	function runStatusOf(status: string): RunStatus {
		return ['queued', 'running', 'finished', 'failed', 'cancelled'].includes(status)
			? (status as RunStatus)
			: '';
	}

	// ── Restoring the last run after a reload (#1205) ────────────────────
	// A draft keeps only the run's id. The run is read again from the API: nothing
	// is submitted, so a reload never runs a query again. A run still going is
	// followed on its event stream; a finished one is attached when its tab is
	// shown, so a reload does not open a socket for every tab.
	const restoring: Record<string, true> = {};

	async function restoreRuns(wid: string, generation: number) {
		await Promise.all(
			editor.tabs.filter((tab) => tab.executionId).map((tab) => restoreRun(tab.id, wid, generation))
		);
	}

	async function restoreRun(tabId: string, wid: string, generation: number) {
		const tab = editor.tabs.find((item) => item.id === tabId);
		const execId = tab?.executionId;
		// Each restore pass owns its entry: a pass that is discarded after a workspace
		// switch must not clear the marker of the one that replaced it.
		const key = `${generation}:${tabId}`;
		if (!tab || !execId || restoring[key]) return;
		restoring[key] = true;
		// The tab was closed, pointed at another run, the tabs were replaced (another
		// workspace) or the editor was unmounted while the request was out.
		const stale = () =>
			unmounted || !isOpen(tabId) || tab.executionId !== execId || editor.generation !== generation;
		try {
			const { data, response } = await client.GET('/workspaces/{id}/executions/{execution_id}', {
				params: { path: { id: wid, execution_id: execId } }
			});
			if (stale()) return;
			if (!data) {
				tab.runLost =
					response?.status === 404
						? 'missing'
						: response?.status === 403
							? 'forbidden'
							: 'unavailable';
				tab.runStatus = '';
				return;
			}
			tab.runLost = '';
			runAccess[execId] = data;
			tab.runStatus = runStatusOf(data.status);
			if (tab.runStatus === 'queued' || tab.runStatus === 'running') {
				executingTabs[tabId] = true;
				if (mayMove(data.sql)) {
					followed[execId] = {
						bindingId: data.target?.binding_id ?? '',
						schema: data.target?.schema ?? '',
						picks: picks[tabId] ?? 0
					};
				}
				attachRun(tab);
			} else if (tabId === editor.activeId) {
				attachRun(tab);
			}
		} catch {
			// A request that never got an answer is a run that could not be read: say so
			// and offer the retry instead of leaving the results area empty.
			if (stale()) return;
			tab.runLost = 'unavailable';
			tab.runStatus = '';
		} finally {
			delete restoring[key];
		}
	}

	/** Loads a restored tab's run through its event stream (one snapshot, then it closes). */
	function attachRun(tab: EditorTab) {
		if (!tab.executionId || runs[tab.id]?.executionId === tab.executionId) return;
		runs[tab.id] = initialRunState(tab.executionId);
		connectWS(tab.executionId, tab);
	}

	// A restored run that finished is attached when its tab is shown.
	$effect(() => {
		const tab = activeTab;
		const wid = workspaceId;
		if (!tab?.executionId || tab.runLost || !wid || runs[tab.id]?.executionId === tab.executionId)
			return;
		void untrack(() => restoreRun(tab.id, wid, editor.generation));
	});

	// The run's address in History: it names the workspace and the run, and the API
	// still decides who may open it (#1208).
	const runLink = $derived(
		activeTab.executionId && workspaceId
			? executionLink(window.location.origin, workspaceId, activeTab.executionId)
			: ''
	);

	function dismissLostRun() {
		editor.clearExecution(activeTab.id);
	}

	function retryLostRun() {
		const tab = activeTab;
		tab.runLost = '';
		void restoreRun(tab.id, workspaceId, editor.generation);
	}

	/** The SQL of the tab is no longer the SQL its run started from (#1205). */
	const staleRun = $derived(
		!!activeTab.executionId &&
			!!activeTab.runSqlHash &&
			hashText(activeTab.sql) !== activeTab.runSqlHash
	);

	// ── Tab strip (#1206) ────────────────────────────────────────────────
	function tabStateLabel(tab: EditorTab): string {
		switch (tab.runStatus) {
			case 'queued':
				return m.components_queryeditor_tab_queued();
			case 'running':
				return m.components_queryeditor_tab_running();
			case 'finished':
				return m.components_queryeditor_tab_finished();
			case 'failed':
				return m.components_queryeditor_tab_failed();
			case 'cancelled':
				return m.components_queryeditor_tab_cancelled();
			default:
				return '';
		}
	}

	/** What a screen reader hears for a tab: its name, then its run and its edits. */
	function tabAccessibleName(tab: EditorTab): string {
		return [tab.name, tabStateLabel(tab), tab.dirty ? m.components_queryeditor_tab_unsaved() : '']
			.filter(Boolean)
			.join(', ');
	}

	let renameOpen = $state(false);
	let renameTarget = $state<string | null>(null);
	let renameValue = $state('');
	let renameError = $state('');
	const renameTab = $derived(editor.tabs.find((tab) => tab.id === renameTarget) ?? null);

	function openRename(tab: EditorTab) {
		flushSql();
		renameTarget = tab.id;
		renameValue = tab.name;
		renameError = '';
		renameOpen = true;
	}

	function commitRename() {
		if (!renameTarget) return;
		if (!editor.renameTab(renameTarget, renameValue)) {
			renameError = m.components_queryeditor_tab_name_required();
			return;
		}
		renameOpen = false;
	}

	// A tab moves where the user puts it; its run, results and edits stay with it
	// because they are keyed by the tab's id, not by its place in the strip.
	function moveTab(id: string, toIndex: number) {
		flushSql();
		editor.moveTab(id, toIndex);
	}

	let draggedTab = $state<string | null>(null);
	const tabButtons: Record<string, HTMLButtonElement | undefined> = {};

	function onTabKeydown(event: KeyboardEvent, tab: EditorTab, index: number) {
		const mod = event.ctrlKey || event.metaKey;
		if (event.key === 'F2') {
			event.preventDefault();
			openRename(tab);
			return;
		}
		if (mod && event.shiftKey && (event.key === 'ArrowLeft' || event.key === 'ArrowRight')) {
			event.preventDefault();
			moveTab(tab.id, index + (event.key === 'ArrowLeft' ? -1 : 1));
			queueMicrotask(() => tabButtons[tab.id]?.focus());
			return;
		}
		let target = -1;
		if (event.key === 'ArrowLeft') target = (index - 1 + tabs.length) % tabs.length;
		else if (event.key === 'ArrowRight') target = (index + 1) % tabs.length;
		else if (event.key === 'Home') target = 0;
		else if (event.key === 'End') target = tabs.length - 1;
		if (target < 0 || event.altKey || mod) return;
		event.preventDefault();
		switchTab(target);
		tabButtons[tabs[target].id]?.focus();
	}

	function connectWS(execId: string, tab: (typeof tabs)[number]) {
		streams[tab.id]?.close();
		const stream = subscribeExecution({
			workspaceId,
			executionId: execId,
			onEvent: (event: ExecutionEvent) => {
				const run = runs[tab.id];
				runs[tab.id] = applyEvent(
					run?.executionId === execId ? run : initialRunState(execId),
					event
				);
				// The strip shows where each tab's run stands, also in the background (#1206).
				if (tab.executionId === execId) {
					if (event.type === 'snapshot') tab.runStatus = runStatusOf(event.execution.status);
					else if (event.type === 'execution_status') tab.runStatus = runStatusOf(event.status);
				}
				if (event.type === 'statement_status' || event.type === 'snapshot') {
					void placeMark(tab.id, execId);
				}
				if (event.type === 'statement_status' && event.status === 'running') {
					tab.statusText = m.components_queryeditor_running_statement({ position: event.position });
					return;
				}
				// A snapshot can already be final (the run ended before the socket).
				const done = terminalStatus(event);
				if (done) {
					tab.statusText = executionStatusText(done);
					executingTabs[tab.id] = false;
					notifyBackground(done);
					const from = followed[execId];
					if (from) {
						delete followed[execId];
						settling[tab.id] = followSession(tab.id, execId, from);
					}
					return;
				}
				if (event.type === 'execution_status') tab.statusText = executionStatusText(event.status);
			},
			onGaveUp: () => {
				executingTabs[tab.id] = false;
				tab.statusText = m.components_queryeditor_connection_lost();
			}
		});
		streams[tab.id] = stream;
	}

	/** Whether a script may hold USE or SET CATALOG; the API reads it for real. */
	const mayMove = (sql: string) => /\b(use|catalog)\b/i.test(sql);

	const runStart = (tab: EditorTab): RunStart => ({
		bindingId: tab.bindingId,
		schema: tab.schema,
		picks: picks[tab.id] ?? 0
	});

	/**
	 * Waits until the tab knows where its last run left it, since the next one
	 * starts there. False when the workspace or the tabs changed meanwhile: that
	 * run belongs to the workspace that was left, and must not start in this one.
	 */
	async function settled(tab: EditorTab, wid: string): Promise<boolean> {
		const generation = editor.generation;
		await settling[tab.id];
		if (workspaceId === wid && editor.generation === generation && isOpen(tab.id)) return true;
		tab.statusText = '';
		// The tab that has this id now may have a run of its own.
		const status = editor.tabs.find((item) => item.id === tab.id)?.runStatus;
		executingTabs[tab.id] = status === 'queued' || status === 'running';
		return false;
	}

	/** Waits for the targets, also when a newer request replaces the one under way. */
	async function targetsLoaded() {
		let waited: Promise<void> | undefined;
		while (waited !== targetsLoading) {
			waited = targetsLoading;
			await waited;
		}
	}

	/**
	 * USE moves the session of a run, and the next run starts at the tab's target:
	 * the tab takes where the session ended, unless its target changed meanwhile.
	 */
	async function followSession(tabId: string, execId: string, from: RunStart) {
		const generation = editor.generation;
		const current = () => {
			const tab = editor.tabs.find((item) => item.id === tabId);
			return !unmounted && editor.generation === generation && tab?.executionId === execId
				? tab
				: null;
		};
		try {
			const { data, error } = await client.GET('/workspaces/{id}/executions/{execution_id}', {
				params: { path: { id: workspaceId, execution_id: execId } }
			});
			await targetsLoaded();
			const tab = current();
			if (!tab) return;
			if (!data) {
				tab.errorMsg = apiErrorMessage(error, m.components_queryeditor_target_not_checked());
				return;
			}
			const end = data.session_end;
			if (!end?.binding_id || (picks[tabId] ?? 0) !== from.picks) return;
			if (tab.bindingId !== from.bindingId || tab.schema !== from.schema) return;
			const target = targets.find((item) => item.binding_id === end.binding_id);
			if (!target) return;
			editor.setTarget(tabId, end.binding_id, end.schema, true);
			const values = { tab: tab.name, catalog: targetLabel(target), schema: end.schema };
			targetMoved = end.schema
				? m.components_queryeditor_target_moved_schema(values)
				: m.components_queryeditor_target_moved(values);
		} catch (e) {
			const tab = current();
			if (tab) tab.errorMsg = apiErrorMessage(e, m.components_queryeditor_target_not_checked());
		}
	}

	async function rerun(fromPosition: number) {
		const tab = activeTab;
		if (!tab?.executionId || !workspaceId) return;
		if (executingTabs[tab.id]) return;
		executingTabs[tab.id] = true;
		rerunStartingTabs[tab.id] = true;
		flushSql();
		// A rerun repeats the statements the run recorded, not the tab's text: an
		// error is placed with the mapping that run was started with. Placement still
		// requires the tab to hold the text that run had, and any edit drops the origin.
		const rerunSql = tab.sql;
		// The server runs the statements the source run recorded, so the results stay
		// as old as that run's SQL: keep its hash, not the hash of the text now in the tab.
		const ranFrom = tab.runSqlHash;
		const source = origins[tab.id];
		try {
			const wid = workspaceId;
			if (!(await settled(tab, wid))) return;
			const from = runStart(tab);
			const { data, error } = await client.POST('/workspaces/{id}/executions', {
				params: { path: { id: wid } },
				body: {
					workspace_id: wid,
					sql: rerunSql,
					rerun: { execution_id: tab.executionId, from_position: fromPosition }
				}
			});
			if (error || !data)
				throw new Error(apiErrorMessage(error, m.components_queryeditor_could_not_re_run()));
			if (!isOpen(tab.id)) return;
			tab.results = [];
			tab.errorMsg = '';
			tab.statusText = m.components_queryeditor_running();
			clearMark(tab.id);
			runAccess[data.id] = data;
			editor.setExecution(tab.id, data.id, ranFrom);
			tab.runStatus = runStatusOf(data.status);
			runs[tab.id] = initialRunState(data.id);
			if (source) {
				origins[tab.id] = { ...source, executionId: data.id };
			}
			if (mayMove(data.sql)) followed[data.id] = from;
			connectWS(data.id, tab);
		} catch (e) {
			executingTabs[tab.id] = false;
			tab.errorMsg = apiErrorMessage(e);
		} finally {
			rerunStartingTabs[tab.id] = false;
		}
	}

	async function formatSQL() {
		if (!editorView) return;
		const sqlText = editorView.state.doc.toString();
		try {
			const formatted = await formatSql(selectedEngine?.dialect?.name, sqlText);
			// The tab or document may have changed while sqlingo loaded: never
			// overwrite a different buffer with a stale result.
			if (editorView.state.doc.toString() !== sqlText) return;
			editorView.dispatch({
				changes: { from: 0, to: sqlText.length, insert: formatted }
			});
		} catch (e) {
			// The SQL is left as it was; say why, since the button would otherwise
			// look broken (#1202). A formatter that failed to load is not a syntax error.
			toasts.error(
				e instanceof SqlToolLoadError
					? m.components_queryeditor_format_unavailable()
					: m.components_queryeditor_format_invalid()
			);
		}
	}

	// The name a query uses is the engine's catalog name, which can differ from the
	// display name; show it so nobody has to guess what to write after FROM.
	function targetLabel(target: { catalog_name: string; engine_catalog_name: string }): string {
		return target.engine_catalog_name === target.catalog_name
			? target.catalog_name
			: `${target.catalog_name} (${target.engine_catalog_name})`;
	}

	// Opens the convert/optimize dialog on a snapshot of the current buffer, so a
	// later target change never rewrites the editor behind it.
	function openConvert(mode: 'convert' | 'optimize') {
		if (!editorView) return;
		convertTarget = defaultTargetDialect();
		convertSql = editorView.state.doc.toString();
		convertMode = mode;
		convertOpen = true;
	}

	// Explain takes one statement: the selection, or the statement at the cursor,
	// as Run resolves it (#1196). A selection holding more than one is refused
	// here, and the API refuses it again, so the rest of a script never runs
	// behind the EXPLAIN.
	async function explainQuery() {
		if (!editorView) return;
		const name = selectedEngine?.dialect?.name;
		if (!name) return;
		const target = await currentTarget();
		if (!target) return;
		const sqlText = target.text.trim();
		if (!sqlText) return;
		const tab = activeTab;
		if (target.selected) {
			try {
				if ((await statementSpans(name, sqlText)).length > 1) {
					if (tab) tab.errorMsg = m.components_queryeditor_explain_takes_one_statement();
					return;
				}
			} catch {
				if (tab) tab.errorMsg = m.components_queryeditor_could_not_split_the_script();
				return;
			}
		}
		try {
			const { data, error } = await client.POST('/dialects/{name}/explain', {
				params: { path: { name } },
				body: { sql: sqlText }
			});
			if (error || !data) {
				activeTab.errorMsg = apiErrorMessage(
					error,
					m.components_queryeditor_could_not_explain_the_query()
				);
				return;
			}
			if (!data.supported || !data.sql) {
				activeTab.errorMsg = m.components_queryeditor_this_engine_does_not_support_explain();
				return;
			}
			await submit(data.sql, { explain: true });
		} catch (e) {
			activeTab.errorMsg = apiErrorMessage(e);
		}
	}

	// Save as view (#1214): the query and where it runs are fixed when the dialog
	// opens, so a later change of the tab never rewrites the statement being read.
	let viewOpen = $state(false);
	let viewQuery = $state({
		sql: '',
		bindingId: '',
		dialect: '',
		codemirrorBase: null as string | null,
		catalog: '',
		schema: ''
	});

	// The engine list is not readable by everyone, so the dialect falls back to the
	// kind of the target, which the API accepts in its place.
	const viewDialectName = $derived(selectedEngine?.dialect?.name ?? selectedTarget?.engine_kind);

	async function saveAsView() {
		const tab = activeTab;
		// Everything the statement depends on is read together, before the await: the
		// person can switch tabs while the statement under the cursor is found.
		const dialectName = viewDialectName;
		const bindingId = tab?.bindingId;
		if (!dialectName || !tab || !bindingId) return;
		const origin = {
			dialect: dialectName,
			codemirrorBase: selectedEngine?.dialect?.codemirror_base ?? null,
			catalog: selectedTarget?.engine_catalog_name ?? '',
			schema: tab.schema ?? ''
		};
		const target = await currentTarget();
		// A different tab is current now: its target is not the one the text came from.
		if (activeTab !== tab || tab.bindingId !== bindingId) return;
		const text = target?.text.trim();
		if (!text) {
			tab.errorMsg = m.saveview_no_query();
			return;
		}
		viewQuery = { sql: text, bindingId, ...origin };
		viewOpen = true;
	}

	// What the open tab can share with the assistant if the person chooses (#1271):
	// the saved query behind it, and its last run when that failed.
	$effect(() => {
		const tab = activeTab;
		const offers: ContextOffer[] = [];
		if (tab?.savedId) offers.push({ kind: 'query', id: tab.savedId, label: tab.name });
		if (tab?.executionId && tab.runStatus === 'failed' && !notStartedTabs[tab.id]) {
			offers.push({
				kind: 'execution',
				id: tab.executionId,
				label: m.assistant_context_failed_run({ name: tab.name })
			});
		}
		return assistantUi.provide('workbench', offers);
	});

	// Create retriever (#1269): the statement under the cursor is copied into the
	// form, with the engine, catalog and schema it was written for. Everything is read
	// before the await, as for Save as view: the tab can change while it is found.
	async function createRetriever() {
		const tab = activeTab;
		const wid = workspaceId;
		const target = selectedTarget;
		if (!tab) return;
		const origin = target
			? {
					engine: target.engine_name,
					catalog: target.engine_catalog_name,
					schema: tab.schema ?? ''
				}
			: null;
		const found = await currentTarget();
		if (activeTab !== tab || workspaceId !== wid) return;
		// No statement found: currentTarget() has already said why.
		if (!found) return;
		const text = found.text.trim();
		if (!text) {
			tab.errorMsg = m.retrievers_no_query();
			return;
		}
		startRetriever({ sql: text, name: tab.name, origin });
	}

	function openSave(mode: 'save' | 'copy', prefill = '') {
		flushSql();
		if (workspaceId && savedQueries.spaces.length === 0) void savedQueries.reload(workspaceId);
		saveMode = mode;
		savePrefill = prefill;
		saveOpen = true;
	}

	function onSaved(query: SavedQuery) {
		const id = editor.activeId;
		editor.markSaved(id, query);
		savedQueries.onSaved(query);
		if (closeAfterSave === id) {
			closeAfterSave = null;
			removeTab(id);
		}
	}

	function onConflict(details: Conflict) {
		conflict = details;
		conflictOpen = true;
	}
</script>

<div
	bind:this={rootEl}
	class="flex-1 flex flex-col overflow-hidden min-w-0"
	style:--font-editor="'Sometype Mono', var(--font-mono)"
>
	<div
		class="flex items-stretch bg-bg-toolbar pt-1.5 px-2 gap-0.5 border-b border-border shrink-0 overflow-x-auto"
	>
		<!-- Tab semantics (#1206): arrows move between tabs, F2 renames, Ctrl/⌘+Shift+←/→
		     moves the tab. The close button sits beside the tab, not inside it. -->
		<div
			role="tablist"
			aria-label={m.components_queryeditor_tabs()}
			class="flex items-stretch gap-0.5"
		>
			{#each tabs as tab, i (tab.id)}
				<div
					role="presentation"
					draggable="true"
					ondragstart={(event) => {
						draggedTab = tab.id;
						event.dataTransfer?.setData('text/plain', tab.id);
					}}
					ondragover={(event) => {
						if (draggedTab && draggedTab !== tab.id) event.preventDefault();
					}}
					ondrop={(event) => {
						event.preventDefault();
						if (draggedTab) moveTab(draggedTab, i);
						draggedTab = null;
					}}
					ondragend={() => (draggedTab = null)}
					class="flex items-center gap-0.5 rounded-t-md -mb-px border border-transparent border-b-0 transition-colors duration-150
				{i === activeIdx ? 'bg-bg-panel border-border' : 'hover:bg-border/50'}
				{draggedTab === tab.id ? 'opacity-50' : ''}"
				>
					<button
						type="button"
						role="tab"
						bind:this={tabButtons[tab.id]}
						aria-selected={i === activeIdx}
						aria-label={tabAccessibleName(tab)}
						tabindex={i === activeIdx ? 0 : -1}
						title={tab.name}
						class="flex items-center gap-1.5 py-1.5 pl-3.5 pr-1.5 text-xs cursor-pointer {i ===
						activeIdx
							? 'text-primary font-semibold'
							: 'text-text-muted'}"
						onclick={() => switchTab(i)}
						ondblclick={() => openRename(tab)}
						onkeydown={(event) => onTabKeydown(event, tab, i)}
					>
						<!-- The run's state is a shape and a word, never color alone. -->
						{#if tab.runStatus === 'running'}
							<LoaderCircleIcon
								class="h-3 w-3 shrink-0 motion-safe:animate-spin"
								aria-hidden="true"
							/>
						{:else if tab.runStatus === 'queued'}
							<ClockIcon class="h-3 w-3 shrink-0" aria-hidden="true" />
						{:else if tab.runStatus === 'finished'}
							<CircleCheckIcon class="h-3 w-3 shrink-0 text-success" aria-hidden="true" />
						{:else if tab.runStatus === 'failed'}
							<CircleXIcon class="h-3 w-3 shrink-0 text-danger" aria-hidden="true" />
						{:else if tab.runStatus === 'cancelled'}
							<BanIcon class="h-3 w-3 shrink-0" aria-hidden="true" />
						{/if}
						<span class="block max-w-[120px] overflow-hidden text-ellipsis whitespace-nowrap">
							{tab.name}
						</span>
						{#if tab.dirty}
							<span aria-hidden="true" class="shrink-0 text-[10px] leading-none">●</span>
						{/if}
					</button>
					{#if tabs.length > 1}
						<button
							type="button"
							aria-label={m.components_queryeditor_close_tab()}
							tabindex={i === activeIdx ? 0 : -1}
							class="mr-1.5 rounded-[3px] px-1 py-px text-sm text-text-muted hover:bg-border hover:text-text-main"
							onclick={() => closeTab(i)}
						>
							<XIcon class="h-3 w-3" />
						</button>
					{/if}
				</div>
			{/each}
		</div>
		<button
			class="flex items-center justify-center w-8 text-lg text-text-muted cursor-pointer shrink-0 bg-none border-none hover:text-primary"
			aria-label={m.components_queryeditor_new_tab()}
			onclick={newTab}
		>
			<PlusIcon class="h-4 w-4" />
		</button>
	</div>

	<div class="flex items-center py-1.5 px-3 gap-1.5 border-b border-border bg-bg-toolbar shrink-0">
		<!-- Run is the selection, or the statement at the cursor, like ⌘↵ (#395).
		     ⇧⌘↵ and the palette run the whole script (#417). -->
		<button
			onclick={() => void runCurrent()}
			disabled={executing}
			title={m.components_queryeditor_run_hint({ keys: formatKeys('Mod-Enter') })}
			data-testid="run-current"
			class="bg-success text-white border-none py-[5px] px-3.5 text-xs font-bold rounded-[5px] cursor-pointer flex items-center gap-1.5 hover:enabled:bg-success-hover disabled:opacity-60 disabled:cursor-not-allowed"
		>
			<PlayIcon class="w-2.5 h-2.5 fill-white stroke-none" />
			{executing ? m.components_queryeditor_running() : m.components_queryeditor_run()}
			<span class="text-[10px] font-normal">{formatKeys('Mod-Enter')}</span>
		</button>
		{#if executing && canCancel && !rerunStartingTabs[activeTab.id]}
			<button
				onclick={cancelExecution}
				class="flex items-center gap-[5px] py-1 px-2 text-xs font-medium rounded-[5px] cursor-pointer text-red-600 border border-transparent bg-transparent hover:bg-border whitespace-nowrap"
			>
				{m.common_cancel()}
			</button>
		{/if}
		<button
			onclick={explainQuery}
			disabled={!canExplain}
			title={canExplain
				? m.components_queryeditor_run_an_explain_plan()
				: m.components_queryeditor_this_engine_does_not_support_explain_2()}
			class="flex items-center gap-[5px] py-1 px-2 text-xs font-medium rounded-[5px] cursor-pointer text-text-muted border border-border bg-transparent hover:border-border-hover hover:bg-border hover:text-text-main whitespace-nowrap disabled:opacity-50 disabled:cursor-not-allowed"
		>
			<CircleQuestionMarkIcon class="w-3.5 h-3.5" />
			{m.components_queryeditor_explain()}
		</button>
		<div class="w-px h-[18px] bg-border mx-1"></div>
		<button
			onclick={formatSQL}
			class="flex items-center gap-[5px] py-1 px-2 text-xs font-medium rounded-[5px] cursor-pointer text-text-muted border border-border bg-transparent hover:border-border-hover hover:bg-border hover:text-text-main whitespace-nowrap"
		>
			{m.components_queryeditor_format()}
		</button>
		<MenuButton
			label={m.components_queryeditor_transform()}
			title={m.components_queryeditor_transform_hint()}
			items={[
				{
					id: 'convert',
					label: m.components_queryeditor_convert_dialect(),
					onselect: () => openConvert('convert')
				},
				{
					id: 'optimize',
					label: m.components_queryeditor_optimize_sql(),
					onselect: () => openConvert('optimize')
				}
			]}
		/>
		<!-- Save is the blue action of the toolbar and says where the document
		     stands: new, with pending changes, or saved and unchanged (#979). -->
		<button
			onclick={() => openSave(activeTab.readOnly ? 'copy' : 'save')}
			data-testid="save-button"
			data-save-state={saveState}
			title={saveState === 'modified' ? m.components_queryeditor_unsaved_changes() : undefined}
			class="flex items-center gap-[5px] py-1 px-2.5 text-xs font-medium rounded-[5px] cursor-pointer whitespace-nowrap border {saveState ===
			'saved'
				? 'border-border bg-transparent text-primary opacity-60 hover:opacity-100 hover:bg-border'
				: 'border-primary-solid bg-primary-solid text-white hover:bg-primary-solid-hover'}"
		>
			{#if activeTab.readOnly}
				{m.components_queryeditor_save_a_copy()}
			{:else if saveState === 'saved'}
				{m.components_queryeditor_saved()}
			{:else}
				{m.components_queryeditor_save()}
			{/if}
			{#if saveState === 'modified'}
				<span class="h-1.5 w-1.5 rounded-full bg-white" aria-hidden="true"></span>
				<span class="sr-only">{m.components_queryeditor_unsaved_changes()}</span>
			{/if}
		</button>
		<button
			onclick={() => void saveAsView()}
			disabled={!viewDialectName || !activeTab.bindingId}
			title={m.saveview_action_hint()}
			class="flex items-center gap-[5px] py-1 px-2 text-xs font-medium rounded-[5px] cursor-pointer text-text-muted border border-border bg-transparent hover:border-border-hover hover:bg-border hover:text-text-main whitespace-nowrap disabled:opacity-50 disabled:cursor-not-allowed"
		>
			{m.saveview_action()}
		</button>
		{#if mayCreateRetriever()}
			<button
				onclick={() => void createRetriever()}
				title={m.retrievers_create_hint()}
				class="flex items-center gap-[5px] py-1 px-2 text-xs font-medium rounded-[5px] cursor-pointer text-text-muted border border-border bg-transparent hover:border-border-hover hover:bg-border hover:text-text-main whitespace-nowrap"
			>
				{m.retrievers_create_from_query()}
			</button>
		{/if}
		{#if exploreLink}
			<button
				onclick={openInExplore}
				class="flex items-center gap-[5px] py-1 px-2 text-xs font-medium rounded-[5px] cursor-pointer text-primary border border-transparent bg-transparent hover:bg-border whitespace-nowrap"
			>
				{m.explore_open_in_explore()}
			</button>
		{/if}
		<div class="flex-1"></div>

		<div class="flex items-center gap-1.5" aria-label={m.components_queryeditor_query_target()}>
			<select
				data-testid="engine-select"
				aria-label={m.common_engine()}
				value={activeEngineId}
				onchange={(e) => selectEngine((e.currentTarget as HTMLSelectElement).value)}
				class="border border-border rounded py-0.5 px-1.5 text-[11px] bg-bg-panel cursor-pointer max-w-[150px]"
			>
				{#if engineChoices.length === 0}
					<option value="">{m.components_queryeditor_no_engine_available()}</option>
				{/if}
				{#each engineChoices as choice (choice.id)}
					<option value={choice.id}>{choice.name}</option>
				{/each}
			</select>

			{#if activeTab.savedId}
				<FavoriteButton
					{workspaceId}
					kind="saved_query"
					id={activeTab.savedId}
					name={activeTab.name}
				/>
			{/if}

			<select
				data-testid="catalog-select"
				aria-label={m.common_catalog()}
				value={selectedTarget?.binding_id ?? ''}
				onchange={(e) => selectCatalog((e.currentTarget as HTMLSelectElement).value)}
				class="border border-border rounded py-0.5 px-1.5 text-[11px] bg-bg-panel cursor-pointer max-w-[240px]"
			>
				{#if catalogChoices.length === 0}
					<option value="">{m.components_queryeditor_no_catalog()}</option>
				{/if}
				{#each catalogChoices as target (target.binding_id)}
					<option value={target.binding_id}>{targetLabel(target)}</option>
				{/each}
			</select>

			{#if canChooseSchema}
				<select
					data-testid="schema-select"
					aria-label={m.components_queryeditor_schema()}
					value={activeTab.schema}
					onchange={(e) => selectSchema((e.currentTarget as HTMLSelectElement).value)}
					class="border border-border rounded py-0.5 px-1.5 text-[11px] bg-bg-panel cursor-pointer max-w-[150px]"
				>
					<option value="">{m.components_queryeditor_default_schema()}</option>
					<!-- USE takes a schema as written, listed or not. -->
					{#if activeTab.schema && !namespaces.some((path) => path.join('.') === activeTab.schema)}
						<option value={activeTab.schema}>{activeTab.schema}</option>
					{/if}
					{#each namespaces as path (path.join('.'))}
						<option value={path.join('.')}>{path.join('.')}</option>
					{/each}
				</select>
				{#if !sessionSchema}
					<span
						class="text-[10px] text-text-muted"
						title={m.components_queryeditor_this_engine_does_not_keep_a_session_schema()}
					>
						{m.components_queryeditor_no_session_schema()}
					</span>
				{/if}
			{/if}

			{#if withheld.length > 0}
				<details class="relative text-[11px]">
					<summary class="cursor-pointer whitespace-nowrap">
						{plural(
							new Set(withheld.map((item) => item.catalog_id)).size,
							m.workbench_catalogs_left_out_one,
							m.workbench_catalogs_left_out_other
						)}
					</summary>
					<ul
						class="absolute right-0 z-20 mt-1 w-72 rounded border border-border bg-bg-panel p-2 shadow-md"
					>
						{#each withheld as item (item.binding_id)}
							<li>{withheldText(item, targets)}</li>
						{/each}
					</ul>
				</details>
			{/if}
		</div>
	</div>

	{#if targetError}
		<div class="border-b border-border px-3 py-2">
			<ErrorState message={targetError} onretry={() => void loadTargets(workspaceId)} />
		</div>
	{:else if namespacesError}
		<div class="border-b border-border px-3 py-2">
			<ErrorState message={namespacesError} onretry={() => namespacesRetry++} />
		</div>
	{/if}
	{#if leftOutFailed}
		<div class="border-b border-border px-3 py-2">
			<ErrorState message={m.workbench_catalogs_left_out_failed()} onretry={() => leftOutRetry++} />
		</div>
	{/if}

	{#if activeTab.readOnly}
		<div
			class="flex items-center gap-2 border-b border-border bg-amber-50 px-3 py-1.5 text-[11px] text-amber-800 dark:bg-[#241a06] dark:text-amber-300"
		>
			<span>{m.components_queryeditor_view_only_you_can_run_this_query_or_save_a()}</span>
			<button class="font-semibold underline" onclick={() => openSave('copy')}>
				{m.components_queryeditor_save_a_copy()}
			</button>
		</div>
	{/if}
	<div role="status">
		{#if withheldTarget || savedTargetGone}
			<p
				class="border-b border-border bg-bg-toolbar px-3 py-1 text-[11px] text-slate-600 dark:text-slate-300"
			>
				{withheldTarget
					? withheldText(withheldTarget, targets)
					: m.components_queryeditor_saved_target_is_not_available_in_this_work()}
			</p>
		{/if}
	</div>
	<EngineNotice
		engineId={selectedEngine?.identity_mode === 'per_user' ? activeEngineId : ''}
		engine={selectedTarget?.engine_name ?? ''}
	/>
	{#if activeTab.sql.length > MAX_DRAFT_SQL}
		<p class="border-b border-border bg-bg-toolbar px-3 py-1 text-[11px] text-amber-700">
			{m.components_queryeditor_too_large_to_keep_as_a_draft()}
		</p>
	{/if}

	<p class="sr-only" role="status" data-testid="target-moved">{targetMoved}</p>

	<div bind:this={editorEl} class="flex-1 overflow-auto min-h-0"></div>

	{#if paramNames.length > 0}
		<ParametersPanel
			names={paramNames}
			params={activeTab.params}
			errors={activeTab.paramErrors}
			readOnly={activeTab.readOnly}
		/>
	{/if}

	<div
		class="flex items-center gap-4 px-3.5 h-6 bg-bg-toolbar border-t border-b border-border text-[11px] text-text-muted shrink-0"
	>
		<span class="text-primary font-semibold">
			{selectedEngine
				? `${selectedEngine.name} · ${selectedEngine.kind}`
				: m.components_queryeditor_no_engine()}
		</span>
		<span>{selectedEngine?.version ?? m.components_queryeditor_version_unknown()}</span>
		<span>
			{m.components_queryeditor_ln()}
			{cursorLine}{m.components_queryeditor_col()}
			{cursorCol}
		</span>
		<!-- Once the run ended, its panel below says how (#393). -->
		{#if !runEnded}<span>{activeTab.statusText}</span>{/if}
		{#if activeTab.errorMsg}<span class="text-red-600">{activeTab.errorMsg}</span>{/if}
	</div>

	{#if activeTab.executionId && activeTab.runLost}
		<SplitHandle bind:value={resultsPct} container={() => rootEl} />
		<div class="flex shrink-0 flex-col" style:height="{resultsPct}%" data-testid="results-area">
			{#if activeTab.runLost === 'unavailable'}
				<ErrorState
					title={m.components_queryeditor_last_run_not_loaded()}
					message={m.components_queryeditor_last_run_not_loaded_hint()}
					onretry={retryLostRun}
				/>
			{:else}
				<EmptyState
					title={activeTab.runLost === 'forbidden'
						? m.components_queryeditor_last_run_forbidden()
						: m.components_queryeditor_last_run_missing()}
					description={activeTab.runLost === 'forbidden'
						? m.components_queryeditor_last_run_forbidden_hint()
						: m.components_queryeditor_last_run_missing_hint()}
				>
					<Button size="sm" onclick={dismissLostRun}>{m.components_queryeditor_dismiss()}</Button>
				</EmptyState>
			{/if}
		</div>
	{:else if activeTab.executionId && runState}
		<SplitHandle bind:value={resultsPct} container={() => rootEl} />
		<div class="flex shrink-0 flex-col" style:height="{resultsPct}%" data-testid="results-area">
			{#if staleRun}
				<p
					role="status"
					class="border-b border-amber-200 bg-amber-50 px-3.5 py-1.5 text-[11px] text-amber-900 dark:border-[#4d3600] dark:bg-[#241a06] dark:text-amber-300"
				>
					{m.components_queryeditor_results_earlier_version()}
				</p>
			{/if}
			<RunPanel
				state={runState}
				{executing}
				{canCancel}
				oncancel={cancelExecution}
				onrerun={rerun}
				onpick={() => editorView?.focus()}
				ondetails={() => (detailsOpen = true)}
				link={runLink}
				{located}
				onlocate={locateInEditor}
			/>
			<!-- A run that ended without any result set (a failed statement, a DDL
			     or DML) has nothing to show below the run panel (#387). A SELECT
			     with no rows still has a result set: its columns. -->
			{#if !runEnded || runHasResults}
				<!-- A flex column, so the grid gets a bounded height and scrolls (#393). -->
				<div class="flex min-h-0 flex-1 flex-col">
					<ResultsPanel
						executionId={activeTab.executionId}
						execution={runAccess[activeTab.executionId]}
						enabled={runEnded}
						explain={activeTab.explain}
						onrunagain={Object.keys(runState.statements).length === 1 ? () => rerun(1) : undefined}
					/>
				</div>
			{/if}
		</div>
	{/if}

	{#if activeTab.executionId}
		<Drawer size="lg" bind:open={detailsOpen} title={m.history_execution_details()}>
			<ExecutionDetails {workspaceId} executionId={activeTab.executionId} />
		</Drawer>
	{/if}

	<Modal bind:open={renameOpen} title={m.components_queryeditor_rename_tab()}>
		<form
			class="flex flex-col gap-3"
			onsubmit={(event) => {
				event.preventDefault();
				commitRename();
			}}
		>
			<Input
				label={m.components_queryeditor_tab_name()}
				bind:value={renameValue}
				error={renameError}
				oninput={() => (renameError = '')}
			/>
			{#if renameTab?.savedRef}
				<p class="text-[12px] text-text-muted">
					{m.components_queryeditor_rename_saved_note()}
				</p>
			{/if}
		</form>
		{#snippet footer()}
			<div class="flex justify-end gap-2">
				<Button onclick={() => (renameOpen = false)}>{m.common_cancel()}</Button>
				<Button variant="primary" onclick={commitRename}>
					{m.components_queryeditor_rename()}
				</Button>
			</div>
		{/snippet}
	</Modal>

	<ConvertSqlDialog
		bind:open={convertOpen}
		bind:target={convertTarget}
		mode={convertMode}
		sql={convertSql}
		sourceDialect={selectedEngine?.dialect?.name ?? null}
		codemirrorBase={selectedEngine?.dialect?.codemirror_base ?? null}
	/>

	<SaveViewDialog
		bind:open={viewOpen}
		{workspaceId}
		bindingId={viewQuery.bindingId}
		dialect={viewQuery.dialect}
		codemirrorBase={viewQuery.codemirrorBase}
		engineCatalog={viewQuery.catalog}
		defaultSchema={viewQuery.schema}
		sql={viewQuery.sql}
	/>

	<SaveQueryDialog
		bind:open={
			() => saveOpen,
			(open) => {
				saveOpen = open;
				if (!open) settleCloseAfterSave();
			}
		}
		tab={activeTab}
		{workspaceId}
		spaces={savedQueries.spaces}
		folders={savedQueries.folders}
		mode={saveMode}
		prefillName={savePrefill}
		onconflict={onConflict}
		onsaved={onSaved}
	/>

	{#if conflict}
		<SaveConflictDialog
			bind:open={
				() => conflictOpen,
				(open) => {
					conflictOpen = open;
					if (!open) settleCloseAfterSave();
				}
			}
			tab={activeTab}
			{workspaceId}
			{conflict}
			onsaved={onSaved}
			oncopy={() => openSave('copy', `${activeTab.name} (copy)`)}
		/>
	{/if}

	<CommandPalette bind:open={paletteOpen} mode={paletteMode} />

	<Modal bind:open={closeOpen} title={m.components_queryeditor_close_this_tab()}>
		<p class="text-[13px] text-slate-600 dark:text-slate-300">
			{m.components_queryeditor_this_tab_has_unsaved_changes_save_them_bef()}
		</p>
		{#snippet footer()}
			<div class="flex justify-end gap-2">
				<Button onclick={() => (closeOpen = false)}>{m.common_cancel()}</Button>
				<Button onclick={discardAndClose}>{m.components_queryeditor_discard()}</Button>
				<Button variant="primary" onclick={saveAndClose}>{m.common_save()}</Button>
			</div>
		{/snippet}
	</Modal>

	<Modal bind:open={shortcutsOpen} title={m.components_queryeditor_keyboard_shortcuts()}>
		<ul class="grid gap-1 text-[12px] text-slate-600 dark:text-slate-300">
			{#each [[m.components_queryeditor_run_current_statement(), 'Mod-Enter'], [m.components_queryeditor_run_all(), 'Shift-Mod-Enter'], [m.components_queryeditor_save(), 'Mod-S'], [m.components_queryeditor_save_as_a_copy(), 'Shift-Mod-S'], [m.components_queryeditor_quick_open(), 'Mod-P'], [m.components_queryeditor_command_palette(), 'Mod-K'], [m.components_queryeditor_format(), 'Shift-Alt-F'], [m.components_queryeditor_explain(), 'Mod-E'], [m.components_queryeditor_show_details(), 'Alt-I'], [m.components_queryeditor_new_tab(), 'Alt-N'], [m.components_queryeditor_close_tab(), 'Alt-W']] as [label, keys] (label)}
				<li class="flex justify-between gap-4">
					<span>{label}</span>
					<kbd class="font-mono text-[11px]">{formatKeys(keys)}</kbd>
				</li>
			{/each}
		</ul>
	</Modal>
</div>
