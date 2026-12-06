import { expect, test } from './fixtures';
import type { Locator, Page } from '@playwright/test';

type Labels = {
	queriesTab: string;
	healthTab: string;
	search: string;
	exportCsv: string;
	refresh: string;
	analyzeNow: string;
};

// #1334 asks for both languages: the pt-BR labels are longer, so they are the
// ones most likely to overflow a fixed-height button.
const LABELS: Record<'en' | 'pt-BR', Labels> = {
	en: {
		queriesTab: 'Queries',
		healthTab: 'Iceberg health',
		search: 'Search',
		exportCsv: 'Export CSV',
		refresh: 'Refresh',
		analyzeNow: 'Analyze now'
	},
	'pt-BR': {
		queriesTab: 'Queries',
		healthTab: 'Saúde do Iceberg',
		search: 'Buscar',
		exportCsv: 'Exportar CSV',
		refresh: 'Atualizar',
		analyzeNow: 'Analisar agora'
	}
};

// A fixed-height button whose label no longer wraps must keep its content
// inside its box, stay inside the viewport and not be clipped by a hidden
// ancestor. #1334 is about the filter bars, so each action button is checked.
async function expectButtonFits(page: Page, button: Locator, label: string) {
	const viewport = page.viewportSize()!;
	const box = await button.boundingBox();
	expect(box, `"${label}" is not visible`).not.toBeNull();

	const spill = await button.evaluate((el) => ({
		width: el.scrollWidth - el.clientWidth,
		height: el.scrollHeight - el.clientHeight
	}));
	expect(spill.width, `"${label}" overflows its width`).toBeLessThanOrEqual(1);
	expect(spill.height, `"${label}" overflows its height`).toBeLessThanOrEqual(1);

	// A non-shrinking label can push a button past a clipping ancestor while
	// its own spill stays zero, so compare the bounds with the viewport and with
	// the nearest ancestor that clips horizontally.
	expect(box!.x, `"${label}" starts left of the viewport`).toBeGreaterThanOrEqual(-1);
	expect(box!.x + box!.width, `"${label}" ends right of the viewport`).toBeLessThanOrEqual(
		viewport.width + 1
	);
	const clippedBy = await button.evaluate((el) => {
		let node = el.parentElement;
		while (node) {
			const overflow = getComputedStyle(node).overflowX;
			if (overflow === 'hidden' || overflow === 'clip') {
				const outer = node.getBoundingClientRect();
				const self = el.getBoundingClientRect();
				if (self.right > outer.right + 1 || self.left < outer.left - 1) {
					return node.className || node.tagName;
				}
			}
			node = node.parentElement;
		}
		return '';
	});
	expect(clippedBy, `"${label}" is clipped by ${clippedBy}`).toBe('');
}

// The monitoring action buttons used to be squeezed into a filter grid cell,
// where their labels wrapped out of the fixed-height buttons.
test('@issue-1334 the monitoring filter buttons fit at a narrow viewport', async ({
	page,
	loginAs,
	expectNoA11yViolations
}) => {
	// Two locales, two widths and two tabs with an axe run each.
	test.setTimeout(120_000);
	// The default engine's connection is system-owned, so only an admin passes
	// the engine-level read check that lists monitoring engines; a member has
	// access through a catalog grant and sees no monitoring engine.
	await loginAs('admin');
	await page.goto('/monitoring');

	for (const [locale, labels] of Object.entries(LABELS) as ['en' | 'pt-BR', Labels][]) {
		// The app reads the locale from localStorage on load.
		await page.evaluate((value) => localStorage.setItem('PARAGLIDE_LOCALE', value), locale);
		if (locale !== 'en') await page.reload();

		const main = page.getByRole('main');
		const queriesTab = main.getByRole('tab', { name: labels.queriesTab });
		await queriesTab.waitFor({ timeout: 30_000 });

		for (const width of [900, 1280]) {
			await page.setViewportSize({ width, height: 900 });

			await queriesTab.click();
			// The header has its own "Search"; scope the filter bar to the page.
			const search = main.getByRole('button', { name: labels.search });
			await search.waitFor();
			await expectButtonFits(page, search, labels.search);
			const exportCsv = main.getByRole('button', { name: labels.exportCsv });
			await expect(exportCsv).toBeVisible();
			await expectButtonFits(page, exportCsv, labels.exportCsv);
			await expectNoA11yViolations(page);

			await main.getByRole('tab', { name: labels.healthTab }).click();
			const refresh = main.getByRole('button', { name: labels.refresh });
			await refresh.waitFor();
			await expectButtonFits(page, refresh, labels.refresh);
			await expect(exportCsv).toBeVisible();
			await expectButtonFits(page, exportCsv, labels.exportCsv);
			// The seed gives the admin a health-capable (Iceberg) catalog, so the
			// "Analyze now" action must be present and is checked unconditionally.
			const analyze = main.getByRole('button', { name: labels.analyzeNow });
			await analyze.waitFor();
			await expectButtonFits(page, analyze, labels.analyzeNow);
			await expectNoA11yViolations(page);
		}
	}
});
