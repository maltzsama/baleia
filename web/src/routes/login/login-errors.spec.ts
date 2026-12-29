import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse, http as rawHttp } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import { http, server } from '../../test/server';
import LoginPage from './+page.svelte';

function baseHandlers() {
	server.use(
		http.get('/auth/providers', ({ response }) => response(200).json([])),
		http.get('/auth/me', ({ response }) =>
			response(401).json({ code: 'unauthorized', message: 'no session' })
		),
		http.post('/auth/refresh', ({ response }) =>
			response(401).json({ code: 'unauthorized', message: 'no session' })
		)
	);
}

async function submit(email: string, password: string) {
	await fireEvent.input(screen.getByPlaceholderText('you@company.com'), {
		target: { value: email }
	});
	await fireEvent.input(screen.getByLabelText('Password'), { target: { value: password } });
	await fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
}

describe('login errors by code', () => {
	beforeEach(() => {
		localStorage.clear();
		window.history.replaceState(null, '', '/login');
	});

	it('renders an SSO code from the query and removes it from the address bar', async () => {
		window.history.replaceState(null, '', '/login?error=account_suspended&next=/sql');
		baseHandlers();

		render(LoginPage);

		expect(await screen.findByText(/Account suspended/)).toBeTruthy();
		await waitFor(() => expect(window.location.search).toBe('?next=%2Fsql'));
	});

	it('renders invalid_credentials from the catalog', async () => {
		baseHandlers();
		server.use(
			http.post('/auth/login', ({ response }) =>
				response(401).json({ code: 'invalid_credentials', message: 'nope' })
			)
		);

		render(LoginPage);
		await screen.findByText('Welcome back. Enter your credentials to continue.');
		await submit('ada@example.com', 'wrong');

		expect(await screen.findByText(/Invalid credentials/)).toBeTruthy();
	});

	it('counts down from Retry-After on 429', async () => {
		baseHandlers();
		server.use(
			http.post('/auth/login', ({ response }) =>
				response(429).json(
					{ code: 'rate_limited', message: 'slow down' },
					{ headers: { 'Retry-After': '30' } }
				)
			)
		);

		render(LoginPage);
		await screen.findByText('Welcome back. Enter your credentials to continue.');
		await submit('ada@example.com', 'secret');

		expect(await screen.findByText(/Too many requests\. Try again in 30 s\./)).toBeTruthy();
	});

	it('says it is still checking after one second', async () => {
		baseHandlers();
		server.use(
			http.post('/auth/login', async ({ response }) => {
				await new Promise((resolve) => setTimeout(resolve, 1200));
				return response(401).json({ code: 'invalid_credentials', message: 'nope' });
			})
		);

		render(LoginPage);
		await screen.findByText('Welcome back. Enter your credentials to continue.');
		await submit('ada@example.com', 'secret');

		expect(
			await screen.findByRole('button', { name: 'Checking credentials…' }, { timeout: 2500 })
		).toBeTruthy();
	});
	// #484: the theme switch is a named switch; errors are announced.
	it('names the theme switch and toggles its state', async () => {
		baseHandlers();
		render(LoginPage);
		const toggle = screen.getByRole('switch', { name: 'Dark theme' });
		expect(toggle.tagName).toBe('BUTTON');
		const before = toggle.getAttribute('aria-checked');
		await fireEvent.click(toggle);
		expect(toggle.getAttribute('aria-checked')).not.toBe(before);
		await fireEvent.click(toggle);
	});

	it('announces a sign-in error as an alert', async () => {
		baseHandlers();
		server.use(
			http.post('/auth/login', ({ response }) =>
				response(401).json({ code: 'invalid_credentials', message: 'bad' })
			)
		);
		render(LoginPage);
		await submit('ada@example.com', 'wrong-password');
		expect(await screen.findByRole('alert')).toBeTruthy();
	});

	function countLogins() {
		const bodies: unknown[] = [];
		server.use(
			http.post('/auth/login', async ({ request, response }) => {
				bodies.push(await request.json());
				return response(401).json({ code: 'invalid_credentials', message: 'nope' });
			})
		);
		return bodies;
	}

	it('flags a value that is not an e-mail on the field, without a request', async () => {
		baseHandlers();
		const bodies = countLogins();
		render(LoginPage);
		await submit('alice', 'secret');

		const field = screen.getByLabelText('Email');
		expect((await screen.findByRole('alert')).textContent).toBe('Enter a valid email address.');
		expect(field.getAttribute('aria-invalid')).toBe('true');
		expect(document.activeElement).toBe(field);
		expect(bodies).toEqual([]);

		await fireEvent.input(field, { target: { value: 'alice@example.com' } });
		expect(screen.queryByRole('alert')).toBeNull();
		expect(field.getAttribute('aria-invalid')).toBeNull();
	});

	it('still sends addresses without a dot in the domain', async () => {
		baseHandlers();
		const bodies = countLogins();
		render(LoginPage);
		await submit('admin@localhost', 'secret');

		await waitFor(() => expect(bodies).toEqual([{ email: 'admin@localhost', password: 'secret' }]));
	});

	it('puts a bad_request the server answers on the e-mail field', async () => {
		baseHandlers();
		server.use(
			// The generated types list no 400 for this route; the decoder sends one.
			rawHttp.post('*/auth/login', () =>
				HttpResponse.json(
					{ code: 'bad_request', message: "can't decode JSON body: email" },
					{ status: 400 }
				)
			)
		);
		render(LoginPage);
		await submit('a b@example.com', 'secret');

		expect((await screen.findByRole('alert')).textContent).toBe('Enter a valid email address.');
		expect(screen.queryByText(/Internal error|decode JSON/)).toBeNull();
	});

	it('keeps the internal error for a 500', async () => {
		baseHandlers();
		server.use(
			rawHttp.post('*/auth/login', () =>
				HttpResponse.json({ code: 'internal_error', message: 'internal error' }, { status: 500 })
			)
		);
		render(LoginPage);
		await submit('ada@example.com', 'secret');

		expect(await screen.findByText(/Internal error/)).toBeTruthy();
	});
});
