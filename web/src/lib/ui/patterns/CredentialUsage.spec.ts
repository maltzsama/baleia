import { act, render, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import CredentialUsage from './CredentialUsage.svelte';
import CredentialReplaceGuide from './CredentialReplaceGuide.svelte';
import { EXPIRES_SOON_DAYS, expiryState, usageState, usedRecently } from './credentialState';

const DAY = 24 * 3600 * 1000;
const NOW = Date.parse('2026-06-01T12:00:00Z');
const at = (ms: number) => new Date(NOW + ms).toISOString();

describe('credentialState (#1275)', () => {
	it.each([
		[null, 'never'],
		[undefined, 'never'],
		[at(-1000), 'expired'],
		[at(0), 'expired'],
		[at(EXPIRES_SOON_DAYS * DAY), 'soon'],
		[at(EXPIRES_SOON_DAYS * DAY + 1000), 'ok'],
		[at(90 * DAY), 'ok']
	] as const)('expires at %s is %s', (expiresAt, state) => {
		expect(expiryState(expiresAt, NOW)).toBe(state);
	});

	it('tells never used from unknown', () => {
		expect(usageState({ last_used_at: at(-DAY), usage_tracked: true })).toBe('used');
		expect(usageState({ last_used_at: null, usage_tracked: true })).toBe('never');
		expect(usageState({ usage_tracked: false })).toBe('unknown');
		// A recorded use settles it, whatever the flag says.
		expect(usageState({ last_used_at: at(-DAY), usage_tracked: false })).toBe('used');
	});

	it('knows a recent use', () => {
		expect(usedRecently(at(-DAY), 7, NOW)).toBe(true);
		expect(usedRecently(at(-8 * DAY), 7, NOW)).toBe(false);
		expect(usedRecently(null, 7, NOW)).toBe(false);
	});
});

describe('CredentialUsage (#1275)', () => {
	const base = { created_at: '2026-01-01T00:00:00Z', usage_tracked: true };

	it('says never used, never expires, and when it was created', () => {
		render(CredentialUsage, { credential: base });
		expect(screen.getByText('Never used')).toBeTruthy();
		expect(screen.getByText('Never expires')).toBeTruthy();
		expect(screen.getByText(/Created/)).toBeTruthy();
	});

	it('says the last use is unknown, not never', () => {
		render(CredentialUsage, { credential: { ...base, usage_tracked: false } });
		expect(screen.getByText('Last use unknown')).toBeTruthy();
		expect(screen.queryByText('Never used')).toBeNull();
		expect(screen.getByText('Last use unknown').getAttribute('title')).toMatch(/may or may not/);
	});

	it('shows the last use with the approximation spelled out', () => {
		render(CredentialUsage, {
			credential: { ...base, last_used_at: new Date(Date.now() - 3 * 60_000).toISOString() }
		});
		const used = screen.getByText(/Last used/);
		expect(used.textContent).toMatch(/Last used/);
		expect(used.getAttribute('title')).toMatch(/at most every 5 minutes/);
		expect(screen.queryByText('Never used')).toBeNull();
	});

	it('flags an expired credential and one that expires soon', () => {
		const { unmount } = render(CredentialUsage, {
			credential: { ...base, expires_at: new Date(Date.now() - DAY).toISOString() }
		});
		expect(screen.getByText('Expired')).toBeTruthy();
		expect(screen.queryByText('Expires soon')).toBeNull();
		unmount();

		render(CredentialUsage, {
			credential: { ...base, expires_at: new Date(Date.now() + 3 * DAY).toISOString() }
		});
		expect(screen.getByText('Expires soon')).toBeTruthy();
		expect(screen.queryByText('Expired')).toBeNull();
	});

	it('does not flag a credential that ends later', () => {
		render(CredentialUsage, {
			credential: { ...base, expires_at: new Date(Date.now() + 200 * DAY).toISOString() }
		});
		expect(screen.queryByText('Expired')).toBeNull();
		expect(screen.queryByText('Expires soon')).toBeNull();
		expect(screen.getByText(/Expires/)).toBeTruthy();
	});
});

describe('CredentialUsage clock (#1275)', () => {
	afterEach(() => vi.useRealTimers());

	it('turns from expiring soon to expired while the page stays open', async () => {
		vi.useFakeTimers();
		render(CredentialUsage, {
			credential: {
				created_at: '2026-01-01T00:00:00Z',
				usage_tracked: true,
				expires_at: new Date(Date.now() + 60_000).toISOString()
			}
		});
		expect(screen.getByText('Expires soon')).toBeTruthy();

		await act(() => vi.advanceTimersByTime(120_000));

		expect(screen.getByText('Expired')).toBeTruthy();
		expect(screen.queryByText('Expires soon')).toBeNull();
	});
});

describe('CredentialReplaceGuide (#1275)', () => {
	it('lists the safe order: create, update clients, check use, revoke', () => {
		render(CredentialReplaceGuide);
		expect(screen.getByRole('heading', { name: 'Replacing a credential safely' })).toBeTruthy();
		const steps = screen.getAllByRole('listitem').map((li) => li.textContent);
		expect(steps).toEqual([
			'Create a new one.',
			'Update every client to use it.',
			'Make a request with the new one and check that it shows a use.',
			'Check that the old one shows no recent use.',
			'Revoke the old one.'
		]);
	});
});
