import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { delay } from 'msw';
import { describe, expect, it } from 'vitest';
import { http, server } from '../../../../test/server';
import type { components } from '#lib/api/schema.js';
import { makeApiKey, makeMe, makeWorkspace } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import ServiceAccountsPage from './+page.svelte';

type ApiKey = components['schemas']['ApiKey'];

const account = {
	id: '00000000-0000-0000-0000-0000000005a1',
	name: 'Reporting bot',
	email: 'reporting-bot-1a2b@service-accounts.baleia.invalid',
	description: null,
	status: 'active' as const,
	identity_provider_id: null,
	client_id: null,
	home_workspace_id: null,
	created_at: '2026-01-01T00:00:00Z',
	allowed_actions: ['view', 'update', 'delete', 'manage_tokens'] as (
		'view' | 'update' | 'delete' | 'manage_tokens'
	)[]
};

describe('Settings · Service accounts (#653)', () => {
	it('creates a service account and shows its new token once', async () => {
		let accounts: (typeof account)[] = [];
		const created: unknown[] = [];
		server.use(
			http.get('/service-accounts', ({ response }) => response(200).json(accounts)),
			http.get('/auth/providers', ({ response }) => response(200).json([])),
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()])),
			http.post('/service-accounts', async ({ request, response }) => {
				created.push(await request.json());
				accounts = [account];
				return response(201).json(account);
			}),
			http.get('/service-accounts/{id}/tokens', ({ response }) => response(200).json([])),
			http.post('/service-accounts/{id}/tokens', ({ response }) =>
				response(201).json({
					...makeApiKey({
						id: '00000000-0000-0000-0000-0000000005b1',
						name: 'ci',
						key_prefix: 'bal_abcd'
					}),
					secret: 'bal_the-secret'
				})
			)
		);
		renderPage(ServiceAccountsPage, { me: makeMe() });

		expect(await screen.findByText('No service accounts')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'New service account' }));
		await fireEvent.input(screen.getByLabelText('Name'), { target: { value: 'Reporting bot' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		await waitFor(() => expect(created).toEqual([{ name: 'Reporting bot' }]));

		expect(await screen.findByRole('heading', { name: 'Reporting bot' })).toBeTruthy();
		await fireEvent.input(screen.getByLabelText('Token name'), { target: { value: 'ci' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Issue token' }));
		expect(await screen.findByText('bal_the-secret')).toBeTruthy();
		// The dialog names the account the secret belongs to (#1256).
		expect(screen.getByText('Copy this secret now for Reporting bot')).toBeTruthy();
		// #1020: a token says where it is used, too.
		expect(screen.getByText('http://localhost:3000/api/v1')).toBeTruthy();
		expect(screen.getByText(/curl -H 'X-Api-Key: bal_the-secret'/)).toBeTruthy();
	});
});

// #1256: choosing another account starts its details from nothing.
describe('Settings · Service accounts · switching accounts (#1256)', () => {
	const other = {
		...account,
		id: '00000000-0000-0000-0000-0000000005a2',
		name: 'Billing bot',
		email: 'billing-bot@service-accounts.baleia.invalid'
	};
	const token = (id: string, name: string, overrides: Partial<ApiKey> = {}) =>
		makeApiKey({ id, name, key_prefix: 'bal_abcd', ...overrides });

	function serve(tokens: (accountId: string) => Promise<Response | unknown> | unknown) {
		const revoked: string[] = [];
		server.use(
			http.get('/service-accounts', ({ response }) => response(200).json([account, other])),
			http.get('/auth/providers', ({ response }) => response(200).json([])),
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()])),
			http.get('/service-accounts/{id}/tokens', async ({ params, response }) => {
				const out = (await tokens(String(params.id))) as ReturnType<typeof token>[] | 'fail';
				if (out === 'fail') {
					return response(404).json({ code: 'not_found', message: 'gone' });
				}
				return response(200).json(out);
			}),
			http.delete('/service-accounts/{id}/tokens/{token_id}', ({ params, response }) => {
				revoked.push(`${params.id}:${params.token_id}`);
				return response(204).empty();
			})
		);
		return revoked;
	}

	async function manage(name: string) {
		const row = (await screen.findByText(name)).closest('tr') as HTMLElement;
		await fireEvent.click(within(row).getByRole('button', { name: 'Manage' }));
	}

	it("clears the previous account's tokens, form and error and focuses the details", async () => {
		serve((id) =>
			id === account.id
				? [token('00000000-0000-0000-0000-0000000005c1', 'token-of-reporting')]
				: 'fail'
		);
		renderPage(ServiceAccountsPage, { me: makeMe() });

		await manage('Reporting bot');
		expect(await screen.findByText(/token-of-reporting/)).toBeTruthy();
		await fireEvent.input(screen.getByLabelText('Token name'), { target: { value: 'half-typed' } });

		await manage('Billing bot');

		// Its tokens failed to load: the other account's list must not remain.
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.queryByText(/token-of-reporting/)).toBeNull();
		expect((screen.getByLabelText('Token name') as HTMLInputElement).value).toBe('');
		const details = screen.getByRole('region', { name: 'Billing bot' });
		await waitFor(() => expect(document.activeElement).toBe(details));
	});

	it("ignores the previous account's late token list", async () => {
		serve(async (id) => {
			if (id === account.id) await delay(250);
			return [
				token(
					id === account.id
						? '00000000-0000-0000-0000-0000000005c1'
						: '00000000-0000-0000-0000-0000000005c2',
					id === account.id ? 'token-of-reporting' : 'token-of-billing'
				)
			];
		});
		renderPage(ServiceAccountsPage, { me: makeMe() });

		await manage('Reporting bot');
		await manage('Billing bot');
		expect(await screen.findByText(/token-of-billing/)).toBeTruthy();

		await delay(400);
		expect(screen.queryByText(/token-of-reporting/)).toBeNull();
		expect(screen.getByText(/token-of-billing/)).toBeTruthy();
	});

	it('revokes a token through the account it was listed under', async () => {
		const revoked = serve((id) =>
			id === account.id ? [token('00000000-0000-0000-0000-0000000005c1', 'token-of-reporting')] : []
		);
		renderPage(ServiceAccountsPage, { me: makeMe() });
		await manage('Reporting bot');
		await fireEvent.click(await screen.findByRole('button', { name: 'Revoke token' }));
		await screen.findByRole('dialog');

		await manage('Billing bot');
		// Choosing another account closes the pending revoke: nothing to confirm.
		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		expect(revoked).toEqual([]);
	});

	it('lists a token issued while the user left and came back to the account', async () => {
		let issued = false;
		server.use(
			http.get('/service-accounts', ({ response }) => response(200).json([account, other])),
			http.get('/auth/providers', ({ response }) => response(200).json([])),
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()])),
			http.get('/service-accounts/{id}/tokens', ({ params, response }) =>
				response(200).json(
					params.id === account.id && issued
						? [token('00000000-0000-0000-0000-0000000005c9', 'fresh-token')]
						: []
				)
			),
			http.post('/service-accounts/{id}/tokens', async ({ response }) => {
				await delay(200);
				issued = true;
				return response(201).json({
					...token('00000000-0000-0000-0000-0000000005c9', 'fresh-token'),
					secret: 'bal_secret'
				});
			})
		);
		renderPage(ServiceAccountsPage, { me: makeMe() });
		await manage('Reporting bot');
		await fireEvent.input(await screen.findByLabelText('Token name'), {
			target: { value: 'fresh-token' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Issue token' }));

		// Away and back before the request finishes.
		await manage('Billing bot');
		await manage('Reporting bot');

		expect(await screen.findByText('bal_secret')).toBeTruthy();
		await waitFor(() => expect(screen.getAllByText(/fresh-token/).length).toBeGreaterThan(0));
	});

	// #1275: the managers see how each token was used, and are warned before
	// revoking one a client still relies on.
	it("shows each token's creation, expiry and last use, and warns before revoking one in use", async () => {
		const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
		serve(() => [
			token('00000000-0000-0000-0000-0000000005d1', 'in-use', { last_used_at: ago(10 * 60_000) }),
			token('00000000-0000-0000-0000-0000000005d2', 'spare'),
			token('00000000-0000-0000-0000-0000000005d3', 'ancient', { usage_tracked: false }),
			token('00000000-0000-0000-0000-0000000005d4', 'lapsed', { expires_at: ago(3_600_000) })
		]);
		renderPage(ServiceAccountsPage, { me: makeMe() });
		await manage('Reporting bot');
		await screen.findByText('in-use');

		expect(screen.getByText(/Last used/)).toBeTruthy();
		expect(screen.getAllByText('Never used')).toHaveLength(2);
		expect(screen.getByText('Last use unknown')).toBeTruthy();
		expect(screen.getByText('Expired')).toBeTruthy();
		expect(screen.getAllByText(/Created/).length).toBeGreaterThanOrEqual(4);
		expect(screen.getByRole('heading', { name: 'Replacing a credential safely' })).toBeTruthy();

		const item = screen.getByText('in-use').closest('li') as HTMLElement;
		await fireEvent.click(within(item).getByRole('button', { name: 'Revoke token' }));
		expect(
			await screen.findByText('It was used recently, so a client may still depend on it.')
		).toBeTruthy();
	});

	// #1318: the same scrolling container, padding and heading as Users and Teams.
	it('uses the shared settings layout', async () => {
		server.use(
			http.get('/service-accounts', ({ response }) => response(200).json([])),
			http.get('/auth/providers', ({ response }) => response(200).json([])),
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()]))
		);
		const { container } = renderPage(ServiceAccountsPage, { me: makeMe() });
		await screen.findByText('No service accounts');
		const root = container.querySelector('.overflow-y-auto');
		expect(root?.className).toContain('p-7');
		expect(root?.className).toContain('flex-1');
		expect(screen.getByRole('heading', { level: 1 }).className).toContain('text-xl');
	});
});
