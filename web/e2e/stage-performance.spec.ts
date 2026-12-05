import { expect, test, type Page } from './fixtures';

// #1212: the stages of an executed Trino statement, read only when asked for. The
// coordinator keeps a finished query for a while, so a run that just finished
// has its stages; whichever answer the engine gives, the page must explain it and
// stay accessible.

async function setScript(page: Page, text: string) {
	await page.locator('.cm-content').click();
	await page.keyboard.press('ControlOrMeta+a');
	await page.keyboard.press('Delete');
	await page.keyboard.insertText(text);
	await page.keyboard.press('Escape');
}

test('@issue-1212 a finished run shows its measured stages, or says why not', async ({
	page,
	loginAs,
	expectNoA11yViolations
}) => {
	await loginAs('member');

	await setScript(page, 'SELECT count(*) AS n FROM (SELECT 1 AS x UNION ALL SELECT 2)');
	await page.getByTestId('run-current').click();
	await expect(page.getByTestId('results-area').getByText('2', { exact: true })).toBeVisible({
		timeout: 30_000
	});

	await page.getByRole('button', { name: 'Execution details' }).click();
	const drawer = page.getByRole('dialog', { name: 'Execution details' });
	const show = drawer.getByRole('button', { name: 'Show stage performance' });
	await expect(show).toBeVisible({ timeout: 15_000 });

	// Nothing was read yet; asking reads it, and never runs the query again.
	await show.click();
	await expect(
		drawer
			.getByText('Measured', { exact: true })
			.or(drawer.getByRole('status').filter({ hasText: /engine|run|reached/ }))
	).toBeVisible({ timeout: 15_000 });

	await expectNoA11yViolations(page);
});
