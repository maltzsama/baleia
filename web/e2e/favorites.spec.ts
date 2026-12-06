import type { Page } from '@playwright/test';
import { expect, test } from './fixtures';

type Headers = { Authorization: string };

// Create a saved query in every workspace the member has, whichever the page
// shows, so the sidebar and Content both have it. Returns what to clean up.
async function seedQuery(
	page: Page,
	headers: Headers,
	name: string
): Promise<{ ws: string; id: string }[]> {
	const workspaces: { id: string }[] = await (
		await page.request.get('/api/v1/workspaces', { headers })
	).json();
	const created: { ws: string; id: string }[] = [];
	for (const workspace of workspaces) {
		const res = await page.request.post(`/api/v1/workspaces/${workspace.id}/queries`, {
			headers,
			data: { name, sql: 'SELECT 1' }
		});
		if (res.status() === 201) created.push({ ws: workspace.id, id: (await res.json()).id });
	}
	return created;
}

async function signIn(
	page: Page,
	loginAs: (role: 'admin' | 'member' | 'viewer') => Promise<void>
): Promise<Headers> {
	let token = '';
	await page.route('**/api/v1/auth/login', async (route) => {
		const response = await route.fetch();
		if (response.ok()) token = (await response.json()).token;
		await route.fulfill({ response });
	});
	await loginAs('member');
	await page.unroute('**/api/v1/auth/login');
	return { Authorization: `Bearer ${token}` };
}

// #1344: a starred saved query is pinned in the editor sidebar's Starred
// section, follows the person through the server, and can be reopened and
// removed there.
test('@issue-1344 starred queries are pinned in the editor sidebar', async ({
	page,
	loginAs,
	expectNoA11yViolations
}) => {
	const headers = await signIn(page, loginAs);
	const name = `E2E starred ${Date.now()}`;
	const created = await seedQuery(page, headers, name);
	expect(created.length, 'a workspace to save the query in').toBeGreaterThan(0);

	try {
		await page.goto('/sql');
		await page.getByRole('tab', { name: 'Queries' }).click();

		const star = page.getByRole('button', { name: `Favorite ${name}` });
		await expect(star).toBeEnabled({ timeout: 15_000 });
		await star.click();
		await expect(star).toHaveAttribute('aria-pressed', 'true');

		const starred = page.getByRole('region', { name: 'Starred' });
		await expect(starred.getByText(name)).toBeVisible({ timeout: 15_000 });
		await expectNoA11yViolations(page);

		// It is the server that keeps it: a new page load still has it.
		await page.reload();
		await page.getByRole('tab', { name: 'Queries' }).click();
		await expect(starred.getByText(name)).toBeVisible({ timeout: 15_000 });

		// Opening it adds an editor tab; it does not change the URL.
		await starred.getByText(name).click();
		await expect(page.getByRole('tab', { name: new RegExp(name) })).toHaveAttribute(
			'aria-selected',
			'true'
		);

		// Its star removes it from the section.
		await starred.getByRole('button', { name: `Favorite ${name}` }).click();
		await expect(starred.getByText(name)).toBeHidden();
	} finally {
		for (const item of created) {
			await page.request.delete(`/api/v1/workspaces/${item.ws}/queries/${item.id}`, { headers });
		}
	}
});

// #1344: the Starred filter on Content lists the person's starred queries.
test('@issue-1344 the Content Starred filter lists starred queries', async ({ page, loginAs }) => {
	const headers = await signIn(page, loginAs);
	const name = `E2E content star ${Date.now()}`;
	const created = await seedQuery(page, headers, name);
	expect(created.length, 'a workspace to save the query in').toBeGreaterThan(0);
	for (const item of created) {
		await page.request.put(`/api/v1/workspaces/${item.ws}/favorites/saved_query/${item.id}`, {
			headers
		});
	}

	try {
		await page.goto('/content');
		await page.getByRole('button', { name: 'Starred' }).click();
		await expect(page.getByText(name)).toBeVisible({ timeout: 15_000 });
	} finally {
		for (const item of created) {
			await page.request.delete(`/api/v1/workspaces/${item.ws}/queries/${item.id}`, { headers });
		}
	}
});
