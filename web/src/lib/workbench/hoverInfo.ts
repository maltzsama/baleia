// Table and column details at the cursor (#1217). What the identifier names
// comes from sqlContext.ts (symbolAt); the details come from the stored
// metadata of the active tab's catalog, never from the engine, through the
// metadata client's caches. A name that resolves to nothing, or to more than
// one thing, has no details.
import type { EditorState } from '@codemirror/state';
import {
	EditorView,
	closeHoverTooltips,
	hoverTooltip,
	keymap,
	showTooltip,
	type Tooltip
} from '@codemirror/view';
import { StateEffect, StateField, Prec, type Extension } from '@codemirror/state';
import { mount, unmount } from 'svelte';
import { m } from '#lib/paraglide/messages.js';
import { loadCatalogs, loadTable } from '#lib/metadata/client.js';
import type { MetadataColumn, MetadataTableDetail, TableRef } from '#lib/metadata/client.js';
import MarkdownView from '#lib/ui/patterns/MarkdownView.svelte';
import { formatAbsoluteTime, formatRelativeTime } from '#lib/util/time.js';
import { resolveTable, type CompletionScope } from './sqlCompletion';
import { symbolAt, type SymbolRef } from './sqlContext';

export type HoverInfo =
	| { kind: 'table'; detail: MetadataTableDetail; from: number; to: number }
	| {
			kind: 'column';
			detail: MetadataTableDetail;
			column: MetadataColumn;
			from: number;
			to: number;
	  };

const lower = (value: string) => value.toLowerCase();

async function detailOf(
	scope: CompletionScope,
	table: { path: string[]; alias: string }
): Promise<MetadataTableDetail | null> {
	const resolved = await resolveTable(scope, { path: table.path, alias: table.alias });
	if (!resolved) return null;
	return loadTable(scope.workspaceId, resolved.summary.id, scope.bindingId || undefined);
}

function findColumn(detail: MetadataTableDetail, name: string): MetadataColumn | null {
	const exact = detail.columns.filter((c) => c.name === name);
	if (exact.length === 1) return exact[0];
	if (exact.length > 1) return null;
	const folded = detail.columns.filter((c) => lower(c.name) === lower(name));
	return folded.length === 1 ? folded[0] : null;
}

/**
 * The details of `symbol` for the tab's target, or null. A column named
 * without a qualifier must be in exactly one of the statement's tables, and
 * every one of them must be known, or it is ambiguous and has no details.
 */
export async function resolveSymbol(
	scope: CompletionScope,
	symbol: SymbolRef
): Promise<HoverInfo | null> {
	if (symbol.kind === 'table') {
		const detail = await detailOf(scope, symbol.table);
		return detail ? { kind: 'table', detail, from: symbol.from, to: symbol.to } : null;
	}
	const details: MetadataTableDetail[] = [];
	for (const table of symbol.tables) {
		const detail = await detailOf(scope, table);
		if (!detail) return null;
		details.push(detail);
	}
	const hits = details.flatMap((detail) => {
		const column = findColumn(detail, symbol.name);
		return column ? [{ detail, column }] : [];
	});
	if (hits.length !== 1) return null;
	return { kind: 'column', ...hits[0], from: symbol.from, to: symbol.to };
}

/** The table as the Inspector wants it. */
async function tableRefOf(scope: CompletionScope, detail: MetadataTableDetail): Promise<TableRef> {
	const catalogs = await loadCatalogs(scope.workspaceId);
	const catalog = catalogs.find((c) => c.id === detail.catalog_id);
	return {
		tableId: detail.id,
		catalogId: detail.catalog_id,
		catalogName: catalog?.name ?? '',
		namespace: detail.namespace,
		tableName: detail.name,
		bindings: catalog?.bindings ?? []
	};
}

