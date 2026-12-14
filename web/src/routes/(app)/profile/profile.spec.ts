import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { tick } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import GlobalNav from '#lib/components/GlobalNav.svelte';
import { setAppLocale } from '#lib/i18n/locale.svelte.js';
import { authStore } from '../../../lib/stores/auth.svelte';
import { makeMe } from '../../../test/factories';
import { renderPage } from '../../../test/render';
import { http, server } from '../../../test/server';
import Page from './+page.svelte';

vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/profile'), params: {} }
}));

describe('profile page', () => {
	afterEach(() => setAppLocale('en'));

	// The page mounts before /auth/me resolves on a cold load, so it must not
	// keep the empty values it was created with (#1078).
	it('fills the fields when the user arrives after the page mounts', async () => {
		authStore.set(null);
		renderPage(Page);

		authStore.set(makeMe({ name: 'Ada Lovelace', email: 'ada@example.com' }));
		await tick();

		expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('Ada Lovelace');
		expect((screen.getByLabelText('Email') as HTMLInputElement).value).toBe('ada@example.com');
	});

	// The API sends auth_provider local|oidc|ldap; the page compared it with
	// "password", so no account could change its e-mail or password.
	it('shows the e-mail read-only and lets a local account change its password', () => {
		renderPage(Page, { me: makeMe({ auth_provider: 'local' }) });
		expect((screen.getByLabelText('Email') as HTMLInputElement).disabled).toBe(true);
		expect(screen.getByRole('button', { name: /change password/i })).toBeTruthy();
	});

	it('leaves the password to the directory for an SSO account', () => {
		renderPage(Page, { me: makeMe({ auth_provider: 'oidc' }) });
		expect((screen.getByLabelText('Email') as HTMLInputElement).disabled).toBe(true);
		expect(screen.queryByRole('button', { name: /change password/i })).toBeNull();
	});

	it('keeps session permissions and translates the navigation when saving the language', async () => {
		const me = makeMe({
			locale: 'en',
			global_actions: ['manage_data_policies', 'manage_users'],
			personal_workspace_id: '00000000-0000-0000-0000-000000000001'
		});
		server.use(
			http.patch('/me', async ({ request, response }) => {
				const body = await request.json();
				// The API refuses another address, so the page sends none.
				expect(body).not.toHaveProperty('email');
				const { locale } = body;
				return response(200).json({
					id: me.id,
					name: me.name,
					email: me.email,
					role: me.role,
					auth_provider: me.auth_provider,
					created_at: me.created_at,
					status: 'active',
					locale
				});
			})
		);
		renderPage(Page, { me });
		renderPage(GlobalNav);
		expect(screen.getByRole('link', { name: 'Governance' })).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Settings' })).toBeTruthy();

		await fireEvent.change(screen.getByLabelText('Interface language'), {
			target: { value: 'pt-BR' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		await screen.findByRole('heading', { name: 'Perfil' });
		expect(screen.getByRole('link', { name: 'Governança' })).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Configurações' })).toBeTruthy();
		expect(authStore.user?.features).toEqual(me.features);
		expect(authStore.user?.personal_workspace_id).toBe(me.personal_workspace_id);
	});

	it('remembers the editor syntax theme chosen in the profile (#1188)', async () => {
		localStorage.clear();
		renderPage(Page, { me: makeMe() });

		const select = screen.getByLabelText('Syntax theme') as HTMLSelectElement;
		expect(select.value).toBe('follow-app');
		// The preview is a real read-only editor wearing the installed theme.
		expect(screen.getByTestId('theme-preview').querySelector('.cm-editor')).toBeTruthy();

		await fireEvent.change(select, { target: { value: 'dracula' } });

		expect(localStorage.getItem('baleia.workbench.editor-theme')).toBe('dracula');
	});
});

// #1250: a save that fails for any reason says so, ends its loading state and can be tried again.
describe('profile failures', () => {
	afterEach(() => setAppLocale('en'));

	it('says why saving the profile failed, and saves on the next try', async () => {
		let failing = true;
		const me = makeMe({ auth_provider: 'local' });
		server.use(
			http.patch('/me', ({ response }) =>
				failing
					? (HttpResponse.error() as never)
					: response(200).json({
							id: me.id,
							name: me.name,
							email: me.email,
							role: me.role,
							auth_provider: me.auth_provider,
							created_at: me.created_at,
							status: 'active',
							locale: me.locale
						})
			)
		);
		renderPage(Page, { me });

		const save = screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement;
		await fireEvent.click(save);
		expect(await screen.findByRole('alert')).toBeTruthy();
		await waitFor(() => expect(save.disabled).toBe(false));

		failing = false;
		await fireEvent.click(save);
		await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
	});

	it('says why changing the password failed, and ends its loading state', async () => {
		server.use(http.patch('/me/password', () => HttpResponse.error() as never));
		renderPage(Page, { me: makeMe({ auth_provider: 'local' }) });

		await fireEvent.input(screen.getByLabelText('Current password'), { target: { value: 'old' } });
		await fireEvent.input(screen.getByLabelText('New password'), {
			target: { value: 'new-secret' }
		});
		await fireEvent.input(screen.getByLabelText('Confirm new password'), {
			target: { value: 'new-secret' }
		});
		const change = screen.getByRole('button', { name: /change password/i }) as HTMLButtonElement;
		await fireEvent.click(change);

		expect(await screen.findByRole('alert')).toBeTruthy();
		await waitFor(() => expect(change.disabled).toBe(false));
	});
});
