import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { afterEach, describe, expect, it } from 'vitest';
import { http, server } from '../../test/server';
import SaveViewDialog from './SaveViewDialog.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const BINDING = '00000000-0000-0000-0000-0000000000b1';
const EXEC = '00000000-0000-0000-0000-0000000000e9';
const OBJECT = '"lake"."sales"."top_orders"';

type Run = { final: 'finished' | 'failed'; failure?: { code: string; message: string } };

function serve(options: { run?: Run; replaceSupported?: boolean; unsupported?: boolean } = {}) {
	const asked: { sql: string; replace: boolean | undefined; name: string }[] = [];
	const started: { sql: string; target: unknown }[] = [];
	server.use(
		http.post('/dialects/{name}/create-view', async ({ request, response }) => {
			const body = (await request.json()) as { sql: string; name: string; replace?: boolean };
			asked.push({ sql: body.sql, replace: body.replace, name: body.name });
			if (options.unsupported)
				return response(200).json({ supported: false, reason: 'views_unsupported' });
			if (body.replace && options.replaceSupported === false) {
				return response(200).json({ supported: false, reason: 'replace_unsupported' });
			}
			const verb = body.replace ? 'CREATE OR REPLACE VIEW' : 'CREATE VIEW';
			return response(200).json({
				supported: true,
				sql: `${verb} ${OBJECT} SECURITY INVOKER AS\n${body.sql}`,
				object: OBJECT
			});
		}),
		http.post('/workspaces/{id}/executions', async ({ request, response }) => {
			const body = (await request.json()) as { sql: string; target: unknown };
			started.push({ sql: body.sql, target: body.target });
			return response(202).json({
				id: EXEC,
				workspace_id: WS,
				status: 'queued',
				sql: body.sql
			} as never);
		}),
		http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
			response(200).json({
				id: EXEC,
				workspace_id: WS,
				status: options.run?.final ?? 'finished',
				sql: 'x'
			} as never)
		),
		http.get('/workspaces/{id}/executions/{execution_id}/statements', ({ response }) =>
			response(200).json([
				{
					id: '00000000-0000-0000-0000-0000000000f1',
					execution_id: EXEC,
					position: 1,
					status: options.run?.final ?? 'finished',
					sql: 'x',
					error_code: options.run?.failure?.code,
					error_message: options.run?.failure?.message
				}
			] as never)
		)
	);
	return { asked, started };
}

function mount() {
	render(SaveViewDialog, {
		props: {
			open: true,
			workspaceId: WS,
			bindingId: BINDING,
			dialect: 'trino',
			engineCatalog: 'lake',
			defaultSchema: 'sales',
			sql: 'SELECT * FROM orders ORDER BY total DESC LIMIT 10'
		}
	});
}

async function reachReview(name = 'top_orders') {
	await fireEvent.input(screen.getByLabelText(/View name/), { target: { value: name } });
	await fireEvent.click(screen.getByRole('button', { name: 'Review SQL' }));
	return screen.findByLabelText('SQL that will run');
}

