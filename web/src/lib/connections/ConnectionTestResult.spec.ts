import { render, screen } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import { makeTestResult } from '../../test/factories';
import ConnectionTestResult from './ConnectionTestResult.svelte';

describe('ConnectionTestResult', () => {
	it('lists each check with its own state', () => {
		render(ConnectionTestResult, {
			props: {
				result: makeTestResult({
					success: false,
					checks: [
						{ name: 'ping', ok: true },
						{ name: 'direct_engine', ok: false, error_code: 'auth_failed' },
						{ name: 'bind:trino', ok: true, skipped: true, detail: 'no adapter yet' }
					]
				})
			}
		});
		expect(screen.getByText('Checks failed')).toBeTruthy();
		expect(screen.getByText('OK')).toBeTruthy();
		expect(screen.getByText('Failed')).toBeTruthy();
		expect(screen.getByText('Skipped')).toBeTruthy();
	});

	it('says what to fix for a failed check, and why a skipped one did not run', () => {
		render(ConnectionTestResult, {
			props: {
				result: makeTestResult({
					success: false,
					checks: [
						{ name: 'ping', ok: false, error_code: 'unreachable' },
						{ name: 'bind:trino', ok: true, skipped: true }
					]
				})
			}
		});
		expect(screen.getByText(/could not reach the host/)).toBeTruthy();
		expect(screen.getByText('Not run, so it neither passed nor failed.')).toBeTruthy();
	});

	it('explains the first failed check with the result code when the check has none', () => {
		render(ConnectionTestResult, {
			props: {
				result: makeTestResult({
					success: false,
					error_code: 'auth_failed',
					error_message: 'authentication failed',
					checks: [
						{ name: 'ping', ok: false },
						{ name: 'direct_engine', ok: false }
					]
				})
			}
		});
		// Only the first failure takes the result's code.
		expect(screen.getAllByText(/credentials were rejected/)).toHaveLength(1);
	});

	it('shows nothing to fix when everything passed', () => {
		render(ConnectionTestResult, { props: { result: makeTestResult() } });
		expect(screen.getByText('All checks passed')).toBeTruthy();
		expect(screen.queryByText(/Check the/)).toBeNull();
	});
});
