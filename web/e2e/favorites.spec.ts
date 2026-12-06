import { expect, test } from './fixtures';

test('@issue-1344 starred queries can be reopened and removed from Favorites', async ({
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
	await loginAs('member');
	await page.unroute('**/api/v1/auth/login');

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

		await page.goto('/favorites');
		const favorites = page.getByRole('region', { name: 'Favorites' });
		await expect(favorites.getByRole('link', { name })).toBeVisible({ timeout: 15_000 });
		await expectNoA11yViolations(page);

		// It is the server that keeps it: a new page load still has it.
		await page.reload();
		await expect(favorites.getByRole('link', { name })).toBeVisible({ timeout: 15_000 });

		await favorites.getByRole('link', { name }).click();
		await expect(page).toHaveURL(/\/sql\/q\//);
		await page.goBack();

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

test('@issue-1344 legacy Home bookmarks open Favorites', async ({ page, loginAs }) => {
	await loginAs('member');
	await page.goto('/home');
	await expect(page).toHaveURL(/\/favorites$/);
	await expect(page.getByRole('heading', { level: 1, name: 'Favorites' })).toBeVisible();
});

test('@issue-1344 empty Favorites aligns with History at wide and narrow widths', async ({
	page,
	loginAs
}) => {
	await loginAs('member');
	await page.route('**/api/v1/workspaces/*/favorites', (route) =>
		route.fulfill({ json: { data: [] } })
	);
	for (const width of [1440, 390]) {
		await page.setViewportSize({ width, height: 900 });
		await page.goto('/history');
		const heading = page.getByRole('main').getByRole('heading', { level: 1 });
		await expect(heading).toBeVisible();
		const left = await heading.evaluate((el) => el.getBoundingClientRect().left);
		const right = await heading.evaluate((el) => {
			const panel = el.closest('main')!.firstElementChild!;
			return panel.getBoundingClientRect().right - parseFloat(getComputedStyle(panel).paddingRight);
		});
		await page.goto('/favorites');
		await expect(page.getByText('No favorites yet')).toBeVisible();
		expect(await heading.evaluate((el) => el.getBoundingClientRect().left)).toBe(left);
		const region = page.getByRole('region', { name: 'Favorites' });
		const bounds = await region.boundingBox();
		expect(bounds?.x).toBe(left);
		expect(bounds!.x + bounds!.width).toBe(right);
		expect(await region.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
	}
});
