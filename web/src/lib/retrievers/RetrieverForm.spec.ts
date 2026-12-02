import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
type Leave = (navigation: {
	cancel: () => void;
	to: { url: URL } | null;
	willUnload: boolean;
}) => void;
const nav = vi.hoisted(() => ({ guards: [] as Leave[] }));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: (callback: Leave) => nav.guards.push(callback)
}));

import { http, server } from '../../test/server';
import { makeWorkspace } from '../../test/factories';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import RetrieverForm from './RetrieverForm.svelte';

const WS = '00000000-0000-0000-0000-000000000001';
const BINDING = '00000000-0000-0000-0000-0000000000b1';

function destination() {
	return {
		binding_id: BINDING,
		engine_catalog_name: 'lake',
		connector: 'iceberg',
		catalog: { id: '00000000-0000-0000-0000-0000000000c1', name: 'lake' },
		engine: { id: '00000000-0000-0000-0000-0000000000e1', name: 'trino', kind: 'trino' }
	};
}

describe('RetrieverForm', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination()])
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({
					valid: true,
					next: ['2026-10-18T03:00:00Z'],
					min_interval_ok: true
				})
			)
		);
	});

	it('lists the writable destinations and previews the schedule from the server', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });

		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());

		await fireEvent.click(screen.getByRole('button', { name: 'Every day at 03:00' }));
		await waitFor(() => expect(screen.getByText(/2026/)).toBeTruthy());
	});

	it('shows the minimum-interval warning from the preview', async () => {
		server.use(
			http.post('/cron/preview', ({ response }) =>
				response(200).json({
					valid: true,
					next: ['2026-10-18T03:00:00Z'],
					min_interval_ok: false
				})
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });

		await waitFor(() => expect(screen.getByText(/The minimum interval is 5 minutes/)).toBeTruthy());
	});
	// #462: a validation result only stands for the SQL and destination it ran on.
	it('drops the validation result when the definition changes', async () => {
		let valid = true;
		server.use(
			http.post('/workspaces/{id}/retrievers/validate', ({ response }) =>
				valid
					? response(200).json({ ok: true })
					: response(422).json({ code: 'validation_error', message: 'bad SQL', errors: [] })
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());
		const sql = screen.getByLabelText('Definition (one SELECT) *');

		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));
		expect(await screen.findByText('Valid on the destination')).toBeTruthy();
		await fireEvent.input(sql, { target: { value: 'SELECT 2' } });
		expect(screen.queryByText('Valid on the destination')).toBeNull();

		valid = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));
		expect(await screen.findByText('Validation failed')).toBeTruthy();
		await fireEvent.input(sql, { target: { value: 'SELECT 3' } });
		expect(screen.queryByText('Validation failed')).toBeNull();
		expect(screen.queryByText('bad SQL')).toBeNull();
	});

	it('keeps the result when only the schedule changes', async () => {
		server.use(
			http.post('/workspaces/{id}/retrievers/validate', ({ response }) =>
				response(200).json({ ok: true })
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());

		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));
		expect(await screen.findByText('Valid on the destination')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Every day at 03:00' }));
		expect(screen.getByText('Valid on the destination')).toBeTruthy();
	});
});

