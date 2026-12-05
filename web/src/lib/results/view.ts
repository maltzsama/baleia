// How the result grid looks at a stored result (#1203): sorted, filtered,
// searched, with columns hidden or pinned. The sort, the filters and the search
// are asked of the server, which applies them to the whole stored result; what
// is hidden or pinned is only how the grid lays the columns out.
import type { ColumnKind, ColumnMeta } from './format';

export type FilterOp =
	| 'eq'
	| 'ne'
	| 'lt'
	| 'lte'
	| 'gt'
	| 'gte'
	| 'contains'
	| 'starts_with'
	| 'ends_with'
	| 'is_null'
	| 'not_null';

export type ViewSort = { column: string; desc: boolean };
export type ViewFilter = { id: number; column: string; op: FilterOp; value: string };

export type ResultView = {
	sort: ViewSort[];
	filters: ViewFilter[];
	search: string;
	hidden: string[];
	pinned: string[];
};

export function emptyView(): ResultView {
	return { sort: [], filters: [], search: '', hidden: [], pinned: [] };
}

/** Whether the rows differ from the stored result: sorted, filtered or searched. */
export function isViewActive(view: ResultView): boolean {
	return view.sort.length > 0 || view.filters.length > 0 || view.search.trim() !== '';
}

/** The operators that make sense for a column of this kind. */
export function opsFor(kind: ColumnKind): FilterOp[] {
	switch (kind) {
		case 'number':
		case 'decimal':
		case 'timestamp':
		case 'date':
			return ['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'is_null', 'not_null'];
		case 'string':
			return [
				'contains',
				'eq',
				'ne',
				'starts_with',
				'ends_with',
				'gt',
				'gte',
				'lt',
				'lte',
				'is_null',
				'not_null'
			];
		case 'boolean':
			return ['eq', 'ne', 'is_null', 'not_null'];
		default:
			return ['contains', 'eq', 'ne', 'starts_with', 'ends_with', 'is_null', 'not_null'];
	}
}

export function needsValue(op: FilterOp): boolean {
	return op !== 'is_null' && op !== 'not_null';
}

/** A nested value has no order to sort by. */
export function isSortable(column: ColumnMeta): boolean {
	return column.kind !== 'nested';
}

/** Columns the grid shows: pinned ones first, hidden ones left out. */
export function shownColumns(columns: ColumnMeta[], view: ResultView): ColumnMeta[] {
	const hidden = new Set(view.hidden);
	const visible = columns.filter((column) => !hidden.has(column.name));
	const pinned = view.pinned.flatMap((name) => visible.filter((column) => column.name === name));
	const rest = visible.filter((column) => !view.pinned.includes(column.name));
	return [...pinned, ...rest];
}

/**
 * The view as the API takes it, or an empty string when it changes nothing.
 * The search covers the columns that are shown, so a hidden column never
 * explains a row.
 */
export function serializeView(view: ResultView, columns: ColumnMeta[]): string {
	if (!isViewActive(view)) return '';
	const body: Record<string, unknown> = {};
	if (view.sort.length > 0) {
		body.sort = view.sort.map(({ column, desc }) => (desc ? { column, desc } : { column }));
	}
	if (view.filters.length > 0) {
		body.filters = view.filters.map(({ column, op, value }) =>
			needsValue(op) ? { column, op, value } : { column, op }
		);
	}
	const query = view.search.trim();
	if (query !== '') {
		const shown = shownColumns(columns, view).map((column) => column.name);
		body.search =
			view.hidden.length > 0 && shown.length > 0 ? { query, columns: shown } : { query };
	}
	return JSON.stringify(body);
}

/** The next sort of a column after a click: ascending, descending, none. */
export function cycleSort(view: ResultView, column: string, add: boolean): ViewSort[] {
	const current = view.sort.find((key) => key.column === column);
	const others = view.sort.filter((key) => key.column !== column);
	const base = add ? others : [];
	if (!current) return [...base, { column, desc: false }];
	if (!current.desc) {
		return add
			? view.sort.map((key) => (key.column === column ? { column, desc: true } : key))
			: [{ column, desc: true }];
	}
	return add ? others : [];
}
