import { HttpResponse, http as mswHttp } from 'msw';
import { describe, expect, it } from 'vitest';
import { http, server } from '../../test/server';
import { makeTableDetail } from '../../test/factories';
import { ColumnTagsError, isValidTag, knownColumnTags, updateColumnTags } from './column-tags';

describe('isValidTag', () => {
	it.each(['pii', 'contact', 'pii_2026', 'a', 'x-y', 'a'.repeat(32)])('accepts %s', (tag) => {
		expect(isValidTag(tag)).toBe(true);
	});

	it.each(['', 'PII', '1pii', 'pii!', 'pi i', 'a'.repeat(33), '-pii', '_pii'])(
		'rejects %s',
		(tag) => {
			expect(isValidTag(tag)).toBe(false);
		}
	);
});

describe('knownColumnTags', () => {
	it('collects every column tag, sorted and deduplicated', () => {
		const columns = makeTableDetail().columns;
		columns[0].tags = ['pii', 'contact'];
		columns[1].tags = ['contact', 'email'];
		expect(knownColumnTags(columns)).toEqual(['contact', 'email', 'pii']);
	});

	it('returns none when no column has tags', () => {
		expect(knownColumnTags(makeTableDetail().columns)).toEqual([]);
	});
});

describe('updateColumnTags', () => {
	it('sends the desired tags and based_on to the column-tags endpoint', async () => {
		let path = '';
		let body: unknown = null;
		server.use(
			http.put(
				'/catalogs/{id}/tables/{schema}/{table}/column-tags',
				async ({ request, response }) => {
					path = new URL(request.url).pathname;
					body = await request.json();
					return response(200).json({ columns: [{ name: 'email', tags: ['contact', 'pii'] }] });
				}
			)
		);

		const result = await updateColumnTags('cat-1', 'sales', 'customers', [
			{ name: 'email', tags: ['pii', 'contact'], based_on: ['pii'] }
		]);

		expect(result).toEqual([{ name: 'email', tags: ['contact', 'pii'] }]);
		expect(path).toBe('/api/v1/catalogs/cat-1/tables/sales/customers/column-tags');
		expect(body).toEqual({
			columns: [{ name: 'email', tags: ['pii', 'contact'], based_on: ['pii'] }]
		});
	});

	it('throws a ColumnTagsError that carries the error body and status', async () => {
		server.use(
			http.put('/catalogs/{id}/tables/{schema}/{table}/column-tags', ({ response }) =>
				response(409).json({ code: 'concurrent_change', message: 'changed' })
			)
		);

		const error = await updateColumnTags('cat-1', 'sales', 'customers', [
			{ name: 'email', tags: ['pii'], based_on: [] }
		]).catch((e) => e);

		expect(error).toBeInstanceOf(ColumnTagsError);
		expect(error.status).toBe(409);
		expect(error.code).toBe('concurrent_change');
	});

	it('falls back to a code when the error response has no body', async () => {
		server.use(
			mswHttp.put(
				'/api/v1/catalogs/:id/tables/:schema/:table/column-tags',
				() => new HttpResponse(null, { status: 502 })
			)
		);

		const error = await updateColumnTags('cat-1', 'sales', 'customers', [
			{ name: 'email', tags: ['pii'], based_on: [] }
		]).catch((e) => e);

		expect(error).toBeInstanceOf(ColumnTagsError);
		expect(error.status).toBe(502);
		expect(error.code).toBe('service_unavailable');
	});
});