// #1229: Create says what is missing and moves focus to the first field.
describe('RetrieverForm required fields (#1229)', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination()])
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({ valid: true, next: [], min_interval_ok: true })
			)
		);
	});

	it('marks each empty required field and focuses the first', async () => {
		let created = 0;
		server.use(
			http.post('/workspaces/{id}/retrievers', ({ response }) => {
				created += 1;
				return response(201).json({} as never);
			})
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		const create = await screen.findByRole('button', { name: 'Create retriever' });
		expect(screen.queryByRole('alert')).toBeNull();

		await fireEvent.click(create);

		const name = screen.getByLabelText('Name *');
		await waitFor(() => expect(document.activeElement).toBe(name));
		expect(name.getAttribute('aria-invalid')).toBe('true');
		for (const label of ['Namespace', 'Table']) {
			expect(screen.getByLabelText(new RegExp('^' + label)).getAttribute('aria-invalid')).toBe(
				'true'
			);
		}
		expect(screen.getAllByText('This field is required.').length).toBeGreaterThanOrEqual(3);
		expect(created).toBe(0);
	});

	it('clears a mark as soon as its field is filled', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await fireEvent.click(await screen.findByRole('button', { name: 'Create retriever' }));
		const name = screen.getByLabelText('Name *');
		await waitFor(() => expect(name.getAttribute('aria-invalid')).toBe('true'));

		await fireEvent.input(name, { target: { value: 'daily-orders' } });

		await waitFor(() => expect(name.getAttribute('aria-invalid')).toBeNull());
	});
});

// #1236: leaving the retriever form with edits asks first.
describe('RetrieverForm leaving', () => {
	beforeEach(() => {
		nav.guards.length = 0;
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination()])
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({ valid: true, next: [], min_interval_ok: true })
			)
		);
	});

	function leave() {
		const cancel = vi.fn();
		nav.guards.at(-1)?.({
			cancel,
			to: { url: new URL('/retrievers', window.location.origin) },
			willUnload: false
		});
		return cancel;
	}

	it('asks after an edit and not before', async () => {
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		const name = await screen.findByLabelText('Name *');

		expect(leave()).not.toHaveBeenCalled();
		await fireEvent.input(name, { target: { value: 'daily-orders' } });
		expect(leave()).toHaveBeenCalledOnce();
	});
});

// #1250: a request that does not answer is said, not swallowed.
describe('RetrieverForm failures', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace({ id: WS }));
		server.use(
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				response(200).json([destination()])
			),
			http.post('/cron/preview', ({ response }) =>
				response(200).json({ valid: true, next: [], min_interval_ok: true })
			)
		);
	});

	it('says the destinations could not be loaded, and retries to show them', async () => {
		let failing = true;
		server.use(
			http.get('/workspaces/{id}/retrievers/destinations', ({ response }) =>
				failing
					? (HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never)
					: response(200).json([destination()])
			)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });

		expect(await screen.findByText('Could not load the destinations')).toBeTruthy();
		// A failed read is not "no writable destination".
		expect(screen.queryByText('No writable destination')).toBeNull();

		failing = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());
		expect(screen.queryByText('Could not load the destinations')).toBeNull();
	});

	it('says why validating failed when the request does not answer', async () => {
		server.use(
			http.post('/workspaces/{id}/retrievers/validate', () => HttpResponse.error() as never)
		);
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());

		await fireEvent.click(screen.getByRole('button', { name: 'Validate on the destination' }));

		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByText('Valid on the destination')).toBeNull();
	});

	it('says why saving failed when the request does not answer, and keeps the edits', async () => {
		server.use(http.post('/workspaces/{id}/retrievers', () => HttpResponse.error() as never));
		render(RetrieverForm, { props: { ondone: vi.fn() } });
		await waitFor(() => expect(screen.getByText(/trino · lake/)).toBeTruthy());
		await fireEvent.input(screen.getByLabelText('Name *'), { target: { value: 'daily-orders' } });
		await fireEvent.input(screen.getByLabelText('Definition (one SELECT) *'), {
			target: { value: 'SELECT 1' }
		});
		await fireEvent.input(screen.getByLabelText('Namespace *'), { target: { value: 'sales' } });
		await fireEvent.input(screen.getByLabelText('Table *'), { target: { value: 'orders' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Every day at 03:00' }));
		const create = screen.getByRole('button', { name: 'Create retriever' }) as HTMLButtonElement;

		await fireEvent.click(create);

		expect(await screen.findByRole('alert')).toBeTruthy();
		await waitFor(() => expect(create.disabled).toBe(false));
		expect((screen.getByLabelText('Name *') as HTMLInputElement).value).toBe('daily-orders');
	});
});
