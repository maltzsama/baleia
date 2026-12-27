import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { describe, expect, it, vi } from 'vitest';
import { http, server } from '../../test/server';
import { makeConnection, makeProvider, makeTestResult } from '../../test/factories';
import EditConnectionDialog from './EditConnectionDialog.svelte';

const CONNECTION = '00000000-0000-0000-0000-0000000000e1';

function mount() {
	return render(EditConnectionDialog, {
		props: {
			open: true,
			connection: makeConnection({ id: CONNECTION, name: 'analytics' }),
			providers: [makeProvider()],
			onsaved: vi.fn()
		}
	});
}

describe('EditConnectionDialog test of unsaved changes (#1259)', () => {
	it('tests what is typed, not what is saved, and saves nothing', async () => {
		let sent: unknown;
		let patched = false;
		server.use(
			http.post('/catalog-connections/{id}/test-changes', async ({ request, response }) => {
				sent = await request.json();
				return response(200).json(makeTestResult());
			}),
			http.patch('/catalog-connections/{id}', ({ response }) => {
				patched = true;
				return response(200).json(makeConnection());
			})
		);
		mount();
		await fireEvent.input(screen.getByLabelText(/Host/), { target: { value: 'db2' } });
		await fireEvent.input(screen.getByLabelText(/Password/), { target: { value: 'typed' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Test changes' }));

		expect(await screen.findByText('All checks passed')).toBeTruthy();
		expect(sent).toMatchObject({
			name: 'analytics',
			config: { host: 'db2' },
			credentials: { password: 'typed' }
		});
		expect(patched).toBe(false);
	});

	it('clears the result as soon as a field is edited', async () => {
		server.use(
			http.post('/catalog-connections/{id}/test-changes', ({ response }) =>
				response(200).json(makeTestResult())
			)
		);
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Test changes' }));
		expect(await screen.findByText('All checks passed')).toBeTruthy();

		await fireEvent.input(screen.getByLabelText(/Database/), { target: { value: 'other' } });
		await waitFor(() => expect(screen.queryByText('All checks passed')).toBeNull());
	});

	it('drops the answer of a test that an edit made stale', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.post('/catalog-connections/{id}/test-changes', async ({ response }) => {
				await gate;
				return response(200).json(makeTestResult());
			})
		);
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Test changes' }));
		await fireEvent.input(screen.getByLabelText(/Database/), { target: { value: 'other' } });
		release();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(screen.queryByText('All checks passed')).toBeNull();
	});

	it('asks for the credential again when the destination changed', async () => {
		server.use(
			http.post('/catalog-connections/{id}/test-changes', () =>
				HttpResponse.json(
					{
						code: 'validation_error',
						message: 'enter the credentials again to test a new destination',
						errors: [{ message: 'enter the credentials again to test a new destination' }],
						fields: [{ field: 'password', code: 'required' }]
					},
					{ status: 422 }
				)
			)
		);
		mount();
		await fireEvent.input(screen.getByLabelText(/Host/), { target: { value: 'elsewhere' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Test changes' }));

		expect(await screen.findByText(/Enter its credentials again|credentials again/)).toBeTruthy();
		expect(screen.queryByText('All checks passed')).toBeNull();
	});

	it('shows a failed test with what to fix', async () => {
		server.use(
			http.post('/catalog-connections/{id}/test-changes', ({ response }) =>
				response(200).json(
					makeTestResult({
						success: false,
						error_code: 'auth_failed',
						checks: [{ name: 'metadata', ok: false, error_code: 'auth_failed' }]
					})
				)
			)
		);
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Test changes' }));
		expect(await screen.findByText(/credentials were rejected/)).toBeTruthy();
	});

	it('clears a refusal of the test when a field is edited', async () => {
		server.use(
			http.post('/catalog-connections/{id}/test-changes', () =>
				HttpResponse.json(
					{
						code: 'validation_error',
						message: 'invalid connection config',
						errors: [{ field: 'port', message: 'port must be between 1 and 65535' }],
						fields: []
					},
					{ status: 422 }
				)
			)
		);
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Test changes' }));
		expect(await screen.findByText(/port must be between/)).toBeTruthy();

		await fireEvent.input(screen.getByLabelText(/Host/), { target: { value: 'db2' } });
		await waitFor(() => expect(screen.queryByText(/port must be between/)).toBeNull());
	});
});

// #1449: editing the engine's connection warns as registering it does.
describe('EditConnectionDialog with TLS to protect a user token', () => {
	it('warns when TLS is turned off', async () => {
		render(EditConnectionDialog, {
			props: {
				open: true,
				connection: makeConnection({ config: { tls: 'true' } }),
				providers: [
					makeProvider({
						config_schema: [
							{
								key: 'tls',
								label: 'TLS',
								type: 'bool',
								required: false,
								secret: false,
								user_token_exposed_when_off: true
							}
						]
					})
				],
				onsaved: vi.fn()
			}
		});
		expect(screen.queryByRole('alert', { hidden: true })).toBeNull();
		await fireEvent.click(screen.getByRole('checkbox', { name: 'TLS', hidden: true }));
		expect(screen.getByRole('alert', { hidden: true }).textContent).toContain(
			'access token crosses the network unencrypted'
		);
	});
});
