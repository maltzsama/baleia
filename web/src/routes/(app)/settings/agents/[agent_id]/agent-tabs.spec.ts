import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { components } from '#lib/api/schema.js';
import { http, server } from '../../../../../test/server';
import { makeMe } from '../../../../../test/factories';
import { renderPage } from '../../../../../test/render';

const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', () => ({ goto: nav.goto, beforeNavigate: vi.fn() }));
vi.mock('$app/state', async () => {
	const { SvelteURL } = await import('svelte/reactivity');
	const url = new SvelteURL('http://localhost/settings/agents/x');
	return {
		page: {
			url,
			get params() {
				return { agent_id: url.pathname.split('/')[3] };
			}
		}
	};
});

import { page } from '$app/state';
import AgentPage from './+page.svelte';

type Agent = components['schemas']['Agent'];

const A = '00000000-0000-0000-0000-0000000000a1';
const B = '00000000-0000-0000-0000-0000000000b2';

function makeAgent(id: string, name: string): Agent {
	return {
		id,
		owner_id: '00000000-0000-0000-0000-000000000003',
		name,
		description: '',
		status: 'active',
		workspaces: [],
		active_token_count: 0,
		next_token_expiry: null,
		last_used_at: null,
		created_at: '2026-01-01T00:00:00Z',
		allowed_actions: ['view', 'update', 'disable', 'delete', 'manage_tokens', 'manage_policy']
	};
}

function event(id: number, action: string) {
	return {
		id,
		occurred_at: '2026-10-01T12:00:00Z',
		actor_kind: 'agent' as const,
		action,
		resource_type: 'query',
		outcome: 'allowed' as const
	};
}

const engineOne = {
	engine_id: 'e1',
	engine_name: 'engine-one',
	kind: 'trino',
	status: 'ok' as const
};
const reach: components['schemas']['AgentCatalogEligibility'][] = [
	{ catalog_id: 'c1', catalog_name: 'lake-catalog', engines: [engineOne] },
	{ catalog_id: 'c2', catalog_name: 'other-catalog', engines: [engineOne] }
];

let stored: components['schemas']['AgentPolicy'];
let activityCalls = 0;
let optionsFail = false;
let activityFail = false;

function serve() {
	activityCalls = 0;
	server.use(
		http.get('/agents/{agent_id}', ({ params, response }) =>
			response(200).json(
				makeAgent(String(params.agent_id), params.agent_id === A ? 'agent-a' : 'agent-b')
			)
		),
		http.get('/agents/{agent_id}/tokens', ({ response }) => response(200).json([])),
		http.get('/agents/meta', ({ response }) =>
			response(200).json({
				mcp_url: 'https://baleia.example/mcp',
				token_default_ttl_days: 30,
				token_max_ttl_days: 90,
				tools: []
			})
		),
		// The page reads no list of catalogs or engines: they hold only what is on
		// connections the caller owns, and an unmocked request fails the test.
		http.get('/agents/{agent_id}/eligibility', ({ response }) =>
			optionsFail
				? (HttpResponse.json({ code: 'internal_error', message: 'boom' }, { status: 500 }) as never)
				: response(200).json(reach)
		),
		http.get('/agents/{agent_id}/policy', ({ response }) =>
			// Stored catalogs and engines make the pickers show.
			response(200).json({
				policy: { version: 1 },
				stored,
				ceilings: {}
			})
		),
		http.get('/audit/events', ({ request, response }) => {
			activityCalls++;
			if (activityFail) {
				return HttpResponse.json(
					{ code: 'internal_error', message: 'boom' },
					{ status: 500 }
				) as never;
			}
			const actor = new URL(request.url).searchParams.get('actor_id');
			return response(200).json({
				items: [event(1, actor === A ? 'query.run' : 'token.create')],
				next_cursor: null
			});
		})
	);
}

