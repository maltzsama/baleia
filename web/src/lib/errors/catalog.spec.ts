import { describe, expect, it } from 'vitest';
import { describeError, errorCatalog } from './catalog';

const apiCodes = [
	'unauthorized',
	'forbidden',
	'not_found',
	'conflict',
	'validation_error',
	'bad_request',
	'invalid_definition',
	'rate_limited',
	'service_unavailable',
	'provider_unsupported',
	'connection_denied_network',
	'target_required',
	'engine_required',
	'target_unavailable',
	'name_conflict',
	'slug_conflict_other_space',
	'property_not_overridable',
	'invalid_time_range',
	'not_supported',
	'snapshot_expired',
	'version_conflict',
	// Refusals of a per-user engine, for API answers and statements alike.
	'user_sign_in_required',
	'user_token_expired',
	'user_token_client_mismatch',
	'user_token_unsupported',
	'already_exists',
	'worker_lost'
];

describe('error catalog', () => {
	it('has a plain-language entry for every API error code', () => {
		for (const code of apiCodes) {
			expect(errorCatalog[code], code).toBeDefined();
			expect(errorCatalog[code].title.length, code).toBeGreaterThan(0);
			expect(errorCatalog[code].explanation.length, code).toBeGreaterThan(0);
		}
	});

	// The codes internal/queryengine stores on a failed statement (#393).
	it('describes every engine statement code as a statement error', () => {
		for (const code of [
			'syntax',
			'not_found',
			'permission_denied',
			'read_only_unsupported',
			'timeout',
			'cancelled',
			'resource_exhausted',
			'engine_unavailable',
			'conflict',
			'storage_error',
			'not_supported',
			'interrupted',
			'internal'
		]) {
			expect(errorCatalog[`statement.${code}`], code).toBeDefined();
			expect(describeError({ code }, 'statement').code, code).toBe(code);
		}
		// The per-user refusals read the same on a statement, so they have no scoped entry.
		for (const code of apiCodes.filter((c) => c.startsWith('user_'))) {
			expect(describeError({ code }, 'statement').title, code).toBe(errorCatalog[code].title);
		}
		// Nor do the codes that only an engine reports.
		for (const code of ['already_exists', 'worker_lost']) {
			expect(describeError({ code }, 'statement').title, code).toBe(errorCatalog[code].title);
		}
		// A statement's not_found is a missing name, not a deleted resource.
		expect(describeError({ code: 'not_found' }, 'statement').title).toBe('Name not found');
		expect(describeError({ code: 'not_found' }).title).toBe('Not found');
	});

	it('falls back for unknown codes without throwing', () => {
		const described = describeError({ code: 'mystery', request_id: 'req-1' });
		expect(described.code).toBe('mystery');
		expect(described.title).toBe('Unexpected error');
		expect(described.requestId).toBe('req-1');
	});

	it('does not send the reader to an engine message they did not get', () => {
		expect(describeError({ code: 'internal' }, 'statement').remediation).toBeUndefined();
		expect(
			describeError({ code: 'internal', message: 'boom' }, 'statement').remediation
		).toBeDefined();
		expect(describeError({ code: 'editor_rejected' }, 'statement').title).toBe(
			'Statement rejected'
		);
	});
});
