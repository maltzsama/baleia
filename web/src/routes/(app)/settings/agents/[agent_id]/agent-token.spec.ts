import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { components } from '#lib/api/schema.js';
import { http, server } from '../../../../../test/server';
import { makeMe } from '../../../../../test/factories';
import { renderPage } from '../../../../../test/render';
import AgentPage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL(
			'http://localhost/settings/agents/00000000-0000-0000-0000-0000000000a1?tab=tokens'
		),
		params: { agent_id: '00000000-0000-0000-0000-0000000000a1' }
	}
}));

type Agent = components['schemas']['Agent'];

const AGENT = '00000000-0000-0000-0000-0000000000a1';
const agent: Agent = {
	id: AGENT,
	owner_id: '00000000-0000-0000-0000-000000000003',
	name: 'etl-pipeline',
	description: 'nightly loads',
	status: 'active',
	workspaces: [{ id: '00000000-0000-0000-0000-000000000001', name: 'Personal' }],
	active_token_count: 0,
	next_token_expiry: null,
	last_used_at: null,
	created_at: '2026-01-01T00:00:00Z',
	allowed_actions: ['view', 'update', 'disable', 'delete', 'manage_tokens', 'manage_policy']
};

// #1241: the agent token uses the shared one-time secret dialog, with the MCP
// setup next to it, and cannot be closed unseen.
describe('agent token secret', () => {
	beforeEach(() => {
		localStorage.clear();
		server.use(
			http.get('/agents/{agent_id}', ({ response }) => response(200).json(agent)),
			http.get('/agents/{agent_id}/tokens', ({ response }) => response(200).json([])),
			http.get('/agents/meta', ({ response }) =>
				response(200).json({
					mcp_url: 'https://baleia.example/mcp',
					token_default_ttl_days: 30,
					token_max_ttl_days: 90,
					tools: []
				})
			),
			http.get('/agents/{agent_id}/eligibility', ({ response }) => response(200).json([])),
			http.get('/agents/{agent_id}/policy', ({ response }) =>
				response(200).json({
					policy: { version: 1 },
					stored: { version: 1 },
					ceilings: {}
				})
			),
			http.post('/agents/{agent_id}/tokens', ({ response }) =>
				response(201).json({
					id: '00000000-0000-0000-0000-0000000000f1',
					name: 'ci',
					prefix: 'bal_agt_abc',
					expires_at: '2027-01-01T00:00:00Z',
					created_at: '2026-01-01T00:00:00Z',
					token: 'bal_agt_secret_value'
				})
			)
		);
	});

	async function createToken() {
		renderPage(AgentPage, { me: makeMe(), url: `/settings/agents/${AGENT}?tab=tokens` });
		await fireEvent.click(await screen.findByRole('button', { name: /New token|Create token/ }));
		const form = await screen.findByRole('dialog', { name: 'Create token' });
		await fireEvent.input(form.querySelector('input') as HTMLInputElement, {
			target: { value: 'ci' }
		});
		await fireEvent.click(
			Array.from(form.querySelectorAll('button')).find(
				(button) => button.textContent?.trim() === 'Create token'
			) as HTMLButtonElement
		);
		return screen.findByRole('dialog', { name: 'Copy this token now' });
	}

	it('shows the token with the MCP setup and asks before Escape or Close discard it', async () => {
		const dialog = await createToken();
		expect(dialog.textContent).toContain('bal_agt_secret_value');
		expect(dialog.textContent).toContain('MCP client snippet');
		expect(dialog.textContent).toContain('"Authorization": "Bearer bal_agt_secret_value"');

		const escape = new Event('cancel', { cancelable: true });
		dialog.dispatchEvent(escape);
		expect(escape.defaultPrevented).toBe(true);
		expect(await screen.findByRole('alertdialog', { name: 'Close without copying?' })).toBeTruthy();
		expect(dialog.textContent).toContain('bal_agt_secret_value');

		await fireEvent.click(screen.getByRole('button', { name: 'Back to the value' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));
		await fireEvent.click(await screen.findByRole('button', { name: 'Close anyway' }));
		await waitFor(() => expect(dialog.hasAttribute('open')).toBe(false));
		expect(document.body.textContent).not.toContain('bal_agt_secret_value');
	});

	it('clears the token from the page once it is acknowledged and closed', async () => {
		const dialog = await createToken();
		await fireEvent.click(screen.getByRole('checkbox', { name: 'I have copied this value' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Done' }));

		await waitFor(() => expect(dialog.hasAttribute('open')).toBe(false));
		expect(document.body.textContent).not.toContain('bal_agt_secret_value');
	});
});
