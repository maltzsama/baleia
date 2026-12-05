import { expect, test } from './fixtures';

// #1214: Save as view shows the SQL the dialect wrote and runs nothing until the
// person confirms. The seeded e2e_tpch connector has no views, so the confirmed run
// ends in the engine's own refusal, shown on the standard error surface, and it is
// listed in History like any other run.
test('@issue-1214 Save as view shows the SQL first, then reports the engine answer', async ({
	page,
	loginAs,
	expectNoA11yViolations
}) => {
	await loginAs('member');
	const catalog = page.getByTestId('catalog-select');
	const tpch = catalog.locator('option', { hasText: 'e2e_tpch' });
	await tpch.waitFor({ state: 'attached', timeout: 15_000 });
	await catalog.selectOption((await tpch.getAttribute('value')) ?? '');
	await page.locator('.cm-content').click();
	await page.keyboard.press('ControlOrMeta+a');
	await page.keyboard.press('Delete');
	await page.keyboard.insertText('SELECT 1 AS one');
	await page.keyboard.press('Escape');

	await page.getByRole('button', { name: 'Save as view' }).click();
	const dialog = page.getByRole('dialog', { name: 'Save as view' });
	await dialog.getByLabel('View name').fill('e2e_one_view');
	await dialog.getByRole('button', { name: 'Review SQL' }).click();
	const statement = dialog.getByLabel('SQL that will run');
	await expect(statement).toContainText('SECURITY INVOKER AS');
	await expect(statement).toContainText('SELECT 1 AS one');
	await expectNoA11yViolations(page);

	await dialog.getByRole('button', { name: 'Create view' }).click();
	await expect(dialog.getByRole('alert')).toBeVisible({ timeout: 30_000 });
	await expect(dialog.getByRole('link', { name: 'See this run in History' })).toBeVisible();
});