const KIND_LABEL: Record<MetadataTableDetail['kind'], () => string> = {
	table: () => m.workbench_hover_kind_table(),
	view: () => m.workbench_hover_kind_view(),
	materialized_view: () => m.workbench_hover_kind_materialized_view()
};

function line(text: string, className = ''): HTMLElement {
	const el = document.createElement('div');
	el.className = className;
	el.textContent = text;
	return el;
}

function when(label: string, at: string): HTMLElement {
	const el = document.createElement('div');
	el.className = 'cm-baleia-hover-meta';
	const time = document.createElement('time');
	time.dateTime = at;
	time.textContent = formatRelativeTime(at);
	time.title = formatAbsoluteTime(at);
	el.append(`${label} `, time);
	return el;
}

/** The hover's DOM. Descriptions go through the sanitized Markdown component. */
function render(info: HoverInfo, open: () => void): { dom: HTMLElement; destroy: () => void } {
	const dom = document.createElement('div');
	dom.className = 'cm-baleia-hover';
	const mounted: Record<string, unknown>[] = [];
	const detail = info.detail;
	const head = document.createElement('div');
	head.className = 'cm-baleia-hover-head';
	const title = document.createElement('strong');
	let description: string;

	if (info.kind === 'table') {
		title.textContent = detail.qualified_name || [...detail.namespace, detail.name].join('.');
		head.append(title, line(KIND_LABEL[detail.kind](), 'cm-baleia-hover-kind'));
		dom.append(head);
		if (detail.doc?.certified)
			dom.append(line(m.workbench_hover_certified(), 'cm-baleia-hover-cert'));
		description = detail.doc?.description || detail.comment || '';
		if (detail.last_changed_at)
			dom.append(when(m.workbench_hover_changed(), detail.last_changed_at));
		const synced = detail.freshness.metadata_synced_at;
		if (synced) dom.append(when(m.workbench_hover_synced(), synced));
	} else {
		const column = info.column;
		title.textContent = column.name;
		head.append(title, line(column.display_type || column.native_type, 'cm-baleia-hover-kind'));
		dom.append(head);
		dom.append(
			line(
				[
					column.nullable === false
						? m.workbench_hover_not_null()
						: column.nullable === true
							? m.workbench_hover_nullable()
							: '',
					m.workbench_hover_column_of({
						table: detail.qualified_name || [...detail.namespace, detail.name].join('.')
					})
				]
					.filter(Boolean)
					.join(' · '),
				'cm-baleia-hover-meta'
			)
		);
		description = column.doc?.description || column.comment || '';
	}

	if (description) {
		const body = document.createElement('div');
		body.className = 'cm-baleia-hover-doc';
		mounted.push(mount(MarkdownView, { target: body, props: { source: description } }));
		dom.append(body);
	}

	const button = document.createElement('button');
	button.type = 'button';
	button.className = 'cm-baleia-hover-open';
	button.textContent = m.workbench_hover_open_inspector();
	// Keep the editor's selection: the click must not move the cursor first.
	button.addEventListener('mousedown', (event) => event.preventDefault());
	button.addEventListener('click', open);
	dom.append(button);

	return {
		dom,
		destroy: () => {
			for (const component of mounted) void unmount(component);
		}
	};
}

export type HoverOptions = {
	/** Opens a table in the Inspector. */
	openTable: (table: TableRef) => void;
	/** Identifies the active tab: details of another tab are never shown. */
	tabKey: () => string;
};

const setKeyboard = StateEffect.define<{ pos: number; info: HoverInfo; key: string } | null>();

