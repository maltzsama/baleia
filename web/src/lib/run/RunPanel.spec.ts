import { fireEvent, render, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { setAppLocale } from '#lib/i18n/locale.svelte.js';
import type { RunState, StatementState } from './reducer';
import RunPanel from './RunPanel.svelte';

function state(overrides: Partial<RunState> = {}): RunState {
	return {
		executionId: 'e1',
		status: 'failed',
		readOnly: false,
		lastSeq: 5,
		statements: {
			1: {
				position: 1,
				sql: 'SELECT 1',
				status: 'finished',
				rowsReturned: 1,
				resultCount: 0,
				truncated: false,
				durationMs: 5
			},
			2: {
				position: 2,
				sql: 'SELECT * FROM missing',
				status: 'failed',
				errorCode: 'not_found',
				errorMessage: "not_found: line 1:15: Catalog 'tpch' not found (trino CATALOG_NOT_FOUND)",
				resultCount: 0,
				truncated: false
			},
			3: {
				position: 3,
				sql: 'SELECT 3',
				status: 'skipped',
				resultCount: 0,
				truncated: false
			}
		},
		...overrides
	};
}

describe('RunPanel', () => {
	// #1208: the run's address is one click away, only when there is one to share.
	it('offers a copy action for the run link when it has one', async () => {
		const writeText = vi.fn(async () => {});
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		const props = {
			state: state(),
			executing: false,
			canCancel: true,
			oncancel: vi.fn(),
			onrerun: vi.fn()
		};
		const { unmount } = render(RunPanel, { props });
		expect(screen.queryByRole('button', { name: 'Copy execution link' })).toBeNull();
		unmount();

		render(RunPanel, {
			props: { ...props, link: 'https://baleia.test/history?ws=w&execution=e1' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Copy execution link' }));
		expect(writeText).toHaveBeenCalledWith('https://baleia.test/history?ws=w&execution=e1');
	});

	it('explains a failed statement and the skipped tail, and re-runs from a position', async () => {
		const onrerun = vi.fn();
		render(RunPanel, {
			props: {
				state: state(),
				executing: false,
				canCancel: true,
				oncancel: vi.fn(),
				onrerun
			}
		});

		expect(screen.getByText(/Statement 2 failed/)).toBeTruthy();
		// The engine's own message is shown without the code prefix (#387).
		expect(
			screen.getByText("line 1:15: Catalog 'tpch' not found (trino CATALOG_NOT_FOUND)")
		).toBeTruthy();
		expect(screen.getByText(/Statements 3–3 were not run/)).toBeTruthy();
		expect(screen.getByText('Skipped')).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Re-run from statement 3' }));
		expect(onrerun).toHaveBeenCalledWith(3);
	});

	it('offers both safe re-run actions for an interrupted statement', async () => {
		const onrerun = vi.fn();
		render(RunPanel, {
			props: {
				state: state({
					statements: {
						1: {
							position: 1,
							sql: 'SELECT 1',
							status: 'failed',
							errorCode: 'interrupted',
							resultCount: 0,
							truncated: false
						}
					}
				}),
				executing: false,
				canCancel: true,
				oncancel: vi.fn(),
				onrerun
			}
		});

		expect(screen.getByText(/The run stopped because the Baleia worker stopped/)).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Re-run from statement 2' }));
		expect(onrerun).toHaveBeenCalledWith(2);
	});
});

describe('RunPanel with a single statement (#393)', () => {
	const props = { executing: false, canCancel: true, oncancel: vi.fn(), onrerun: vi.fn() };

	it('summarises a finished statement in one line, without echoing the SQL', () => {
		render(RunPanel, {
			props: {
				...props,
				state: state({
					status: 'finished',
					statements: {
						1: {
							position: 1,
							sql: 'SELECT * FROM e2e_tpch.sf1.customer LIMIT 1000',
							status: 'finished',
							rowsReturned: 1000,
							resultCount: 1,
							truncated: false,
							durationMs: 271
						}
					}
				})
			}
		});

		expect(screen.getByText('1,000 rows')).toBeTruthy();
		expect(screen.getAllByText('Finished')).toHaveLength(1);
		expect(screen.queryByText(/SELECT \* FROM e2e_tpch/)).toBeNull();
	});

	it('describes a failed statement as a statement error with the engine message', () => {
		render(RunPanel, {
			props: {
				...props,
				state: state({
					statements: {
						1: {
							position: 1,
							sql: 'SELECT * FROM e2d_tpch.sf1.customer',
							status: 'failed',
							errorCode: 'not_found',
							errorMessage:
								"not_found: line 1:15: Catalog 'e2d_tpch' not found (trino CATALOG_NOT_FOUND)",
							resultCount: 0,
							truncated: false
						}
					}
				})
			}
		});

		expect(screen.getByText('Name not found')).toBeTruthy();
		expect(screen.queryByText(/no longer exists/)).toBeNull();
		expect(
			screen.getByText("line 1:15: Catalog 'e2d_tpch' not found (trino CATALOG_NOT_FOUND)")
		).toBeTruthy();
	});

	it('shows the queue position and class while queued, with Cancel', () => {
		render(RunPanel, {
			props: {
				state: state({
					status: 'queued',
					statements: {},
					queue: {
						class: 'interactive',
						position: 3,
						queued_at: '2026-01-01T00:00:00Z',
						wait_ms: 40_000
					}
				}),
				executing: true,
				canCancel: true,
				oncancel: vi.fn(),
				onrerun: vi.fn()
			}
		});

		expect(screen.getByText(/Queued · position 3/)).toBeTruthy();
		expect(screen.getByText(/interactive/)).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Cancel' })).toBeTruthy();
	});

	it('renders a queue timeout from the error catalog', () => {
		render(RunPanel, {
			props: {
				state: state({
					status: 'failed',
					errorCode: 'queue_timeout',
					statements: {}
				}),
				executing: false,
				canCancel: true,
				oncancel: vi.fn(),
				onrerun: vi.fn()
			}
		});

		expect(screen.getByText('The queue timed out')).toBeTruthy();
	});
});

// #1209: what a write affected is said apart from the rows a query returned.
describe('RunPanel affected rows (#1209)', () => {
	afterEach(() => setAppLocale('en'));
	const props = { executing: false, canCancel: true, oncancel: vi.fn(), onrerun: vi.fn() };
	const write = (overrides: Partial<StatementState>): StatementState => ({
		position: 1,
		sql: 'DELETE FROM t',
		status: 'finished',
		resultCount: 0,
		truncated: false,
		durationMs: 4,
		...overrides
	});

	it.each([
		['many', 12, '12 rows affected'],
		['one', 1, '1 row affected'],
		['zero', 0, '0 rows affected']
	])('shows %s for a write that reports a count', (_, updateCount, label) => {
		render(RunPanel, {
			props: {
				...props,
				state: state({ status: 'finished', statements: { 1: write({ updateCount }) } })
			}
		});
		expect(screen.getByText(label)).toBeTruthy();
	});

	it('shows nothing when the engine did not report a count, not zero', () => {
		render(RunPanel, {
			props: {
				...props,
				state: state({
					status: 'finished',
					statements: { 1: write({ updateCount: null }) }
				})
			}
		});
		expect(screen.queryByText(/affected/)).toBeNull();
		expect(screen.queryByText(/0 rows/)).toBeNull();
	});

	it('does not show a count for a statement that failed', () => {
		render(RunPanel, {
			props: {
				...props,
				state: state({
					statements: {
						1: write({ status: 'failed', updateCount: 3, errorCode: 'conflict', errorMessage: 'x' })
					}
				})
			}
		});
		expect(screen.queryByText(/affected/)).toBeNull();
	});

	it('shows the count of each statement of a script, next to its own rows', () => {
		render(RunPanel, {
			props: {
				...props,
				state: state({
					status: 'finished',
					statements: {
						1: write({ position: 1, updateCount: 12 }),
						2: write({ position: 2, sql: 'SELECT 1', rowsReturned: 5 }),
						3: write({ position: 3, sql: 'INSERT INTO t VALUES (1)', updateCount: 1 })
					}
				})
			}
		});
		expect(screen.getByText('12 rows affected')).toBeTruthy();
		expect(screen.getByText('1 row affected')).toBeTruthy();
		expect(screen.getByText('5 rows')).toBeTruthy();
	});

	it('is worded and pluralized in Portuguese', () => {
		setAppLocale('pt-BR');
		render(RunPanel, {
			props: {
				...props,
				state: state({
					status: 'finished',
					statements: { 1: write({ updateCount: 1 }), 2: write({ position: 2, updateCount: 12 }) }
				})
			}
		});
		expect(screen.getByText('1 linha afetada')).toBeTruthy();
		expect(screen.getByText('12 linhas afetadas')).toBeTruthy();
	});
});

// #1204: a located error gets a way to jump to it; an error without a reliable
// location keeps the panel as it was.
describe('RunPanel error location (#1204)', () => {
	const failed = (position: number): StatementState => ({
		position,
		sql: 'SELECT regionn FROM t',
		status: 'failed',
		errorCode: 'not_found',
		errorMessage: "not_found: line 1:8: Column 'regionn' cannot be resolved",
		errorLine: 1,
		errorColumn: 8,
		resultCount: 0,
		truncated: false
	});
	const base = { executing: false, canCancel: true, oncancel: vi.fn(), onrerun: vi.fn() };

	it('offers to go to the position, and reports which statement', async () => {
		const onlocate = vi.fn();
		render(RunPanel, {
			props: {
				...base,
				state: state({ statements: { 1: failed(1) } }),
				located: { 1: { line: 3, column: 12 } },
				onlocate
			}
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Go to line 3, column 12' }));
		expect(onlocate).toHaveBeenCalledWith(1);
	});

	it('offers it on the failed statement of a script only', () => {
		render(RunPanel, {
			props: {
				...base,
				state: state({
					statements: {
						1: { ...failed(1), status: 'finished', errorCode: null, errorMessage: null },
						2: failed(2)
					}
				}),
				located: { 2: { line: 4, column: 1 } },
				onlocate: vi.fn()
			}
		});
		expect(screen.getAllByRole('button', { name: /Go to line/ })).toHaveLength(1);
		expect(screen.getByRole('button', { name: 'Go to line 4, column 1' })).toBeTruthy();
	});

	it('shows no jump when the position could not be told reliably', () => {
		render(RunPanel, {
			props: {
				...base,
				state: state({ statements: { 1: failed(1) } }),
				located: {},
				onlocate: vi.fn()
			}
		});
		expect(screen.queryByRole('button', { name: /Go to line/ })).toBeNull();
		// The error itself is still said.
		expect(screen.getByText("line 1:8: Column 'regionn' cannot be resolved")).toBeTruthy();
	});
});
