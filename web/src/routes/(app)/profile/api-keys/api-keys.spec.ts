import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it } from 'vitest';
import { http, server } from '../../../../test/server';
import { makeApiKey, makeMe } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import ApiKeysPage from './+page.svelte';

const key = makeApiKey();

describe('api keys settings', () => {
	beforeEach(() => {
		localStorage.clear();
		window.history.replaceState(null, '', '/profile/api-keys');
	});

	it('creates a key and shows the secret exactly once', async () => {
		server.use(
			http.get('/api-keys', ({ response }) => response(200).json([key])),
			http.post('/api-keys', ({ response }) =>
				response(201).json({ ...key, name: 'agent', secret: 'bal_secret_once' })
			)
		);
		renderPage(ApiKeysPage, { me: makeMe(), url: '/profile/api-keys' });
		await screen.findByText('ci-pipeline');

		await fireEvent.click(screen.getByRole('button', { name: 'Create key' }));
		await fireEvent.input(screen.getByLabelText('Name'), { target: { value: 'agent' } });
		const createButtons = screen.getAllByRole('button', { name: 'Create key' });
		await fireEvent.click(createButtons[createButtons.length - 1]);

		expect(await screen.findByText('bal_secret_once')).toBeTruthy();
		// #1020: where to send it is shown next to the secret.
		expect(screen.getByText('http://localhost:3000/api/v1')).toBeTruthy();
		expect(
			screen.getByText(
				"curl -H 'X-Api-Key: bal_secret_once' http://localhost:3000/api/v1/workspaces"
			)
		).toBeTruthy();

		await fireEvent.click(screen.getByLabelText('I have copied this value'));
		await fireEvent.click(screen.getByRole('button', { name: 'Done' }));
		await waitFor(() => expect(screen.queryByText('bal_secret_once')).toBeNull());
	});

	it('revokes a key after confirmation', async () => {
		let revoked = false;
		server.use(
			http.get('/api-keys', ({ response }) => response(200).json([key])),
			http.delete('/api-keys/{id}', ({ response }) => {
				revoked = true;
				return response(204).empty();
			})
		);
		renderPage(ApiKeysPage, { me: makeMe(), url: '/profile/api-keys' });
		await screen.findByText('ci-pipeline');

		await fireEvent.click(screen.getByRole('button', { name: 'Revoke' }));
		await fireEvent.click(await screen.findByRole('button', { name: 'Revoke key' }));

		await waitFor(() => expect(revoked).toBe(true));
	});

	// #1275: what the list says about each key's life.
	it('shows when keys were last used and when they expire, and warns before revoking one in use', async () => {
		const minutesAgo = (n: number) => new Date(Date.now() - n * 60_000).toISOString();
		server.use(
			http.get('/api-keys', ({ response }) =>
				response(200).json([
					makeApiKey({
						id: '00000000-0000-0000-0000-0000000000a1',
						name: 'busy',
						last_used_at: minutesAgo(5)
					}),
					makeApiKey({ id: '00000000-0000-0000-0000-0000000000a2', name: 'idle' }),
					makeApiKey({
						id: '00000000-0000-0000-0000-0000000000a3',
						name: 'old',
						usage_tracked: false
					}),
					makeApiKey({
						id: '00000000-0000-0000-0000-0000000000a4',
						name: 'lapsed',
						expires_at: minutesAgo(60)
					})
				])
			)
		);
		renderPage(ApiKeysPage, { me: makeMe(), url: '/profile/api-keys' });
		await screen.findByText('busy');

		expect(screen.getByText(/Last used/)).toBeTruthy();
		expect(screen.getAllByText('Never used')).toHaveLength(2);
		expect(screen.getByText('Last use unknown')).toBeTruthy();
		expect(screen.getByText('Expired')).toBeTruthy();
		expect(screen.getByRole('heading', { name: 'Replacing a credential safely' })).toBeTruthy();

		const row = (name: string) =>
			screen.getByText(name).closest('div')!.parentElement!.parentElement!;
		await fireEvent.click(within(row('busy')).getByRole('button', { name: 'Revoke' }));
		expect(
			await screen.findByText('It was used recently, so a client may still depend on it.')
		).toBeTruthy();
	});

	it('does not warn when revoking a key that was never used', async () => {
		server.use(http.get('/api-keys', ({ response }) => response(200).json([key])));
		renderPage(ApiKeysPage, { me: makeMe(), url: '/profile/api-keys' });
		await screen.findByText('ci-pipeline');

		await fireEvent.click(screen.getByRole('button', { name: 'Revoke' }));
		await screen.findByRole('button', { name: 'Revoke key' });
		expect(screen.queryByText(/used recently/)).toBeNull();
	});
});