/** Hover and keyboard details for tables and columns. */
export function hoverDetails(
	scope: () => CompletionScope | null,
	options: HoverOptions
): Extension {
	const open = (info: HoverInfo, current: CompletionScope) =>
		void tableRefOf(current, info.detail)
			.then(options.openTable)
			.catch(() => {
				// The Inspector is a convenience; a failed catalog read leaves the editor alone.
			});

	/** What the tab's target is, as a string: a change of any part drops results. */
	const keyOf = (current: CompletionScope | null) =>
		current
			? [
					options.tabKey(),
					current.workspaceId,
					current.catalogId,
					current.bindingId,
					current.schema,
					current.dialect
				].join('|')
			: '';

	async function lookup(state: EditorState, pos: number): Promise<HoverInfo | null> {
		const current = scope();
		if (!current?.workspaceId) return null;
		const key = keyOf(current);
		const doc = state.doc.toString();
		let info: HoverInfo | null;
		try {
			const symbol = await symbolAt(current.dialect, doc, pos);
			if (!symbol) return null;
			info = await resolveSymbol(current, symbol);
		} catch {
			// Hover details are optional: a failed read shows nothing.
			return null;
		}
		// The tab or target changed while the metadata was loading.
		if (!info || keyOf(scope()) !== key) return null;
		return info;
	}

	const mouse = hoverTooltip(
		async (view, pos) => {
			const doc = view.state.doc;
			const before = doc.toString();
			const current = scope();
			const info = await lookup(view.state, pos);
			// An edit while loading moved the text the answer is about.
			if (!info || !current || view.state.doc.toString() !== before) return null;
			return {
				pos: info.from,
				end: info.to,
				above: true,
				create: () => render(info, () => open(info, current))
			};
		},
		{ hoverTime: 400 }
	);

	const keyboardField = StateField.define<{ pos: number; info: HoverInfo; key: string } | null>({
		create: () => null,
		update(value, tr) {
			for (const effect of tr.effects) if (effect.is(setKeyboard)) return effect.value;
			// Typing or moving away closes it.
			return tr.docChanged || tr.selection ? null : value;
		},
		provide: (field) =>
			showTooltip.compute([field], (state): Tooltip | null => {
				const value = state.field(field);
				if (!value) return null;
				const current = scope();
				return {
					pos: value.info.from,
					end: value.info.to,
					above: true,
					create: () => {
						const view = render(value.info, () => current && open(value.info, current));
						view.dom.setAttribute('role', 'status');
						return view;
					}
				};
			})
	});

	let ticket = 0;
	function showAtCursor(view: EditorView): boolean {
		const mine = ++ticket;
		const pos = view.state.selection.main.head;
		const before = view.state.doc.toString();
		void lookup(view.state, pos).then((info) => {
			if (!info || mine !== ticket || !view.dom.isConnected) return;
			if (view.state.doc.toString() !== before || view.state.selection.main.head !== pos) return;
			view.dispatch({ effects: setKeyboard.of({ pos, info, key: keyOf(scope()) }) });
		});
		return true;
	}

	function close(view: EditorView): boolean {
		ticket++;
		const shown = view.state.field(keyboardField) !== null;
		view.dispatch({ effects: [closeHoverTooltips, setKeyboard.of(null)] });
		return shown;
	}

	// Switching tab or target changes neither the text nor the cursor, so the
	// details are checked against the target on every update.
	const staleGuard = EditorView.updateListener.of((update) => {
		const shown = update.state.field(keyboardField);
		if (shown && shown.key !== keyOf(scope())) {
			queueMicrotask(() => {
				if (update.view.dom.isConnected) update.view.dispatch({ effects: setKeyboard.of(null) });
			});
		}
	});

	return [
		mouse,
		keyboardField,
		staleGuard,
		Prec.high(
			keymap.of([
				{ key: 'Alt-i', run: showAtCursor },
				{
					key: 'Enter',
					run: (view) => {
						const shown = view.state.field(keyboardField);
						const current = scope();
						if (!shown || !current) return false;
						// Details of another tab or target are never opened.
						if (shown.key !== keyOf(current)) {
							close(view);
							return true;
						}
						open(shown.info, current);
						close(view);
						return true;
					}
				},
				{ key: 'Escape', run: (view) => close(view) }
			])
		)
	];
}
