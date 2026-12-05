import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../test/server';
import { makeMe } from '../../../../test/factories';
import { setTestUrl } from '../../../../test/nav.svelte';
import { authStore } from '#lib/stores/auth.svelte.js';
import type { AuditEvent } from '#lib/audit/client.js';
const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({ goto: nav.goto }));
vi.mock('$app/state', async () => ({
	page: (await import('../../../../test/nav.svelte')).testPage
}));

import AuditPage from './+page.svelte';

const ACTOR = '00000000-0000-0000-0000-000000000003';
const WORKSPACE = '00000000-0000-0000-0000-000000000001';

function event(): AuditEvent {
	return {
		id: 1,
		occurred_at: new Date().toISOString(),
		actor_kind: 'user',
		actor_id: ACTOR,
		auth_method: 'session',
		action: 'connection.update',
		resource_type: 'connection',
		resource_id: '00000000-0000-0000-0000-0000000000c1',
		workspace_id: WORKSPACE,
		outcome: 'allowed',
		reason: null,
		request_id: 'req-1',
		trace_id: 'trace-1',
		client_ip: '127.0.0.1',
		user_agent: 'vitest',
		changes: { name: { from: 'old', to: 'new' } }
	};
}

describe('audit page', () => {
	beforeEach(() => {
		authStore.set(makeMe());
		setTestUrl('/settings/audit');
		server.use(
			http.get('/audit/actions', ({ response }) => response(200).json(['connection.update'])),
			http.get('/audit/events', ({ response }) =>
				response(200).json({ items: [event()], next_cursor: null })
			),
			http.post('/audit/resolve', ({ response }) =>
				response(200).json({
					users: { [ACTOR]: { name: 'Ada Lovelace', email: 'ada@example.com' } },
					workspaces: { [WORKSPACE]: { name: 'Personal' } }
				})
			)
		);
	});

	it('renders the event and opens the drawer with its changes', async () => {
		render(AuditPage);

		expect(await screen.findByText('Ada Lovelace')).toBeTruthy();
		expect(screen.getByText('Personal')).toBeTruthy();

		await fireEvent.click(screen.getByText('Ada Lovelace'));
		expect(await screen.findByText('Changes')).toBeTruthy();
		expect(screen.getByText('"old"')).toBeTruthy();
		expect(screen.getByText('"new"')).toBeTruthy();
	});

	// #485: each event opens from a named control, not a focusable row.
	it('opens an event from a named button in its row', async () => {
		render(AuditPage);
		await screen.findByText('Ada Lovelace');

		const open = screen.getByRole('button', { name: /^Open event .* by Ada Lovelace$/ });
		expect(open.closest('td')).toBeTruthy();
		expect(open.closest('tr')?.getAttribute('tabindex')).toBeNull();
		await fireEvent.click(open);
		expect(await screen.findByText('Changes')).toBeTruthy();
		expect(screen.getAllByRole('columnheader')[0].getAttribute('scope')).toBe('col');
	});

	it('sends the selected window as from and to filters', async () => {
		let from: string | null = null;
		server.use(
			http.get('/audit/events', ({ request, response }) => {
				from = new URL(request.url).searchParams.get('from');
				return response(200).json({ items: [], next_cursor: null });
			})
		);
		render(AuditPage);
		await waitFor(() => expect(from).not.toBeNull());
		expect(new Date(from!).getTime()).toBeLessThan(Date.now());
	});

	// #1018: the actor filter takes an id, so an admin can see it.
	it('shows the actor id the filter takes, to an admin', async () => {
		render(AuditPage);

		await screen.findByText('Ada Lovelace');

		expect(screen.getByText(ACTOR)).toBeTruthy();
	});

	it('does not show actor ids to a member', async () => {
		authStore.set(makeMe({ role: 'member', global_actions: [] }));
		render(AuditPage);

		await screen.findByText('Ada Lovelace');

		expect(screen.queryByText(ACTOR)).toBeNull();
	});

	// #1017: the filters apply from the keyboard, as any form does.
	it('applies the filters when the form is submitted', async () => {
		const actors: (string | null)[] = [];
		server.use(
			http.get('/lookup/resources', ({ response }) =>
				response(200).json({
					data: [{ id: ACTOR, name: 'Ada Lovelace', detail: 'ada@example.test' }]
				})
			),
			http.get('/audit/events', ({ request, response }) => {
				actors.push(new URL(request.url).searchParams.get('actor_id'));
				return response(200).json({ items: [event()], next_cursor: null });
			})
		);
		render(AuditPage);
		await screen.findByText('Ada Lovelace');

		// The actor is picked by name; the filter still sends its id (#1257).
		await fireEvent.focus(screen.getByRole('combobox', { name: 'Actor' }));
		await fireEvent.click(await screen.findByRole('option', { name: /Ada Lovelace/ }));
		await fireEvent.submit(screen.getByRole('button', { name: 'Search' }).closest('form')!);

		await waitFor(() => expect(actors).toContain(ACTOR));
	});

	// #1235: the filters go through SvelteKit navigation and keep other parameters.
	it('reads the filters from the URL and keeps the other parameters when it updates it', async () => {
		setTestUrl('/settings/audit?ws=w1&action=connection.update');
		nav.goto.mockClear();
		render(AuditPage);
		await screen.findByText('Ada Lovelace');

		expect((screen.getByLabelText('Action') as HTMLSelectElement).value).toBe('connection.update');
		await waitFor(() => expect(nav.goto).toHaveBeenCalled());
		const [target, options] = nav.goto.mock.calls.at(-1)!;
		expect(target).toBe('/settings/audit?ws=w1&action=connection.update');
		expect(options).toMatchObject({ replace: true });
	});

	// #1235: the filters follow the URL when it changes without leaving the page.
	it('shows the filters of the new URL when it changes', async () => {
		setTestUrl('/settings/audit?action=connection.update');
		const outcomes: (string | null)[] = [];
		server.use(
			http.get('/audit/events', ({ request, response }) => {
				outcomes.push(new URL(request.url).searchParams.get('outcome'));
				return response(200).json({ items: [event()], next_cursor: null });
			})
		);
		render(AuditPage);
		await screen.findByText('Ada Lovelace');
		const before = outcomes.length;

		setTestUrl('/settings/audit?outcome=denied');

		await waitFor(() => expect(outcomes.length).toBeGreaterThan(before));
		expect(outcomes.at(-1)).toBe('denied');
		expect((screen.getByLabelText('Action') as HTMLSelectElement).value).toBe('');
	});

	// #1265: the time range, the actor and the request id are in the URL too.
	it('reads the window, the actor and the request id from the URL', async () => {
		setTestUrl(`/settings/audit?range=24h&actor_id=${ACTOR}&request_id=req-9`);
		const asked: URLSearchParams[] = [];
		server.use(
			http.get('/audit/events', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams);
				return response(200).json({ items: [event()], next_cursor: null });
			})
		);
		render(AuditPage);
		await screen.findByText('Ada Lovelace');

		expect((screen.getByLabelText('Window') as HTMLSelectElement).value).toBe('24h');
		expect(asked[0].get('actor_id')).toBe(ACTOR);
		expect(asked[0].get('request_id')).toBe('req-9');
		const from = Date.parse(asked[0].get('from') ?? '');
		expect(Date.now() - from).toBeGreaterThan(23 * 3600_000);
		expect(Date.now() - from).toBeLessThan(25 * 3600_000);
	});

	it('writes a window and an actor of its own, and never the default window', async () => {
		render(AuditPage);
		await screen.findByText('Ada Lovelace');
		nav.goto.mockClear();

		await fireEvent.change(screen.getByLabelText('Window'), { target: { value: '30d' } });
		await waitFor(() => expect(nav.goto).toHaveBeenCalled());
		expect(String(nav.goto.mock.calls.at(-1)![0])).toContain('range=30d');

		nav.goto.mockClear();
		await fireEvent.change(screen.getByLabelText('Window'), { target: { value: '7d' } });
		await waitFor(() => expect(nav.goto).toHaveBeenCalled());
		expect(String(nav.goto.mock.calls.at(-1)![0])).not.toContain('range=');
	});

	it('does not truncate a request id the URL cannot carry', async () => {
		const long = 'r'.repeat(200);
		const asked: (string | null)[] = [];
		server.use(
			http.get('/audit/events', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams.get('request_id'));
				return response(200).json({ items: [event()], next_cursor: null });
			})
		);
		render(AuditPage);
		await screen.findByText('Ada Lovelace');
		await fireEvent.input(screen.getByLabelText('Request id'), { target: { value: long } });
		await fireEvent.click(screen.getByRole('button', { name: 'Search' }));
		await waitFor(() => expect(asked.at(-1)).toBe(long));
		const loads = asked.length;
		await new Promise((resolve) => setTimeout(resolve, 50));
		// The long id is kept and sent whole, and is not written to the URL.
		expect(asked).toHaveLength(loads);
		expect((screen.getByLabelText('Request id') as HTMLInputElement).value).toBe(long);
		expect(String(nav.goto.mock.calls.at(-1)?.[0])).not.toContain('request_id');
	});

	it('falls back to the default window for one it does not offer', async () => {
		setTestUrl('/settings/audit?range=forever');
		render(AuditPage);
		await screen.findByText('Ada Lovelace');
		expect((screen.getByLabelText('Window') as HTMLSelectElement).value).toBe('7d');
	});

	it('ignores an actor in the link for someone who may not filter by actor', async () => {
		authStore.set(makeMe({ global_actions: [] }));
		setTestUrl(`/settings/audit?actor_id=${ACTOR}`);
		const asked: (string | null)[] = [];
		server.use(
			http.get('/audit/events', ({ request, response }) => {
				asked.push(new URL(request.url).searchParams.get('actor_id'));
				return response(200).json({ items: [event()], next_cursor: null });
			})
		);
		render(AuditPage);
		await screen.findByText('Ada Lovelace');
		expect(asked[0]).toBeNull();
	});

	it('reloads for a URL whose filter was typed but never submitted', async () => {
		const outcomes: (string | null)[] = [];
		server.use(
			http.get('/audit/events', ({ request, response }) => {
				outcomes.push(new URL(request.url).searchParams.get('outcome'));
				return response(200).json({ items: [event()], next_cursor: null });
			})
		);
		render(AuditPage);
		await screen.findByText('Ada Lovelace');
		const before = outcomes.length;

		await fireEvent.change(screen.getByLabelText('Outcome'), { target: { value: 'denied' } });
		setTestUrl('/settings/audit?outcome=denied');

		await waitFor(() => expect(outcomes.length).toBeGreaterThan(before));
		expect(outcomes.at(-1)).toBe('denied');
	});

	it('drops an older load that answers after a newer one', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		let olderAsked = false;
		server.use(
			http.get('/audit/events', async ({ request, response }) => {
				const outcome = new URL(request.url).searchParams.get('outcome');
				if (!outcome) {
					olderAsked = true;
					await gate;
				}
				return response(200).json({
					items: [
						{ ...event(), id: outcome ? 2 : 1, action: outcome ? 'newer.event' : 'older.event' }
					],
					next_cursor: null
				});
			})
		);
		render(AuditPage);
		await waitFor(() => expect(olderAsked).toBe(true));

		setTestUrl('/settings/audit?outcome=denied');
		expect(await screen.findByText('newer.event')).toBeTruthy();
		release();
		await new Promise((resolve) => setTimeout(resolve, 100));

		expect(screen.queryByText('older.event')).toBeNull();
		expect(screen.getByText('newer.event')).toBeTruthy();
	});
});
