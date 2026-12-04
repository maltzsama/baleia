import { expect, test } from './fixtures';

// #1213: a favorite is kept by the server for the person and the workspace, so it
// is on the home page after a reload, and removing it there removes it everywhere.
test('@issue-1213 a favorite is kept on the home page and removed from it', async ({
	page,
	loginAs,
	expectNoA11yViolations
}) => {
	let token = '';
	await page.route('**/api/v1/auth/login', async (route) => {
		const response = await route.fetch();
		if (response.ok()) token = (await response.json()).token;
		await route.fulfill({ response });
	});
	await loginAs('member', { landing: 'home' });
	await page.unroute('**/api/v1/auth/login');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

	// A saved query in every workspace the member has, whichever the page shows.
	const headers = { Authorization: `Bearer ${token}` };
	const workspaces: { id: string }[] = await (
		await page.request.get('/api/v1/workspaces', { headers })
	).json();
	const name = `E2E favorite ${Date.now()}`;
	const created: { ws: string; id: string }[] = [];
	for (const workspace of workspaces) {
		const res = await page.request.post(`/api/v1/workspaces/${workspace.id}/queries`, {
			headers,
			data: { name, sql: 'SELECT 1' }
		});
		if (res.status() === 201) created.push({ ws: workspace.id, id: (await res.json()).id });
	}
	expect(created.length, 'a workspace to save the query in').toBeGreaterThan(0);

	try {
		await page.goto('/sql');
		await page.getByRole('tab', { name: 'Queries' }).click();
		const star = page.getByRole('button', { name: `Favorite ${name}` });
		await expect(star).toBeEnabled({ timeout: 15_000 });
		await star.click();
		await expect(star).toHaveAttribute('aria-pressed', 'true');

		await page.goto('/home');
		const favorites = page.getByRole('region', { name: 'Favorites' });
		await expect(favorites.getByRole('link', { name })).toBeVisible({ timeout: 15_000 });
		await expectNoA11yViolations(page);

		// It is the server that keeps it: a new page load still has it.
		await page.reload();
		await expect(favorites.getByRole('link', { name })).toBeVisible({ timeout: 15_000 });

		await favorites.getByRole('button', { name: `Favorite ${name}` }).click();
		await expect(favorites.getByRole('link', { name })).toBeHidden();
		await page.reload();
		await expect(page.getByRole('region', { name: 'Favorites' })).toBeVisible();
		await expect(favorites.getByRole('link', { name })).toBeHidden();
	} finally {
		for (const item of created) {
			await page.request.delete(`/api/v1/workspaces/${item.ws}/queries/${item.id}`, { headers });
		}
	}
});

test('@issue-1213 / opens the home page, and the editor once that is chosen', async ({
	page,
	loginAs
}) => {
	await loginAs('member', { landing: 'home' });
	await expect(page).toHaveURL(/\/home$/);
	await page.goto('/profile');
	await page.getByLabel('Start page').selectOption('sql');
	await page.goto('/');
	await expect(page).toHaveURL(/\/sql$/);
});
