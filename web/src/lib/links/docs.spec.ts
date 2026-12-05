import { describe, expect, it } from 'vitest';
import { providerDocs } from './docs';

describe('providerDocs', () => {
	it('links the page the registry names', () => {
		expect(providerDocs({ docs_path: 'connections/postgresql' })).toEqual({
			href: 'https://baleia.galileostd.io/docs/connections/postgresql',
			fallback: false
		});
	});

	it('does not double the slashes of a path', () => {
		expect(providerDocs({ docs_path: '/connections/mysql/' }).href).toBe(
			'https://baleia.galileostd.io/docs/connections/mysql'
		);
	});

	it('falls back to the list of providers when there is no page', () => {
		for (const docs_path of [undefined, '', '/']) {
			expect(providerDocs({ docs_path })).toEqual({
				href: 'https://baleia.galileostd.io/docs/connections',
				fallback: true
			});
		}
	});
});
