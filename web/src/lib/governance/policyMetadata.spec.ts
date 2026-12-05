import { beforeEach, describe, expect, it } from 'vitest';
import { clearMetadataCache } from '#lib/metadata/client.js';
import { http, server } from '../../test/server';
import { makeMetadataCatalog } from '../../test/factories';
import { findMetadataWorkspace, loadColumns, loadTableNames } from './policyMetadata';

const catalogId = '00000000-0000-0000-0000-0000000000c1';
const ws = (n: number) => `00000000-0000-0000-0000-${String(n).padStart(12, '0')}`;

describe('policy metadata', () => {
	beforeEach(() => clearMetadataCache());

	// #1262: the search for a granting workspace has no cut-off.
	it('finds the catalog in a workspace past the first batches', async () => {
		const asked: string[] = [];
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ params, response }) => {
				asked.push(String(params.id));
				return response(200).json(
					params.id === ws(12) ? [makeMetadataCatalog({ id: catalogId })] : []
				);
			})
		);
		const ids = Array.from({ length: 12 }, (_, i) => ws(i + 1));
		expect(await findMetadataWorkspace(catalogId, ids)).toBe(ws(12));
		expect(asked).toHaveLength(12);
	});

	it('says none when no workspace grants the catalog', async () => {
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) => response(200).json([]))
		);
		expect(await findMetadataWorkspace(catalogId, [ws(1), ws(2)])).toBeNull();
	});

	it('marks a table list cut at the suggestion limit as incomplete', async () => {
		let page = 0;
		server.use(
			http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/tables', ({ response }) => {
				page++;
				return response(200).json({
					freshness: { metadata_synced_at: '2026-01-01T00:00:00Z' },
					items: Array.from({ length: 500 }, (_, i) => ({
						id: ws(page * 1000 + i),
						name: `t${page}_${i}`,
						kind: 'table' as const
					})),
					next_cursor: `p${page}`
				});
			})
		);
		const result = await loadTableNames(ws(1), catalogId, 'big');
		expect(result.complete).toBe(false);
		expect(result.tables).toHaveLength(2000);
	});

	it('gives a column its engine type, else the source type', async () => {
		server.use(
			http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
				response(200).json({
					freshness: { metadata_synced_at: '2026-01-01T00:00:00Z' },
					id: ws(5),
					catalog_id: catalogId,
					namespace: ['s'],
					name: 't',
					kind: 'table',
					properties: {},
					columns: [
						{
							ordinal: 2,
							name: 'tags',
							native_type: 'list<string>',
							type_system: 'iceberg',
							display_type: 'array(varchar)'
						},
						{ ordinal: 1, name: 'id', native_type: 'long', type_system: 'iceberg' }
					]
				})
			)
		);
		expect(await loadColumns(ws(1), ws(5))).toEqual([
			{ name: 'id', type: 'long' },
			{ name: 'tags', type: 'array(varchar)' }
		]);
	});
});
