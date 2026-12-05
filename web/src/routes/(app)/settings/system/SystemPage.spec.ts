import { fireEvent, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { setAppLocale } from '#lib/i18n/locale.svelte.js';
import type { components } from '#lib/api/schema.js';
import { http, server } from '../../../../test/server';
import { makeMe } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import SystemPage from './+page.svelte';

type SystemStatus = components['schemas']['SystemStatus'];

const status: SystemStatus = {
	baleia: {
		status: 'ok',
		latency_ms: 0,
		version: 'dev',
		commit: 'abc123',
		started_at: '2026-01-01T00:00:00Z'
	},
	database: { status: 'unknown', error_code: 'database_unavailable', latency_ms: 1 },
	temporal: { status: 'ok' },
	object_storage: { status: 'ok' },
	smtp: { status: 'ok', configured: true },
	schedules: {
		status: 'ok',
		items: [{ name: 'metadata-sync', status: 'missing', detail: 'schedule_missing' }]
	},
	engines: { status: 'ok', items: [{ name: 'trino', status: 'ok' }] },
	bindings: { status: 'ok', items: [{ name: 'active', status: 'ok', value: 2 }] },
	metadata: { status: 'ok', items: [{ name: 'catalogs', status: 'ok', value: 1 }] },
	reconcile: { status: 'ok', items: [] },
	audit_export: { status: 'ok', items: [{ name: 'configured', status: 'missing', value: 0 }] },
	plugin: {
		status: 'ok',
		items: [{ name: 'expected_version', status: 'ok', detail: '0.9.2' }]
	}
};

describe('system status page', () => {
	beforeEach(() => {
		localStorage.clear();
		window.history.replaceState(null, '', '/settings/system');
		server.use(http.get('/admin/system/status', ({ response }) => response(200).json(status)));
	});

	it('shows every component and the unknown error code', async () => {
		renderPage(SystemPage, { me: makeMe(), url: '/settings/system' });

		expect(await screen.findByText('Baleia')).toBeTruthy();
		expect(screen.getByText('Database')).toBeTruthy();
		expect(screen.getByText('Schedules')).toBeTruthy();
		expect(screen.getByText('Plugin')).toBeTruthy();
		expect(screen.getByText('database_unavailable')).toBeTruthy();
	});

	it('highlights a missing schedule', async () => {
		renderPage(SystemPage, { me: makeMe(), url: '/settings/system' });

		const row = await screen.findByText('metadata-sync');
		expect(row.closest('li')?.textContent).toContain('Missing');
	});

	// #1021: values read as labeled stats, and a healthy row stays quiet while a
	// problem is named.
	it('shows the core values as labeled stats', async () => {
		renderPage(SystemPage, { me: makeMe(), url: '/settings/system' });
		await screen.findByText('Baleia');

		expect(screen.getAllByText('Latency').length).toBeGreaterThan(0);
		expect(screen.getByText('Version')).toBeTruthy();
		expect(screen.getByText('abc123')).toBeTruthy();
		expect(screen.getByText('1 ms')).toBeTruthy();
		expect(screen.getByText('Configured')).toBeTruthy();
		expect(screen.getByText('yes')).toBeTruthy();
	});

	it('names a problem and leaves a healthy row to its dot', async () => {
		renderPage(SystemPage, { me: makeMe(), url: '/settings/system' });

		const healthy = (await screen.findByText('trino')).closest('li');
		expect(healthy?.querySelector('.sr-only')?.textContent).toBe('Healthy');

		const problem = screen.getByText('configured').closest('li');
		expect(problem?.querySelector('.sr-only')).toBeNull();
		expect(problem?.textContent).toContain('Missing');
	});

	// #1246: a status code is a word in the user's language, and a new one is shown as sent.
	it('names a problem in Portuguese', async () => {
		setAppLocale('pt-BR');
		try {
			renderPage(SystemPage, { me: makeMe(), url: '/settings/system' });

			const problem = (await screen.findByText('configured')).closest('li');
			expect(problem?.textContent).toContain('Ausente');
			expect(problem?.textContent).not.toContain('Missing');
		} finally {
			setAppLocale('en');
		}
	});

	it('offers a manual refresh', async () => {
		renderPage(SystemPage, { me: makeMe(), url: '/settings/system' });
		expect(await screen.findByRole('button', { name: 'Refresh' })).toBeTruthy();
	});

	it('leaves credits out of the system status', async () => {
		renderPage(SystemPage, { me: makeMe(), url: '/settings/system' });
		await screen.findByText('Baleia');
		expect(screen.queryByText('Credits')).toBeNull();
		expect(screen.queryByRole('link', { name: 'View credits' })).toBeNull();
	});

	// #695: "Checked" is refreshed to now on every load. A frozen reference
	// clock rendered it as "in N minutes" once the page had been open a while;
	// it must reset to "just now" instead.
	it('resets the checked stamp on refresh, never reading as future', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-01-01T12:00:00Z'));
		try {
			renderPage(SystemPage, { me: makeMe(), url: '/settings/system' });
			await vi.advanceTimersByTimeAsync(0);
			expect(screen.getByText('just now')).toBeTruthy();

			// 42 minutes later the page is refreshed.
			await vi.advanceTimersByTimeAsync(42 * 60_000);
			await fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
			await vi.advanceTimersByTimeAsync(0);
			expect(screen.getByText('just now')).toBeTruthy();
		} finally {
			vi.useRealTimers();
		}
	});
});
