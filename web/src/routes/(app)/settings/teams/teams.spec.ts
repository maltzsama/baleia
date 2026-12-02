import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import { http, server } from '../../../../test/server';
import { makeMe } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import TeamsPage from './+page.svelte';

const team = {
	id: '00000000-0000-0000-0000-0000000000d1',
	name: 'Engineering',
	description: 'Platform team',
	created_at: '2026-01-01T00:00:00Z'
};
const other = {
	id: '00000000-0000-0000-0000-0000000000d2',
	name: 'Analytics',
	description: null,
	created_at: '2026-01-01T00:00:00Z'
};
const alice = {
	id: '00000000-0000-0000-0000-0000000000c1',
	name: 'Alice',
	email: 'alice@example.test',
	role: 'member' as const,
	auth_provider: 'local' as const,
	status: 'active' as const,
	created_at: '2026-01-01T00:00:00Z'
};
const bob = {
	id: '00000000-0000-0000-0000-0000000000c2',
	name: 'Bob',
	email: 'bob@example.test',
	role: 'member' as const,
	auth_provider: 'local' as const,
	status: 'active' as const,
	created_at: '2026-01-01T00:00:00Z'
};

function baseHandlers() {
	server.use(
		http.get('/teams', ({ response }) => response(200).json([team, other])),
		http.get('/teams/{id}/members', ({ params, response }) =>
			response(200).json(
				params.id === team.id
					? [
							{ user: alice, role: 'owner', joined_at: '2026-01-01T00:00:00Z' },
							{ user: bob, role: 'member', joined_at: '2026-01-01T00:00:00Z' }
						]
					: []
			)
		)
	);
}

