import { describe, expect, it } from 'vitest';
import {
	catalogIdentity,
	catalogOutputs,
	catalogOutputsValid,
	type ConnectionProvider
} from './providers';

function provider(category: ConnectionProvider['category'], keys: string[]): ConnectionProvider {
	return {
		kind: 'k',
		label: 'K',
		family: 'iceberg',
		category,
		roles: ['metadata'],
		status: { state: 'supported' },
		config_schema: keys.map((key) => ({ key, label: key, type: 'text', required: false }))
	} as ConnectionProvider;
}

describe('catalogIdentity (#648)', () => {
	const perUserCapable = provider('catalog_manager', ['url', 'user_identity']);

	it('is per-user when the manager supports it and the connection turns it on', () => {
		expect(catalogIdentity(perUserCapable, { user_identity: 'true' })).toBe('per_user');
	});

	it('is the connection account when the flag is off', () => {
		expect(catalogIdentity(perUserCapable, { user_identity: 'false' })).toBe('connection');
		expect(catalogIdentity(perUserCapable, {})).toBe('connection');
	});

	it('flags managers that cannot authorize users as the connection account', () => {
		expect(catalogIdentity(provider('metastore', ['url']), {})).toBe('connection');
		expect(catalogIdentity(provider('catalog_manager', ['url']), { user_identity: 'true' })).toBe(
			'connection'
		);
	});

	it('says nothing for non-managers or an unknown provider', () => {
		expect(catalogIdentity(provider('relational', ['user_identity']), {})).toBeNull();
		expect(catalogIdentity(provider('engine', []), {})).toBeNull();
		expect(catalogIdentity(undefined, {})).toBeNull();
	});
});

// #1170: the connector suffix is reserved before truncating, so a long base
// still yields distinct, valid engine identifiers.
describe('catalogOutputs', () => {
	it('keeps every output distinct for a full-length base', () => {
		const outputs = catalogOutputs('a'.repeat(62), ['glue', 'hive_metastore']);

		expect(outputs).toHaveLength(2);
		expect(outputs[0].trino_catalog_name).toMatch(/^[a-z][a-z0-9_]{0,61}$/);
		expect(outputs[1].trino_catalog_name).toMatch(/^[a-z][a-z0-9_]{0,61}$/);
		expect(outputs[0].trino_catalog_name).not.toBe(outputs[1].trino_catalog_name);
		expect(outputs[1].trino_catalog_name.endsWith('_hive_metastore')).toBe(true);
		expect(catalogOutputsValid(outputs)).toBe(true);
	});

	it('keeps short names as they were', () => {
		const outputs = catalogOutputs('sales', ['testdb']);

		expect(outputs).toEqual([{ name: 'sales', trino_catalog_name: 'sales' }]);
	});

	it('rejects an empty base and duplicate identifiers', () => {
		expect(catalogOutputsValid(catalogOutputs('', ['glue']))).toBe(false);
		expect(catalogOutputsValid(catalogOutputs('sales', ['glue', 'glue', 'glue']))).toBe(false);
		expect(catalogOutputsValid(catalogOutputs('sales', []))).toBe(false);
	});
});
