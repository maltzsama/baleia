import { defineConfig, devices } from '@playwright/test';

// The browser part of `make e2e-sqe`: scripts/sqe-e2e/run.sh runs it after the
// tests of tests/sqe, whose tables, users and workspaces it uses.
export default defineConfig({
	testDir: './e2e-sqe',
	timeout: 120_000,
	expect: { timeout: 30_000 },
	workers: 1,
	retries: process.env.CI ? 1 : 0,
	reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
	use: {
		baseURL: 'http://localhost:18080',
		// tests/sqe checks the certificate of the stack's own CA.
		ignoreHTTPSErrors: true,
		actionTimeout: 30_000,
		// Sign-in goes to Keycloak by its name in the cluster, which run.sh forwards.
		launchOptions: { args: ['--host-resolver-rules=MAP keycloak:8443 127.0.0.1:18443'] },
		trace: 'retain-on-failure',
		screenshot: 'only-on-failure'
	},
	projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }]
});
