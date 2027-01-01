import type { Page } from '@playwright/test';
import { expect, test } from './fixtures';

// #1570: tag a table's columns from the data explorer's Columns tab, with the
// known tags as suggestions, and check the screen in both languages. The seed
// (cmd/e2e-seed) created e2e_governed.sales.customers as an Iceberg REST table;
// its metadata needs one sync pass on a fresh cluster.
type AuthHeaders = { Authorization: string };

async function findGoverned(
	page: Page,
	headers: AuthHeaders
): Promise<{ catalogId: string; ws: string }> {
	const workspaces: { id: string }[] = await (
		await page.request.get('/api/v1/workspaces', { headers })
	).json();
	for (const workspace of workspaces) {
		const catalogs: { id: string; name?: string }[] = await (
			await page.request.get(`/api/v1/workspaces/${workspace.id}/metadata/catalogs`, { headers })
		).json();
		const found = catalogs.find((item) => item.name === 'E2E Governed');
		if (found) return { catalogId: found.id, ws: workspace.id };
	}
	throw new Error('seeded e2e_governed catalog was not found');
}

async function syncCatalog(page: Page, headers: AuthHeaders, catalogId: string) {
	const runs = `/api/v1/catalogs/${catalogId}/metadata/sync-runs?limit=1`;
	const sync = await page.request.post(`/api/v1/catalogs/${catalogId}/metadata/sync`, { headers });
	expect([202, 409]).toContain(sync.status());
	await expect
		.poll(
			async () => {
				const list: { status: string }[] = await (await page.request.get(runs, { headers })).json();
				return list[0]?.status;
			},
			{ timeout: 90_000 }
		)
		.toBe('finished');
}

test('@issue-1570 the admin tags a column, and the screen is accessible in both languages', async ({
	page,
	loginAs,
	expectNoA11yViolations
}) => {
	test.setTimeout(180_000);
	const token = await loginAs('admin');
	const headers = { Authorization: `Bearer ${token}` };
	const { catalogId, ws } = await findGoverned(page, headers);
	await syncCatalog(page, headers, catalogId);

	// Start from no tags on the column, so a rerun sees the same state.
	const reset = await page.request.put(
		`/api/v1/catalogs/${catalogId}/tables/sales/customers/column-tags`,
		{ headers, data: { columns: [{ name: 'email', tags: [] }] } }
	);
	expect(reset.status()).toBe(200);

	await page.goto(`/data?ws=${ws}&catalog=${catalogId}&ns=sales&table=customers&tab=columns`);
	const detail = page.getByTestId('table-detail');
	await expect(detail).toBeVisible();
	const column = detail.locator('[data-column="email"]');
	await expect(column).toBeVisible({ timeout: 30_000 });
	await column.locator('button').first().click();
	await expectNoA11yViolations(page);

	await column.getByRole('button', { name: 'Edit tags of email' }).click();
	const dialog = page.getByRole('dialog', { name: 'Tags of email' });
	await expect(dialog).toBeVisible();
	await expectNoA11yViolations(page);

	await dialog.getByLabel('Add a tag').fill('pii');
	await dialog.getByRole('button', { name: 'Add', exact: true }).click();
	await dialog.getByRole('button', { name: 'Save' }).click();
	await expect(dialog).toBeHidden();
	await expect(column.getByText('pii', { exact: true })).toBeVisible();

	// Portuguese: the same screen passes the checks.
	await page.evaluate(() => localStorage.setItem('PARAGLIDE_LOCALE', 'pt-BR'));
	await page.reload();
	await expect(detail).toBeVisible();
	const columnPt = detail.locator('[data-column="email"]');
	await expect(columnPt).toBeVisible({ timeout: 30_000 });
	await columnPt.locator('button').first().click();
	await expect(columnPt.getByText('pii', { exact: true })).toBeVisible();
	await expectNoA11yViolations(page);

	await columnPt.getByRole('button', { name: 'Editar tags de email' }).click();
	const dialogPt = page.getByRole('dialog', { name: 'Tags de email' });
	await expect(dialogPt).toBeVisible();
	await expectNoA11yViolations(page);
});

test('@issue-1570 a member who does not manage the catalog gets no edit control', async ({
	page,
	loginAs
}) => {
	test.setTimeout(180_000);
	// Only an admin may run a metadata pass; the member then reads the synced table.
	const adminToken = await loginAs('admin');
	const adminHeaders = { Authorization: `Bearer ${adminToken}` };
	const token = await loginAs('member');
	const headers = { Authorization: `Bearer ${token}` };
	const { catalogId, ws } = await findGoverned(page, headers);
	await syncCatalog(page, adminHeaders, catalogId);

	// The permission read settles before the absence assertion below; otherwise
	// the missing button could only mean the read is still pending.
	const permissionRead = page.waitForResponse(
		(response) =>
			response.request().method() === 'GET' &&
			/\/api\/v1\/catalogs\/[0-9a-f-]{36}$/.test(new URL(response.url()).pathname)
	);
	await page.goto(`/data?ws=${ws}&catalog=${catalogId}&ns=sales&table=customers&tab=columns`);
	const detail = page.getByTestId('table-detail');
	await expect(detail).toBeVisible();
	const column = detail.locator('[data-column="email"]');
	await expect(column).toBeVisible({ timeout: 30_000 });
	await permissionRead;
	await column.locator('button').first().click();
	await expect(column.getByRole('button', { name: /Edit tags/ })).toHaveCount(0);
});