// #1240: the agent tabs load what they show from the URL, however the tab was
// reached, with loading, empty and error states.
describe('agent tabs', () => {
	beforeEach(() => {
		localStorage.clear();
		nav.goto.mockClear();
		stored = { version: 1, catalogs: [], engines: [] };
		optionsFail = false;
		activityFail = false;
		(page.url as URL).href = `http://localhost/settings/agents/${A}`;
		serve();
	});

	it('says that agents cannot use an SQE engine', async () => {
		server.use(
			http.get('/agents/{agent_id}/eligibility', ({ response }) =>
				response(200).json([
					{
						catalog_id: 'c1',
						catalog_name: 'lake-catalog',
						engines: [
							{
								engine_id: 'e2',
								engine_name: 'engine-sqe',
								kind: 'sqe',
								status: 'engine_not_supported'
							}
						]
					}
				])
			)
		);
		renderPage(AgentPage, { me: makeMe() });

		expect(await screen.findByText('engine-sqe')).toBeTruthy();
		expect(screen.getByText('Agents cannot use this engine')).toBeTruthy();
	});

	it('loads the activity of a direct link', async () => {
		(page.url as URL).href = `http://localhost/settings/agents/${A}?tab=activity`;
		renderPage(AgentPage, { me: makeMe() });

		expect(await screen.findByText('query.run')).toBeTruthy();
	});

	// #1251: what the agent touched is shown by name, in one request, with a safe fallback.
	describe('activity resources', () => {
		const CATALOG = '00000000-0000-0000-0000-0000000000c1';
		const HIDDEN = '00000000-0000-0000-0000-0000000000c2';
		const EXECUTION = '00000000-0000-0000-0000-0000000000f1';

		function serveActivity(asked: { catalogs?: string[] }[]) {
			server.use(
				http.get('/audit/events', ({ response }) =>
					response(200).json({
						items: [
							{ ...event(1, 'catalog.read'), resource_type: 'catalog', resource_id: CATALOG },
							{ ...event(2, 'catalog.read'), resource_type: 'catalog', resource_id: HIDDEN },
							{ ...event(3, 'query.run'), resource_type: 'execution', resource_id: EXECUTION }
						],
						next_cursor: null
					})
				),
				http.post('/audit/resolve', async ({ request, response }) => {
					asked.push((await request.json()) as { catalogs?: string[] });
					return response(200).json({ catalogs: { [CATALOG]: { name: 'lake' } } });
				})
			);
		}

		it('names a catalog, says another is unavailable and links an execution', async () => {
			const asked: { catalogs?: string[] }[] = [];
			serveActivity(asked);
			(page.url as URL).href = `http://localhost/settings/agents/${A}?tab=activity`;
			renderPage(AgentPage, { me: makeMe() });

			expect(await screen.findByText('lake')).toBeTruthy();
			expect(await screen.findByText('Unavailable')).toBeTruthy();
			expect(screen.queryByText(CATALOG)).toBeNull();
			expect(screen.getByRole('link', { name: EXECUTION }).getAttribute('href')).toBe(
				`/history?execution=${EXECUTION}`
			);
			// One batch for the whole list.
			expect(asked).toHaveLength(1);
			expect(asked[0].catalogs).toEqual([CATALOG, HIDDEN]);
		});
	});

	it('loads the catalogs and engines of a direct policy link', async () => {
		(page.url as URL).href = `http://localhost/settings/agents/${A}?tab=policy`;
		renderPage(AgentPage, { me: makeMe() });

		expect(await screen.findByText('lake-catalog')).toBeTruthy();
		expect(screen.getByText('other-catalog')).toBeTruthy();
		// Once, though it hosts both catalogs.
		expect(screen.getAllByText('engine-one (trino)')).toHaveLength(1);
	});

	// #1491: the owner of an agent sees what its policy already names.
	it('shows what the policy limits the agent to, also what it no longer reaches', async () => {
		stored = { version: 1, catalogs: ['c1', 'c9'], engines: ['e1', 'e9'] };
		(page.url as URL).href = `http://localhost/settings/agents/${A}?tab=policy`;
		renderPage(AgentPage, { me: makeMe() });

		const checked = async (name: string) =>
			((await screen.findByRole('checkbox', { name })) as HTMLInputElement).checked;
		expect(await checked('lake-catalog')).toBe(true);
		expect(await checked('other-catalog')).toBe(false);
		expect(await checked('engine-one (trino)')).toBe(true);
		expect(await checked('Unavailable (c9)')).toBe(true);
		expect(await checked('Unavailable (e9)')).toBe(true);

		// Taken out, it stays on the page, so that it can be put back.
		await fireEvent.click(screen.getByRole('checkbox', { name: 'Unavailable (c9)' }));
		expect(await checked('Unavailable (c9)')).toBe(false);
	});

	it('shows a failed activity load and retries it', async () => {
		activityFail = true;
		(page.url as URL).href = `http://localhost/settings/agents/${A}?tab=activity`;
		renderPage(AgentPage, { me: makeMe() });
		expect(await screen.findByText('Could not load the activity')).toBeTruthy();

		activityFail = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(await screen.findByText('query.run')).toBeTruthy();
	});

	it('shows failed catalogs and engines and retries them', async () => {
		optionsFail = true;
		(page.url as URL).href = `http://localhost/settings/agents/${A}?tab=policy`;
		renderPage(AgentPage, { me: makeMe() });
		expect(await screen.findAllByText('Could not load the catalogs and engines')).toBeTruthy();

		optionsFail = false;
		await fireEvent.click(screen.getAllByRole('button', { name: 'Try again' })[0]);
		expect(await screen.findByText('lake-catalog')).toBeTruthy();
	});

	it('puts the clicked tab in the URL and loads it', async () => {
		renderPage(AgentPage, { me: makeMe() });
		await fireEvent.click(await screen.findByRole('button', { name: 'Activity' }));

		expect(nav.goto).toHaveBeenCalledWith(`/settings/agents/${A}?tab=activity`, {
			reset: false
		});
		expect(await screen.findByText('query.run')).toBeTruthy();
	});

	it('follows the URL when Back or Forward changes the tab', async () => {
		(page.url as URL).href = `http://localhost/settings/agents/${A}?tab=activity`;
		renderPage(AgentPage, { me: makeMe() });
		await screen.findByText('query.run');

		(page.url as URL).href = `http://localhost/settings/agents/${A}`;
		await waitFor(() => expect(screen.queryByText('query.run')).toBeNull());
		expect(
			screen.getByRole('button', { name: 'Activity' }).getAttribute('aria-current')
		).toBeNull();
	});

	it('ignores the previous agent when it answers late', async () => {
		let answer = () => {};
		const late = new Promise<void>((done) => (answer = done));
		server.use(
			http.get('/agents/{agent_id}', async ({ params, response }) => {
				const first = params.agent_id === A;
				if (first) await late;
				return response(200).json(
					makeAgent(String(params.agent_id), first ? 'agent-a' : 'agent-b')
				);
			})
		);
		renderPage(AgentPage, { me: makeMe() });

		(page.url as URL).href = `http://localhost/settings/agents/${B}`;
		expect(await screen.findByRole('heading', { name: 'agent-b' })).toBeTruthy();
		answer();
		await new Promise((done) => setTimeout(done, 50));
		expect(screen.queryByText('agent-a')).toBeNull();
		expect(screen.getByRole('heading', { name: 'agent-b' })).toBeTruthy();
	});

	it("does not keep the previous agent's activity when the agent changes", async () => {
		(page.url as URL).href = `http://localhost/settings/agents/${A}?tab=activity`;
		renderPage(AgentPage, { me: makeMe() });
		await screen.findByText('query.run');

		(page.url as URL).href = `http://localhost/settings/agents/${B}?tab=activity`;
		expect(await screen.findByText('token.create')).toBeTruthy();
		expect(screen.queryByText('query.run')).toBeNull();
		expect(activityCalls).toBe(2);
	});
});
