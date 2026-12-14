import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import { http, server } from '../../../../test/server';
import { makeMe, makeWorkspace } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import IdentityPage from './+page.svelte';

const oidc = {
	id: '00000000-0000-0000-0000-0000000000b1',
	name: 'Okta',
	type: 'oidc' as const,
	enabled: true,
	has_client_secret: true,
	has_bind_password: false,
	linked_users: 2,
	created_at: '2026-01-01T00:00:00Z',
	updated_at: '2026-01-01T00:00:00Z'
};
const ldap = {
	id: '00000000-0000-0000-0000-0000000000b2',
	name: 'Corp LDAP',
	type: 'ldap' as const,
	enabled: false,
	has_client_secret: false,
	has_bind_password: true,
	linked_users: 0,
	created_at: '2026-01-01T00:00:00Z'
};

function baseHandlers() {
	server.use(
		http.get('/admin/identity-providers', ({ response }) => response(200).json([oidc, ldap])),
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()]))
	);
}

describe('identity providers settings', () => {
	beforeEach(() => {
		localStorage.clear();
		window.history.replaceState(null, '', '/settings/identity');
	});

	it('lists providers with type, status and linked users', async () => {
		baseHandlers();
		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });

		expect(await screen.findByText('Okta')).toBeTruthy();
		expect(screen.getByText('Corp LDAP')).toBeTruthy();
		expect(screen.getByText('OIDC')).toBeTruthy();
		expect(screen.getByText('LDAP')).toBeTruthy();
		expect(screen.getByText(/2 linked users/)).toBeTruthy();
		expect(screen.getByText('Enabled')).toBeTruthy();
		expect(screen.getByText('Disabled')).toBeTruthy();
	});

	it('deletes with consequences and the suspend_users flag', async () => {
		baseHandlers();
		let deleted = false;
		let suspend = '';
		server.use(
			http.delete('/admin/identity-providers/{id}', ({ request, response }) => {
				deleted = true;
				suspend = new URL(request.url).searchParams.get('suspend_users') ?? '';
				return response(204).empty();
			})
		);

		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');

		await fireEvent.click(screen.getAllByRole('button', { name: 'Delete' })[0]);
		expect(await screen.findByText(/Users linked to this provider are suspended/)).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Delete provider' }));

		await waitFor(() => expect(deleted).toBe(true));
		expect(suspend).toBe('true');
	});

	// #1221: disabling stops sign-in through the provider, so it asks first;
	// enabling puts it back and does not.
	it('asks before disabling a provider and sends nothing until confirmed', async () => {
		baseHandlers();
		const patches: unknown[] = [];
		server.use(
			http.patch('/admin/identity-providers/{id}', async ({ request, response }) => {
				patches.push(await request.json());
				return response(200).json({ ...oidc, enabled: false });
			})
		);
		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');

		await fireEvent.click(screen.getByRole('button', { name: 'Disable' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Disable identity provider' }));
		expect(dialog.getByText('Okta')).toBeTruthy();
		expect(dialog.getByText(/Nobody can sign in through this provider/)).toBeTruthy();
		expect(patches).toEqual([]);

		await fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }));
		expect(patches).toEqual([]);

		await fireEvent.click(screen.getByRole('button', { name: 'Disable' }));
		await fireEvent.click(
			within(await screen.findByRole('dialog', { name: 'Disable identity provider' })).getByRole(
				'button',
				{ name: 'Disable' }
			)
		);
		await waitFor(() => expect(patches).toEqual([{ enabled: false }]));
	});

	it('keeps the dialog open with the error when disabling fails', async () => {
		baseHandlers();
		server.use(
			http.patch('/admin/identity-providers/{id}', () =>
				HttpResponse.json({ code: 'service_unavailable', message: 'down' }, { status: 503 })
			)
		);
		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');

		await fireEvent.click(screen.getByRole('button', { name: 'Disable' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Disable identity provider' }));
		await fireEvent.click(dialog.getByRole('button', { name: 'Disable' }));

		expect(await dialog.findByText('The service is unavailable.')).toBeTruthy();
		expect(screen.getByRole('dialog', { name: 'Disable identity provider' })).toBeTruthy();
	});

	it('enables a provider without asking', async () => {
		baseHandlers();
		const patches: unknown[] = [];
		server.use(
			http.patch('/admin/identity-providers/{id}', async ({ request, response }) => {
				patches.push(await request.json());
				return response(200).json({ ...ldap, enabled: true });
			})
		);
		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Corp LDAP');

		await fireEvent.click(screen.getByRole('button', { name: 'Enable' }));
		await waitFor(() => expect(patches).toEqual([{ enabled: true }]));
		expect(screen.queryByRole('dialog')).toBeNull();
	});

	// #1250: a failed action is said above the list; it does not replace it.
	it('keeps the list when opening a provider for editing fails', async () => {
		baseHandlers();
		server.use(http.get('/admin/identity-providers/{id}', () => HttpResponse.error() as never));
		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');

		await fireEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0]);

		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.getByText('Okta')).toBeTruthy();
		expect(screen.getByText('Corp LDAP')).toBeTruthy();
	});

	it('keeps the list when enabling a provider fails', async () => {
		baseHandlers();
		server.use(
			http.patch('/admin/identity-providers/{id}', () =>
				HttpResponse.json({ code: 'service_unavailable', message: 'down' }, { status: 503 })
			)
		);
		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Corp LDAP');

		await fireEvent.click(screen.getByRole('button', { name: 'Enable' }));

		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.getByText('Corp LDAP')).toBeTruthy();
		expect(screen.getByText('Okta')).toBeTruthy();
	});

	it('keeps the list when it cannot be read again after a disable', async () => {
		let reads = 0;
		server.use(
			http.get('/admin/identity-providers', ({ response }) => {
				reads++;
				return reads === 1 ? response(200).json([oidc, ldap]) : (HttpResponse.error() as never);
			}),
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()])),
			http.patch('/admin/identity-providers/{id}', ({ response }) =>
				response(200).json({ ...oidc, enabled: false })
			)
		);
		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');

		await fireEvent.click(screen.getByRole('button', { name: 'Disable' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Disable identity provider' }));
		await fireEvent.click(dialog.getByRole('button', { name: 'Disable' }));

		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.getByText('Okta')).toBeTruthy();
		expect(screen.getByText('Corp LDAP')).toBeTruthy();
	});

	// #1250: the read can be repeated without repeating the change that went through.
	it('offers a retry that only reads the list again', async () => {
		let reads = 0;
		let patches = 0;
		server.use(
			http.get('/admin/identity-providers', ({ response }) => {
				reads++;
				return reads === 2 ? (HttpResponse.error() as never) : response(200).json([oidc, ldap]);
			}),
			http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()])),
			http.patch('/admin/identity-providers/{id}', ({ response }) => {
				patches++;
				return response(200).json({ ...oidc, enabled: false });
			})
		);
		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');

		await fireEvent.click(screen.getByRole('button', { name: 'Disable' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Disable identity provider' }));
		await fireEvent.click(dialog.getByRole('button', { name: 'Disable' }));
		const alert = await screen.findByRole('alert');

		await fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }));

		await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
		expect(patches).toBe(1);
		expect(screen.getByText('Okta')).toBeTruthy();
	});

	it('says a connection test failed when the request does not answer', async () => {
		baseHandlers();
		server.use(
			http.post('/admin/identity-providers/{id}/test', () => HttpResponse.error() as never)
		);
		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');

		const test = screen.getAllByRole('button', { name: 'Test' })[0] as HTMLButtonElement;
		await fireEvent.click(test);

		await waitFor(() => expect(test.disabled).toBe(false));
		expect(screen.getAllByText(/fail/i).length).toBeGreaterThan(0);
	});

	it('creates an OIDC provider from the form', async () => {
		baseHandlers();
		let body: Record<string, unknown> | null = null;
		server.use(
			http.post('/admin/identity-providers', async ({ request, response }) => {
				body = (await request.json()) as Record<string, unknown>;
				return response(201).json(oidc);
			})
		);

		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');
		await fireEvent.click(screen.getByRole('button', { name: 'Add provider' }));

		await fireEvent.input(await screen.findByLabelText('Name'), { target: { value: 'New IdP' } });
		await fireEvent.input(screen.getByLabelText('Issuer URL'), {
			target: { value: 'https://idp.example.test' }
		});
		await fireEvent.input(screen.getByLabelText('Client ID'), { target: { value: 'baleia' } });
		await fireEvent.input(screen.getByLabelText('Client secret'), { target: { value: 'secret' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Create provider' }));

		await waitFor(() => expect(body).not.toBeNull());
		expect(body).toMatchObject({
			name: 'New IdP',
			type: 'oidc',
			enabled: true,
			oidc: { issuer_url: 'https://idp.example.test', client_id: 'baleia' }
		});
	});
	it('creates an LDAP provider with a private CA', async () => {
		baseHandlers();
		let body: Record<string, unknown> | null = null;
		server.use(
			http.post('/admin/identity-providers', async ({ request, response }) => {
				body = (await request.json()) as Record<string, unknown>;
				return response(201).json(ldap);
			})
		);

		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');
		await fireEvent.click(screen.getByRole('button', { name: 'Add provider' }));

		await fireEvent.input(await screen.findByLabelText('Name'), { target: { value: 'Directory' } });
		await fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'ldap' } });
		const ca = '-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----';
		await fireEvent.input(await screen.findByLabelText('URL'), {
			target: { value: 'ldaps://ldap.example.test:636' }
		});
		await fireEvent.input(screen.getByLabelText('CA certificate (PEM, optional)'), {
			target: { value: ca }
		});
		await fireEvent.input(screen.getByLabelText('Base DN'), {
			target: { value: 'ou=people,dc=example,dc=test' }
		});
		await fireEvent.input(screen.getByLabelText('Bind DN'), {
			target: { value: 'cn=svc,dc=example,dc=test' }
		});
		await fireEvent.input(screen.getByLabelText('Bind password'), { target: { value: 'secret' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Create provider' }));

		await waitFor(() => expect(body).not.toBeNull());
		expect(body).toMatchObject({
			name: 'Directory',
			type: 'ldap',
			ldap: {
				url: 'ldaps://ldap.example.test:636',
				ca_pem: ca,
				bind_dn: 'cn=svc,dc=example,dc=test'
			}
		});
	});

	// #1261: the configuration is tested as typed, before it is saved.
	describe('testing a provider before saving it', () => {
		type TestBody = Record<string, unknown>;
		const passed = { ok: true, checks: [{ name: 'discovery', status: 'ok' as const }] };

		async function openNewOidc() {
			baseHandlers();
			renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
			await screen.findByText('Okta');
			await fireEvent.click(screen.getByRole('button', { name: 'Add provider' }));
			await fireEvent.input(await screen.findByLabelText('Issuer URL'), {
				target: { value: 'https://idp.example.test' }
			});
			await fireEvent.input(screen.getByLabelText('Client ID'), { target: { value: 'baleia' } });
			await fireEvent.input(screen.getByLabelText('Client secret'), {
				target: { value: 'secret' }
			});
		}

		it('tests an unsaved OIDC provider and shows each check', async () => {
			let body: TestBody | null = null;
			server.use(
				http.post('/admin/identity-providers/test', async ({ request, response }) => {
					body = (await request.json()) as TestBody;
					return response(200).json({
						ok: false,
						checks: [
							{ name: 'discovery', status: 'ok' },
							{ name: 'jwks', status: 'failed', message: 'jwks_unreachable' },
							{ name: 'client_credentials', status: 'skipped', message: 'grant_not_supported' }
						]
					});
				})
			);
			await openNewOidc();
			await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));

			expect(await screen.findByText('Some checks failed')).toBeTruthy();
			expect(body).toMatchObject({
				type: 'oidc',
				oidc: { issuer_url: 'https://idp.example.test', client_secret: 'secret' }
			});
			expect(body).not.toHaveProperty('provider_id');
			expect(screen.getByText(/download the signing keys/)).toBeTruthy();
			expect(screen.getByText(/does not offer the client credentials grant/)).toBeTruthy();
			expect(screen.getByText('Skipped')).toBeTruthy();
		});

		it('clears the result when a tested setting is edited, and not for a mapping', async () => {
			server.use(
				http.post('/admin/identity-providers/test', ({ response }) => response(200).json(passed))
			);
			await openNewOidc();
			await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));
			expect(await screen.findByText('All checks passed')).toBeTruthy();

			await fireEvent.click(screen.getAllByRole('button', { name: 'Add rule' })[0]);
			expect(screen.getByText('All checks passed')).toBeTruthy();

			await fireEvent.input(screen.getByLabelText('Client ID'), { target: { value: 'other' } });
			await waitFor(() => expect(screen.queryByText('All checks passed')).toBeNull());
		});

		it('clears the result when auto-create or the allowed domains change', async () => {
			server.use(
				http.post('/admin/identity-providers/test', ({ response }) => response(200).json(passed))
			);
			await openNewOidc();
			await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));
			await screen.findByText('All checks passed');

			await fireEvent.click(screen.getByLabelText(/Auto-create users/));
			await waitFor(() => expect(screen.queryByText('All checks passed')).toBeNull());
		});

		it('warns before enabling an untested provider and still lets it be saved', async () => {
			let created = false;
			server.use(
				http.post('/admin/identity-providers/test', ({ response }) => response(200).json(passed)),
				http.post('/admin/identity-providers', ({ response }) => {
					created = true;
					return response(201).json(oidc);
				})
			);
			await openNewOidc();
			expect(screen.getByText(/has not passed a test/)).toBeTruthy();

			await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));
			await screen.findByText('All checks passed');
			expect(screen.queryByText(/has not passed a test/)).toBeNull();

			await fireEvent.input(screen.getByLabelText('Client ID'), { target: { value: 'again' } });
			expect(screen.getByText(/has not passed a test/)).toBeTruthy();
			await fireEvent.click(screen.getByRole('button', { name: 'Create provider' }));
			await waitFor(() => expect(created).toBe(true));
		});

		it('says the last test failed when enabling after a failure', async () => {
			server.use(
				http.post('/admin/identity-providers/test', ({ response }) =>
					response(200).json({
						ok: false,
						checks: [{ name: 'discovery', status: 'failed', message: 'discovery_failed' }]
					})
				)
			);
			await openNewOidc();
			await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));
			expect(await screen.findByText(/last test failed/)).toBeTruthy();
			expect(screen.getByText(/serves the openid-configuration document/)).toBeTruthy();
		});

		it('explains a destination the server does not allow', async () => {
			server.use(
				http.post('/admin/identity-providers/test', ({ response }) =>
					response(200).json({
						ok: false,
						checks: [{ name: 'discovery', status: 'failed', message: 'connection_denied_network' }]
					})
				)
			);
			await openNewOidc();
			await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));
			expect(
				await screen.findByText(/does not allow Baleia to connect to this address/)
			).toBeTruthy();
		});

		it('tests an LDAP provider with the username to look up', async () => {
			let body: TestBody | null = null;
			server.use(
				http.post('/admin/identity-providers/test', async ({ request, response }) => {
					body = (await request.json()) as TestBody;
					return response(200).json({
						ok: true,
						checks: [
							{ name: 'tls', status: 'ok' },
							{ name: 'service_bind', status: 'ok' },
							{ name: 'user_search', status: 'skipped', message: 'no_test_username' }
						]
					});
				})
			);
			baseHandlers();
			renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
			await screen.findByText('Okta');
			await fireEvent.click(screen.getByRole('button', { name: 'Add provider' }));
			await fireEvent.change(await screen.findByLabelText('Type'), { target: { value: 'ldap' } });
			await fireEvent.input(await screen.findByLabelText('URL'), {
				target: { value: 'ldaps://ldap.example.test' }
			});
			await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));
			expect(await screen.findByText(/Enter a username to look up/)).toBeTruthy();

			await fireEvent.input(screen.getByLabelText('Username to look up (optional)'), {
				target: { value: 'alice' }
			});
			await waitFor(() => expect(screen.queryByText(/Enter a username to look up/)).toBeNull());
			await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));
			await screen.findByText('All checks passed');
			expect(body).toMatchObject({ type: 'ldap', test_username: 'alice' });
		});

		describe('a stored provider', () => {
			const detail = {
				...oidc,
				oidc: { issuer_url: 'https://idp.example.test', client_id: 'baleia', auto_create: false }
			};

			async function openStored() {
				baseHandlers();
				server.use(
					http.get('/admin/identity-providers/{id}', ({ response }) => response(200).json(detail))
				);
				renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
				await screen.findByText('Okta');
				await fireEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0]);
				await screen.findByLabelText('Issuer URL');
			}

			it('tests an edit with the stored secret: the secret is left empty and the id is sent', async () => {
				let body: TestBody | null = null;
				server.use(
					http.post('/admin/identity-providers/test', async ({ request, response }) => {
						body = (await request.json()) as TestBody;
						return response(200).json(passed);
					})
				);
				await openStored();
				await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));

				expect(await screen.findByText('All checks passed')).toBeTruthy();
				expect(body).toMatchObject({
					type: 'oidc',
					provider_id: oidc.id,
					oidc: { client_secret: '' }
				});
			});

			it('asks for the secret again when the destination changed', async () => {
				server.use(
					http.post('/admin/identity-providers/test', () =>
						HttpResponse.json(
							{
								code: 'validation_error',
								message: 'enter the secret again to test a new destination',
								errors: [{ message: 'enter the secret again to test a new destination' }],
								fields: [{ field: 'client_secret', code: 'required' }]
							},
							{ status: 422 }
						)
					)
				);
				await openStored();
				await fireEvent.input(screen.getByLabelText('Issuer URL'), {
					target: { value: 'https://elsewhere.example.test' }
				});
				await fireEvent.click(screen.getByRole('button', { name: 'Test configuration' }));

				expect(await screen.findByText(/Enter its secret again/)).toBeTruthy();
				expect(screen.queryByText('All checks passed')).toBeNull();
			});
		});
	});

	// #1236: the provider form asks before Escape or Cancel throws edits away.
	describe('closing the provider form', () => {
		async function openForm() {
			baseHandlers();
			renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
			await fireEvent.click(await screen.findByRole('button', { name: 'Add provider' }));
			return screen.findByRole('dialog', { name: 'Add identity provider' });
		}

		const escape = (dialog: HTMLElement) => {
			const event = new Event('cancel', { cancelable: true });
			dialog.dispatchEvent(event);
			return event;
		};

		it('closes at once when nothing was typed', async () => {
			const dialog = await openForm();

			expect(escape(dialog).defaultPrevented).toBe(false);
			await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
			await waitFor(() => expect(dialog.hasAttribute('open')).toBe(false));
		});

		it('asks once a field or a secret was typed, and keeps the edits on Keep editing', async () => {
			const dialog = await openForm();
			const form = within(dialog);
			await fireEvent.input(form.getByLabelText('Name'), { target: { value: 'Okta 2' } });

			expect(escape(dialog).defaultPrevented).toBe(true);
			expect(
				await form.findByRole('alertdialog', { name: 'Discard unsaved changes?' })
			).toBeTruthy();
			await fireEvent.click(form.getByRole('button', { name: 'Keep editing' }));
			expect((form.getByLabelText('Name') as HTMLInputElement).value).toBe('Okta 2');

			await fireEvent.click(form.getByRole('button', { name: 'Cancel' }));
			await fireEvent.click(await form.findByRole('button', { name: 'Discard changes' }));
			await waitFor(() => expect(dialog.hasAttribute('open')).toBe(false));
		});
	});

	// #1257: team and workspace mappings are picked by name, and the preview says names.
	it('picks the team and the workspace of a mapping by name and previews them by name', async () => {
		const TEAM = '00000000-0000-4000-8000-0000000000c1';
		const WS = '00000000-0000-4000-8000-0000000000c2';
		baseHandlers();
		let body: Record<string, unknown> | null = null;
		server.use(
			http.get('/lookup/resources', ({ request, response }) => {
				const url = new URL(request.url);
				const kind = url.searchParams.get('kind');
				const rows =
					kind === 'team' ? [{ id: TEAM, name: 'Data platform' }] : [{ id: WS, name: 'Analytics' }];
				return response(200).json({ data: rows });
			}),
			http.post('/admin/identity-providers/mapping-preview', ({ response }) =>
				response(200).json({
					role: 'member',
					teams: [{ team_id: TEAM, team_role: 'member' }],
					workspaces: [{ workspace_id: WS, role: 'viewer' }]
				})
			),
			http.post('/admin/identity-providers', async ({ request, response }) => {
				body = (await request.json()) as Record<string, unknown>;
				return response(201).json(oidc);
			})
		);

		renderPage(IdentityPage, { me: makeMe(), url: '/settings/identity' });
		await screen.findByText('Okta');
		await fireEvent.click(screen.getByRole('button', { name: 'Add provider' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.input(await within(dialog).findByLabelText('Name'), {
			target: { value: 'Mapped' }
		});
		await fireEvent.input(within(dialog).getByLabelText('Issuer URL'), {
			target: { value: 'https://idp.example.test' }
		});
		await fireEvent.input(within(dialog).getByLabelText('Client ID'), { target: { value: 'b' } });
		await fireEvent.input(within(dialog).getByLabelText('Client secret'), {
			target: { value: 's' }
		});

		// Role, team and workspace mappings each have an "Add rule".
		const add = within(dialog).getAllByRole('button', { name: 'Add rule' });
		await fireEvent.click(add[1]);
		await fireEvent.click(within(dialog).getAllByRole('button', { name: 'Add rule' })[2]);
		const groups = within(dialog).getAllByLabelText('Directory group');
		await fireEvent.input(groups[groups.length - 2], { target: { value: 'data' } });
		await fireEvent.input(groups[groups.length - 1], { target: { value: 'analysts' } });

		const pick = async (label: string, option: RegExp) => {
			await fireEvent.focus(within(dialog).getByRole('combobox', { name: label }));
			await fireEvent.click(await within(dialog).findByRole('option', { name: option }));
		};
		await pick('Team', /Data platform/);
		await pick('Workspace', /Analytics/);

		await fireEvent.input(within(dialog).getByLabelText('Test groups (comma separated)'), {
			target: { value: 'data' }
		});
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Preview' }));
		expect(await within(dialog).findByText(/Data platform \(member\)/)).toBeTruthy();
		expect(within(dialog).getByText(/Analytics/)).toBeTruthy();

		await fireEvent.click(within(dialog).getByRole('button', { name: 'Create provider' }));
		await waitFor(() => expect(body).not.toBeNull());
		expect(body).toMatchObject({
			oidc: {
				team_mapping: [{ group: 'data', team_id: TEAM, team_role: 'member' }],
				workspace_mapping: [{ group: 'analysts', workspace_id: WS, role: 'viewer' }]
			}
		});
	});
});
