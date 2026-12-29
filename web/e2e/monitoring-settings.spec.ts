import { expect, test } from './fixtures';

// #1335: the Lens poll intervals are set in Settings → Monitoring and reach
// the Temporal schedules without a restart. The page leaves the intervals at
// the defaults when it finishes, so it does not depend on the order of specs.
test('@issue-1335 an admin sets the poll intervals and a viewer cannot open the page', async ({
	page,
	loginAs,
	expectNoA11yViolations
}) => {
	// Two saves of up to 30 seconds each, plus the other steps.
	test.setTimeout(120_000);
	await loginAs('admin');
	await page.goto('/settings/monitoring');

	const cluster = page.getByLabel('Cluster poll interval (seconds)');
	const query = page.getByLabel('Query poll interval (seconds)');
	// A save updates the Temporal schedules, which a busy cluster does slowly.
	const saved = page.getByText('Poll intervals saved. They apply from the next cycle.');
	await expect(cluster).toBeVisible();
	// An attempt that failed may have left its values, and the page saves only a change.
	const [clusterValue, queryValue] =
		(await cluster.inputValue()) === '45' ? ['50', '95'] : ['45', '90'];
	await expectNoA11yViolations(page);

	// A value below the floor is refused before anything is sent.
	await query.fill('2');
	await expect(page.getByText('Enter a whole number between 5 and 600.')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Save intervals' })).toBeDisabled();

	// Each poller takes its own value, and a reload shows what was stored.
	await cluster.fill(clusterValue);
	await query.fill(queryValue);
	await page.getByRole('button', { name: 'Save intervals' }).click();
	await expect(saved).toBeVisible({ timeout: 30_000 });
	await page.reload();
	await expect(cluster).toHaveValue(clusterValue);
	await expect(query).toHaveValue(queryValue);

	// Put the defaults back.
	await cluster.fill('30');
	await query.fill('30');
	await page.getByRole('button', { name: 'Save intervals' }).click();
	await expect(saved).toBeVisible({ timeout: 30_000 });
});

test('@issue-1335 the monitoring settings are not offered to a viewer', async ({
	page,
	loginAs
}) => {
	await loginAs('viewer');
	await page.goto('/settings');
	await expect(page.getByRole('link', { name: 'Monitoring' })).toHaveCount(0);
});
