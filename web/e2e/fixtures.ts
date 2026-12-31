import AxeBuilder from '@axe-core/playwright';
import {
	test as base,
	expect,
	type Cookie,
	type Page,
	type Request,
	type Response,
	type TestInfo
} from '@playwright/test';

type Role = 'admin' | 'member' | 'viewer';

type Fixtures = {
	/**
	 * Signs in as role and returns the page's access token. The session of an
	 * earlier test of this worker is reused; `fresh` forces the login form.
	 */
	loginAs: (role: Role, options?: { fresh?: boolean }) => Promise<string>;
	/** Fails on serious or critical axe violations. */
	expectNoA11yViolations: (page: Page) => Promise<void>;
};

const REFRESH_COOKIE = 'baleia_refresh';

// One session per role in each worker, handed from one test to the next. The
// refresh token rotates at every use and replaying a used one revokes the whole
// session, so a test takes the cookie and gives back the one it ended with.
const sessions = new Map<Role, Cookie[]>();

async function signIn(page: Page, role: Role, testInfo: TestInfo) {
	await page.goto('/login');
	await page.getByPlaceholder('you@company.com').fill(`${role}@e2e.test`);
	await page.getByPlaceholder('••••••••').fill(process.env.E2E_PASSWORD ?? 'e2e-password');
	// Logins are limited to 10 per minute per IP (#391): on 429, wait for
	// Retry-After, give the test that time back, and sign in again.
	for (let attempt = 0; attempt < 15; attempt++) {
		const response = page.waitForResponse(
			(res) => res.url().endsWith('/api/v1/auth/login') && res.request().method() === 'POST'
		);
		await page.getByRole('button', { name: /sign in/i }).click();
		const login = await response;
		if (login.status() !== 429) break;
		const waitMs = (Number(login.headers()['retry-after'] ?? '6') + 1) * 1000;
		testInfo.setTimeout(testInfo.timeout + waitMs);
		await page.waitForTimeout(waitMs);
	}
	await page.waitForURL('**/sql');
}

export const test = base.extend<Fixtures>({
	loginAs: async ({ page, context }, use, testInfo) => {
		let held: Role | undefined;
		// Each load of the app rotates the cookie and gets an access token.
		let refreshed: Response | undefined;
		const rotating = new Set<Request>();
		const isRefresh = (url: string) => url.endsWith('/api/v1/auth/refresh');
		page.on('request', (request) => {
			if (isRefresh(request.url())) rotating.add(request);
		});
		page.on('requestfinished', (request) => rotating.delete(request));
		page.on('requestfailed', (request) => rotating.delete(request));
		page.on('response', (response) => {
			if (isRefresh(response.url()) && response.ok()) refreshed = response;
		});

		const keepSession = async () => {
			if (!held) return;
			// A rotation in flight would replace the cookie after it was read.
			for (let i = 0; rotating.size > 0 && i < 100; i++) {
				await new Promise((resolve) => setTimeout(resolve, 50));
			}
			if (rotating.size === 0) {
				const cookies = await context.cookies();
				sessions.set(
					held,
					cookies.filter((cookie) => cookie.name === REFRESH_COOKIE)
				);
			}
			held = undefined;
		};

		await use(async (role, { fresh = false } = {}) => {
			await keepSession();
			const saved = fresh ? undefined : sessions.get(role);
			sessions.delete(role);
			await context.clearCookies({ name: REFRESH_COOKIE });
			let restored = false;
			if (saved?.length) {
				await context.addCookies(saved);
				await page.goto('/');
				await page.waitForURL((url) => ['/sql', '/login'].includes(url.pathname));
				restored = new URL(page.url()).pathname === '/sql';
			}
			if (!restored) {
				// A lost session only costs a sign-in.
				await context.clearCookies({ name: REFRESH_COOKIE });
				refreshed = undefined;
				await signIn(page, role, testInfo);
			}
			held = role;
			// The URL turns to /sql only after the app refreshed: the response is here.
			return ((await refreshed!.json()) as { token: string }).token;
		});
		await keepSession();
	},
	expectNoA11yViolations: async ({ page }, use) => {
		await use(async (target) => {
			const results = await new AxeBuilder({ page: target ?? page }).analyze();
			const serious = results.violations.filter(
				(violation) => violation.impact === 'serious' || violation.impact === 'critical'
			);
			expect(serious, JSON.stringify(serious.map((violation) => violation.id))).toEqual([]);
		});
	}
});

export { expect };