describe('SaveViewDialog (#1214)', () => {
	afterEach(cleanup);

	it('shows the statement and runs nothing until the person confirms', async () => {
		const { asked, started } = serve();
		mount();
		const sql = await reachReview();
		expect(sql.textContent).toContain(
			'CREATE VIEW "lake"."sales"."top_orders" SECURITY INVOKER AS'
		);
		expect(asked).toEqual([
			{
				sql: 'SELECT * FROM orders ORDER BY total DESC LIMIT 10',
				replace: false,
				name: 'top_orders'
			}
		]);
		expect(started).toEqual([]);
	});

	it('creates the view as an ordinary run where the query was written, and says when it appears', async () => {
		const { started } = serve();
		mount();
		await reachReview();
		await fireEvent.click(screen.getByRole('button', { name: 'Create view' }));
		expect(await screen.findByText(`The view ${OBJECT} was created.`)).toBeTruthy();
		expect(
			screen.getByText('It appears in the data explorer after the next metadata sync.')
		).toBeTruthy();
		expect(started).toHaveLength(1);
		expect(started[0].sql).toMatch(/^CREATE VIEW /);
		expect(started[0].sql).not.toContain('REPLACE');
		expect(started[0].target).toEqual({ binding_id: BINDING, schema: 'sales' });
		const history = screen.getByRole('link', { name: 'See this run in History' });
		expect(history.getAttribute('href')).toContain(`execution=${EXEC}`);
	});

	it('needs a name before it asks the server anything', async () => {
		const { asked } = serve();
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Review SQL' }));
		expect(await screen.findByText('Give the view a name.')).toBeTruthy();
		expect(asked).toEqual([]);
	});

	it('explains an engine without views instead of offering to run', async () => {
		const { started } = serve({ unsupported: true });
		mount();
		await fireEvent.input(screen.getByLabelText(/View name/), { target: { value: 'v' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Review SQL' }));
		expect(await screen.findByText(/does not support views/)).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Create view' })).toBeNull();
		expect(started).toEqual([]);
	});

	it('shows why the engine refused, in its own words, and lets the person go back', async () => {
		serve({
			run: { final: 'failed', failure: { code: 'query_failed', message: 'View already exists' } }
		});
		mount();
		await reachReview();
		await fireEvent.click(screen.getByRole('button', { name: 'Create view' }));
		const alert = await screen.findByRole('alert');
		expect(alert.textContent).toContain('View already exists');
		await fireEvent.click(screen.getByRole('button', { name: 'Back to the SQL' }));
		expect(await screen.findByLabelText('SQL that will run')).toBeTruthy();
	});

	it('replaces only after its own confirmation, which says what it costs', async () => {
		const { asked, started } = serve();
		mount();
		await reachReview();
		await fireEvent.click(screen.getByLabelText('Replace the view if it already exists'));
		await waitFor(() => expect(asked.at(-1)?.replace).toBe(true));
		const sql = await screen.findByLabelText('SQL that will run');
		await waitFor(() => expect(sql.textContent).toContain('CREATE OR REPLACE VIEW'));

		await fireEvent.click(screen.getByRole('button', { name: 'Replace view' }));
		const dialog = await screen.findByRole('dialog', { name: /Replace this view/ });
		expect(within(dialog).getByText(/is overwritten by this query/)).toBeTruthy();
		expect(within(dialog).getByText(/Everything that reads/)).toBeTruthy();
		// Nothing has run: the statement waits for the second confirmation.
		expect(started).toEqual([]);

		await fireEvent.click(within(dialog).getByRole('button', { name: 'Replace view' }));
		await waitFor(() => expect(started).toHaveLength(1));
		expect(started[0].sql).toContain('CREATE OR REPLACE VIEW');
	});

	it('keeps the plain statement when the engine cannot replace', async () => {
		const { asked, started } = serve({ replaceSupported: false });
		mount();
		await reachReview();
		const box = screen.getByLabelText('Replace the view if it already exists') as HTMLInputElement;
		await fireEvent.click(box);
		expect(await screen.findByText(/cannot replace a view/)).toBeTruthy();
		await waitFor(() => expect(box.checked).toBe(false));
		expect(asked.at(-1)?.replace).toBe(true);
		expect(screen.getByRole('button', { name: 'Create view' })).toBeTruthy();
		expect(started).toEqual([]);
	});

	it('shows the server refusal of a script or a statement that is not a query', async () => {
		server.use(
			http.post('/dialects/{name}/create-view', ({ response }) =>
				response(422).json({
					code: 'invalid_sql',
					message: 'a view takes exactly one query, got 2 statements',
					errors: []
				})
			)
		);
		mount();
		await fireEvent.input(screen.getByLabelText(/View name/), { target: { value: 'v' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Review SQL' }));
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByLabelText('SQL that will run')).toBeNull();
	});

	it('does not offer to run it again when the run ended but its outcome cannot be read', async () => {
		const { started } = serve();
		server.use(
			http.get(
				'/workspaces/{id}/executions/{execution_id}/statements',
				() => HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never
			)
		);
		mount();
		await reachReview();
		await fireEvent.click(screen.getByRole('button', { name: 'Create view' }));
		expect(await screen.findByText(/could not be read/)).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Back to the SQL' })).toBeNull();
		expect(screen.getByRole('link', { name: 'See this run in History' })).toBeTruthy();
		expect(started).toHaveLength(1);
	});

	it('keeps Cancel run off until the run exists, so the click is never lost', async () => {
		serve();
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.post('/workspaces/{id}/executions', async ({ response }) => {
				await gate;
				return response(202).json({
					id: EXEC,
					workspace_id: WS,
					status: 'queued',
					sql: 'x'
				} as never);
			}),
			http.get('/workspaces/{id}/executions/{execution_id}', ({ response }) =>
				response(200).json({ id: EXEC, workspace_id: WS, status: 'running', sql: 'x' } as never)
			)
		);
		mount();
		await reachReview();
		await fireEvent.click(screen.getByRole('button', { name: 'Create view' }));
		const cancel = await screen.findByRole('button', { name: 'Cancel run' });
		expect((cancel as HTMLButtonElement).disabled).toBe(true);
		release();
		await waitFor(() => expect((cancel as HTMLButtonElement).disabled).toBe(false));
	});

	it('opens again with Review SQL usable after closing while it was preparing the SQL', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		serve();
		server.use(
			http.post('/dialects/{name}/create-view', async ({ response }) => {
				await gate;
				return response(200).json({
					supported: true,
					sql: 'CREATE VIEW v AS\nSELECT 1',
					object: 'v'
				});
			})
		);
		const { rerender } = render(SaveViewDialog, {
			props: { open: true, workspaceId: WS, bindingId: BINDING, dialect: 'trino', sql: 'SELECT 1' }
		});
		await fireEvent.input(screen.getByLabelText(/View name/), { target: { value: 'v' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Review SQL' }));
		await rerender({ open: false });
		release();
		await rerender({ open: true });
		const review = await screen.findByRole('button', { name: 'Review SQL' });
		await waitFor(() => expect((review as HTMLButtonElement).disabled).toBe(false));
	});
});
