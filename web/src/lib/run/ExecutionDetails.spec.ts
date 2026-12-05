import { render, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it } from 'vitest';
import { setAppLocale } from '#lib/i18n/locale.svelte.js';
import { http, server } from '../../test/server';
import ExecutionDetails from './ExecutionDetails.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const EXECUTION = '00000000-0000-0000-0000-0000000000e1';

function statement(position: number, extra: Record<string, unknown> = {}) {
	return {
		id: `00000000-0000-0000-0000-00000000005${position}`,
		position,
		sql: `STATEMENT ${position}`,
		status: 'finished' as const,
		...extra
	};
}

function serve(statements: ReturnType<typeof statement>[]) {
	server.use(
		http.get('/workspaces/{id}/executions/{execution_id}/details', ({ response }) =>
			response(200).json({
				execution_id: EXECUTION,
				engine_kind: 'postgresql',
				duration_ms: 12,
				timeline: { total_ms: 12 },
				statements
			})
		)
	);
}

// #1209: the statement details say what a write affected.
describe('ExecutionDetails affected rows (#1209)', () => {
	afterEach(() => setAppLocale('en'));

	it.each([
		['many', 12, '12 rows affected'],
		['one', 1, '1 row affected'],
		['zero', 0, '0 rows affected']
	])('shows %s', async (_, count, label) => {
		serve([statement(1, { update_count: count })]);
		render(ExecutionDetails, { props: { workspaceId: WS, executionId: EXECUTION } });
		expect(await screen.findByText(label)).toBeTruthy();
	});

	it('shows nothing for a statement whose count was not reported', async () => {
		serve([statement(1, { update_count: null }), statement(2)]);
		render(ExecutionDetails, { props: { workspaceId: WS, executionId: EXECUTION } });
		await screen.findByText('#2');
		expect(screen.queryByText(/affected/)).toBeNull();
	});

	it('is worded and pluralized in Portuguese', async () => {
		setAppLocale('pt-BR');
		serve([statement(1, { update_count: 1 }), statement(2, { update_count: 5 })]);
		render(ExecutionDetails, { props: { workspaceId: WS, executionId: EXECUTION } });
		expect(await screen.findByText('1 linha afetada')).toBeTruthy();
		expect(screen.getByText('5 linhas afetadas')).toBeTruthy();
	});
});

// #1212: stage performance is offered where the engine can report it.
describe('ExecutionDetails stage performance (#1212)', () => {
	function serveKind(engineKind: string, statements: ReturnType<typeof statement>[]) {
		server.use(
			http.get('/workspaces/{id}/executions/{execution_id}/details', ({ response }) =>
				response(200).json({
					execution_id: EXECUTION,
					engine_kind: engineKind,
					duration_ms: 12,
					timeline: { total_ms: 12 },
					statements
				})
			)
		);
	}

	it('offers it for a statement that ran on a Trino engine', async () => {
		serveKind('trino', [statement(1, { engine_query_id: 'q1' })]);
		render(ExecutionDetails, { props: { workspaceId: WS, executionId: EXECUTION } });
		expect(await screen.findByRole('button', { name: 'Show stage performance' })).toBeTruthy();
	});

	it('does not offer it for a statement that never reached the engine', async () => {
		serveKind('trino', [statement(1)]);
		render(ExecutionDetails, { props: { workspaceId: WS, executionId: EXECUTION } });
		await screen.findByText('#1');
		expect(screen.queryByRole('button', { name: 'Show stage performance' })).toBeNull();
	});

	it('keeps the current view for an engine with no profile', async () => {
		serveKind('postgresql', [statement(1, { engine_query_id: 'q1' })]);
		render(ExecutionDetails, { props: { workspaceId: WS, executionId: EXECUTION } });
		await screen.findByText('#1');
		expect(screen.queryByRole('button', { name: 'Show stage performance' })).toBeNull();
	});
});