describe('teams settings', () => {
	beforeEach(() => {
		localStorage.clear();
		window.history.replaceState(null, '', '/settings/teams');
	});

	it('shows a member only the teams the server scopes to them', async () => {
		baseHandlers();
		// The server scopes /teams for a member; the page renders that answer.
		server.use(http.get('/teams', ({ response }) => response(200).json([team])));
		renderPage(TeamsPage, {
			me: makeMe({ role: 'member', global_actions: [] }),
			url: '/settings/teams'
		});

		expect(await screen.findByText('Engineering')).toBeTruthy();
		expect(screen.queryByText('Analytics')).toBeNull();
		expect(await screen.findByText('Alice')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'New team' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Add member' })).toBeNull();
	});

	it('lets an admin manage membership and roles', async () => {
		baseHandlers();
		renderPage(TeamsPage, { me: makeMe(), url: '/settings/teams' });

		expect(await screen.findByRole('button', { name: 'New team' })).toBeTruthy();
		await screen.findByText('Engineering');
		expect(screen.getAllByRole('button', { name: 'Add member' }).length).toBe(2);
	});

	it('changes a team role after confirmation', async () => {
		baseHandlers();
		let body: unknown = null;
		server.use(
			http.patch('/teams/{id}/members/{user_id}', async ({ request, response }) => {
				body = await request.json();
				return response(200).json({ user: bob, role: 'owner', joined_at: '2026-01-01T00:00:00Z' });
			})
		);
		renderPage(TeamsPage, { me: makeMe(), url: '/settings/teams' });
		await screen.findByText('Engineering');

		await fireEvent.click(await screen.findByRole('button', { name: 'Make owner' }));
		await fireEvent.click(await screen.findByRole('button', { name: 'Change role' }));

		await waitFor(() => expect(body).toEqual({ role: 'owner' }));
	});

	it('removes a member after confirmation', async () => {
		baseHandlers();
		let removed = false;
		server.use(
			http.delete('/teams/{id}/members/{user_id}', ({ response }) => {
				removed = true;
				return response(204).empty();
			})
		);
		renderPage(TeamsPage, { me: makeMe(), url: '/settings/teams' });
		await screen.findByText('Engineering');

		await fireEvent.click((await screen.findAllByRole('button', { name: 'Remove' }))[0]);
		await fireEvent.click(await screen.findByRole('button', { name: 'Remove member' }));

		await waitFor(() => expect(removed).toBe(true));
	});
	// #477: the teams show before their members, and one team failing to load
	// its members does not hide the others; it can retry.
	it('shows the teams first and retries one failed member list', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		let failOther = true;
		baseHandlers();
		server.use(
			http.get('/teams/{id}/members', async ({ params, response }) => {
				await gate;
				if (params.id === other.id && failOther) {
					return response(404).json({ code: 'not_found', message: 'gone' });
				}
				const user = params.id === team.id ? alice : bob;
				return response(200).json([{ user, role: 'member', joined_at: '2026-01-01T00:00:00Z' }]);
			})
		);
		renderPage(TeamsPage, { me: makeMe() });

		expect(await screen.findByText('Engineering')).toBeTruthy();
		expect(screen.getByText('Analytics')).toBeTruthy();
		expect(screen.getAllByRole('status', { name: 'Loading members' })).toHaveLength(2);

		release();
		expect(await screen.findByText('Alice')).toBeTruthy();
		expect(await screen.findByText('Could not load team members.')).toBeTruthy();

		failOther = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(await screen.findByText('Bob')).toBeTruthy();
	});

	// #1248: the add-member list pages through /users and lists nobody twice.
	describe('add member list', () => {
		const person = (n: number) => ({
			...alice,
			id: `00000000-0000-0000-0000-${String(n).padStart(12, '0')}`,
			name: `Person ${n}`,
			email: `person${n}@example.test`
		});
		const everyone = [alice, bob, ...Array.from({ length: 230 }, (_, i) => person(i + 10))];

		function serveUsers(requests: URLSearchParams[], fail = () => false) {
			server.use(
				http.get('/users', ({ request, response }) => {
					const query = new URL(request.url).searchParams;
					requests.push(query);
					if (fail()) {
						return HttpResponse.json(
							{ code: 'service_unavailable', message: 'down' },
							{ status: 503 }
						) as never;
					}
					const page = Number(query.get('page') ?? 1);
					const size = Number(query.get('per_page') ?? 20);
					return response(200).json({
						data: everyone.slice((page - 1) * size, page * size),
						pagination: {
							page,
							per_page: size,
							total: everyone.length,
							total_pages: Math.ceil(everyone.length / size)
						}
					});
				})
			);
		}

		async function openAdd() {
			renderPage(TeamsPage, { me: makeMe(), url: '/settings/teams' });
			await screen.findByText('Alice');
			await fireEvent.click(screen.getAllByRole('button', { name: 'Add member' })[0]);
			return screen.findByRole('dialog', { name: 'Add team member' });
		}

		it('reaches users past the first 200 with Load more users', async () => {
			baseHandlers();
			const requests: URLSearchParams[] = [];
			serveUsers(requests);
			const dialog = await openAdd();
			const select = within(dialog).getByLabelText('User') as HTMLSelectElement;
			await waitFor(() => expect(select.options.length).toBeGreaterThan(50));

			expect(requests[0].get('per_page')).toBe('100');
			expect([...select.options].some((o) => o.text.includes('Person 239'))).toBe(false);
			await fireEvent.click(within(dialog).getByRole('button', { name: 'Load more users' }));
			await fireEvent.click(await within(dialog).findByRole('button', { name: 'Load more users' }));
			await waitFor(() =>
				expect([...select.options].some((o) => o.text.includes('Person 239'))).toBe(true)
			);
			expect(within(dialog).queryByRole('button', { name: 'Load more users' })).toBeNull();
		});

		it('leaves out the people who are already in the team', async () => {
			baseHandlers();
			serveUsers([]);
			const dialog = await openAdd();
			const select = within(dialog).getByLabelText('User') as HTMLSelectElement;
			await waitFor(() => expect(select.options.length).toBeGreaterThan(5));

			const labels = [...select.options].map((o) => o.text);
			expect(labels.some((label) => label.includes('alice@example.test'))).toBe(false);
			expect(labels.some((label) => label.includes('bob@example.test'))).toBe(false);
			expect(labels.some((label) => label.includes('person10@example.test'))).toBe(true);
		});

		it('offers nobody until the team members are known, and retries a failed lookup', async () => {
			baseHandlers();
			let failing = true;
			server.use(
				http.get('/teams/{id}/members', ({ params, response }) => {
					if (failing && params.id === team.id) {
						return HttpResponse.json(
							{ code: 'service_unavailable', message: 'down' },
							{ status: 503 }
						) as never;
					}
					return response(200).json(
						params.id === team.id
							? [{ user: bob, role: 'member', joined_at: '2026-01-01T00:00:00Z' }]
							: []
					);
				})
			);
			serveUsers([]);
			// Every user fits in one page, so nothing is left to load.
			server.use(
				http.get('/users', ({ response }) =>
					response(200).json({
						data: [alice, bob, person(10)],
						pagination: { page: 1, per_page: 100, total: 3, total_pages: 1 }
					})
				)
			);
			renderPage(TeamsPage, { me: makeMe(), url: '/settings/teams' });
			await screen.findByText('Engineering');
			await fireEvent.click(screen.getAllByRole('button', { name: 'Add member' })[0]);
			const dialog = await screen.findByRole('dialog', { name: 'Add team member' });
			const select = within(dialog).getByLabelText('User') as HTMLSelectElement;

			expect(await within(dialog).findByText(/Could not load the team members/)).toBeTruthy();
			expect(select.disabled).toBe(true);
			expect(select.options.length).toBe(1);
			// Unknown membership is not an empty list of candidates.
			expect(within(dialog).queryByText('Every user is already in this team.')).toBeNull();

			failing = false;
			await fireEvent.click(within(dialog).getByRole('button', { name: 'Retry' }));
			await waitFor(() => expect(select.disabled).toBe(false));
			await waitFor(() => expect(select.options.length).toBe(3));
			expect([...select.options].some((o) => o.text.includes('bob@example.test'))).toBe(false);
		});

		it('shows a failed lookup and retries it', async () => {
			baseHandlers();
			let failing = true;
			serveUsers([], () => failing);
			const dialog = await openAdd();

			expect(await within(dialog).findByText('Could not load users.')).toBeTruthy();
			failing = false;
			await fireEvent.click(within(dialog).getByRole('button', { name: 'Retry' }));
			await waitFor(() => expect(within(dialog).queryByText('Could not load users.')).toBeNull());
			await waitFor(() =>
				expect(
					(within(dialog).getByLabelText('User') as HTMLSelectElement).options.length
				).toBeGreaterThan(5)
			);
		});
	});

	// #1249: the role dialog says what owners can do, which is not managing members.
	it('does not promise owners the management only administrators have', async () => {
		baseHandlers();
		renderPage(TeamsPage, { me: makeMe(), url: '/settings/teams' });
		await screen.findByText('Engineering');

		await fireEvent.click(await screen.findByRole('button', { name: 'Make owner' }));

		const dialog = await screen.findByRole('dialog', { name: 'Change team role' });
		expect(dialog.textContent).toContain('Only administrators change who is on the team');
		expect(dialog.textContent).not.toContain('can manage the team');
	});
});
