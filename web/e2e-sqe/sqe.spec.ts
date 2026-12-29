import { expect, test, type Locator, type Page } from '@playwright/test';

// Written by tests/sqe: marker is in both catalogs, with another row in each,
// and versions had three writes of one row.
const LAKE_ROW = 'lake-row';
const VAULT_ROW = 'vault-secret-row';

test.beforeEach(async ({ page }) => {
	await page.goto('/login');
	await page.getByRole('button', { name: 'Continue with keycloak' }).click();
	await page.locator('#username').fill('alice');
	await page.locator('#password').fill('sqe-e2e-password');
	await page.locator('#kc-login').click();
	await page.waitForURL(/\/sql/);

	const switcher = page.locator('button[aria-controls="workspace-switcher"]');
	await switcher.click();
	await page
		.locator('#workspace-switcher')
		.getByRole('button', { name: 'sqe-e2e-vault', exact: true })
		.click();
	await expect(switcher).toContainText('sqe-e2e-vault');
});

/** Picks the option whose text has `text`, once the select offers it. */
async function pick(select: Locator, text: string | RegExp) {
	const option = select.locator('option', { hasText: text });
	await expect(option).toHaveCount(1);
	await select.selectOption((await option.getAttribute('value')) ?? '');
}

async function useSQE(page: Page) {
	await pick(page.getByTestId('engine-select'), /^sqe$/);
	await pick(page.getByTestId('catalog-select'), 'lake');
	await pick(page.getByTestId('schema-select'), /^e2e$/);
}

/** Replaces the text of the tab and runs all of it. */
async function run(page: Page, sql: string) {
	await page.locator('.cm-content').click();
	await page.keyboard.press('ControlOrMeta+A');
	await page.keyboard.insertText(sql);
	await page.keyboard.press('ControlOrMeta+Shift+Enter');
}

const cell = (page: Page, text: string) => page.getByRole('gridcell', { name: text, exact: true });

test('@issue-1533 a script with USE moves its tab to the other catalog', async ({ page }) => {
	await useSQE(page);
	await run(page, 'SELECT side FROM marker');
	await expect(cell(page, LAKE_ROW)).toBeVisible();

	await run(page, 'USE vault.e2e; SELECT side FROM marker');
	await expect(cell(page, VAULT_ROW)).toBeVisible();
	await expect(page.getByTestId('catalog-select').locator('option:checked')).toContainText('vault');

	// The next run starts where the script ended.
	await run(page, 'SELECT side AS moved FROM marker');
	await expect(page.getByRole('columnheader', { name: /moved/ })).toBeVisible();
	await expect(cell(page, VAULT_ROW)).toBeVisible();
});

test('@issue-1533 a refused transaction says why', async ({ page }) => {
	await useSQE(page);
	await run(page, 'BEGIN');
	await expect(page.getByText(/no transactions/).first()).toBeVisible();
});

test('@issue-1533 a past version opens from the Snapshots tab', async ({ page }) => {
	await page.getByRole('navigation').getByRole('link', { name: 'Data', exact: true }).click();
	const closed = (name: RegExp) => page.getByRole('button', { name, expanded: false });
	await closed(/^lake\b/).click();
	await closed(/^e2e$/).click();
	await page.getByRole('button', { name: 'versions', exact: true }).click();

	const detail = page.getByTestId('table-detail');
	await expect(detail.getByText('versions', { exact: true }).first()).toBeVisible();
	// Only a table on two engines has the choice.
	const engine = detail.getByLabel('Engine binding');
	if (process.env.SQE_E2E_SETUP === 'both') await pick(engine, /^\s*sqe\b/);
	await detail.getByRole('tab', { name: 'Snapshots' }).click();

	const versions = detail.getByRole('listitem').filter({ hasText: 'Open query' });
	await expect(versions.first()).toContainText('Current');
	await expect(versions.first()).toContainText('Branch main');
	await expect(detail.getByText('Current', { exact: true })).toHaveCount(1);

	// The second newest, from before the last row.
	await versions.nth(1).getByRole('button', { name: 'Open query' }).click();
	await page.waitForURL(/\/sql/);
	await expect(page.locator('.cm-content')).toContainText(
		'FROM lake.e2e.versions FOR VERSION AS OF'
	);
	await page.getByTestId('run-current').click();
	await expect(cell(page, '1')).toBeVisible();
	await expect(cell(page, '2')).toBeVisible();
	await expect(cell(page, '3')).toHaveCount(0);
});

test('@issue-1533 a tab changes engine and reads the same table', async ({ page }) => {
	test.skip(process.env.SQE_E2E_SETUP !== 'both', 'needs Trino beside SQE');
	await useSQE(page);
	await run(page, 'SELECT side AS on_sqe FROM marker');
	await expect(page.getByRole('columnheader', { name: /on_sqe/ })).toBeVisible();
	await expect(cell(page, LAKE_ROW)).toBeVisible();

	await pick(page.getByTestId('engine-select'), /^(?!sqe$).+/);
	await pick(page.getByTestId('catalog-select'), 'lake');
	await pick(page.getByTestId('schema-select'), /^e2e$/);
	await run(page, 'SELECT side AS on_trino FROM marker');
	await expect(page.getByRole('columnheader', { name: /on_trino/ })).toBeVisible();
	await expect(cell(page, LAKE_ROW)).toBeVisible();
});
