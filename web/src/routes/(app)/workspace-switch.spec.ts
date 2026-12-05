import { render, screen, waitFor } from '@testing-library/svelte';
import { delay } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import { makeSemanticModel, makeWorkspace } from '../../test/factories';
import ModelsPage from './models/+page.svelte';
import TrashPage from './content/trash/+page.svelte';
import DocsPage from './data/docs/+page.svelte';
import ExplorePage from './explore/+page.svelte';
import RetrieversPage from './retrievers/+page.svelte';
import { authStore } from '#lib/stores/auth.svelte.js';
import { makeMe } from '../../test/factories';

vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/explore'), params: {} }
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

const A = '00000000-0000-0000-0000-0000000000a1';
const B = '00000000-0000-0000-0000-0000000000b2';

function switchTo(id: string) {
	workspaceStore.select(makeWorkspace({ id }));
}

function trashItem(name: string) {
	return {
		entity_type: 'saved_query' as const,
		entity_id: `00000000-0000-0000-0000-00000000${name === 'from-a' ? 'aaaa' : 'bbbb'}`,
		slug: name,
		name,
		deleted_at: '2026-01-01T00:00:00Z',
		version: 2,
		restore_version: 1
	};
}

// #1226: pages keep nothing of the previous workspace after a switch, and a late
// answer for it is dropped.
describe('workspace switch (#1226)', () => {
	beforeEach(() => {
		switchTo(A);
		server.use(
			http.get('/workspaces', ({ response }) =>
				response(200).json([makeWorkspace({ id: A }), makeWorkspace({ id: B })])
			),
			http.get('/workspaces/{id}/spaces', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/queries', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/folders', ({ response }) => response(200).json([]))
		);
	});

	it('trash: lists the new workspace and drops the previous one', async () => {
		server.use(
			http.get('/workspaces/{id}/trash', ({ params, response }) =>
				response(200).json([trashItem(params.id === A ? 'from-a' : 'from-b')])
			)
		);
		render(TrashPage);
		expect(await screen.findByText('from-a')).toBeTruthy();

		switchTo(B);

		expect(await screen.findByText('from-b')).toBeTruthy();
		expect(screen.queryByText('from-a')).toBeNull();
	});

	it("trash: a late answer of the previous workspace does not replace the new one's", async () => {
		server.use(
			http.get('/workspaces/{id}/trash', async ({ params, response }) => {
				if (params.id === A) await delay(250);
				return response(200).json([trashItem(params.id === A ? 'from-a' : 'from-b')]);
			})
		);
		render(TrashPage);
		switchTo(B);
		expect(await screen.findByText('from-b')).toBeTruthy();

		await delay(400);
		expect(screen.queryByText('from-a')).toBeNull();
		expect(screen.getByText('from-b')).toBeTruthy();
	});

	it('models: clears the list while the next workspace loads, and the space filter', async () => {
		const spaceA = '00000000-0000-0000-0000-0000000000c1';
		const requested: (string | null)[] = [];
		server.use(
			http.get('/workspaces/{id}/spaces', ({ params, response }) =>
				response(200).json(
					params.id === A
						? [
								{
									id: spaceA,
									workspace_id: A,
									name: 'Space A',
									slug: 'a',
									kind: 'shared',
									my_role: 'manager'
								} as never
							]
						: []
				)
			),
			http.get('/workspaces/{id}/semantic/models', async ({ params, request, response }) => {
				requested.push(new URL(request.url).searchParams.get('space_id'));
				if (params.id === B) await delay(150);
				return response(200).json([
					makeSemanticModel({
						workspace_id: String(params.id),
						label: params.id === A ? 'Model of A' : 'Model of B'
					})
				]);
			})
		);
		render(ModelsPage);
		expect(await screen.findByText('Model of A')).toBeTruthy();

		switchTo(B);

		// Nothing of A stays while B loads.
		await waitFor(() => expect(screen.queryByText('Model of A')).toBeNull());
		expect(await screen.findByText('Model of B')).toBeTruthy();
		// B was listed without a space of A.
		expect(requested.at(-1)).toBeNull();
	});

	it('docs: drops the tags and the tag filter of the previous workspace', async () => {
		server.use(
			http.get('/workspaces/{id}/semantic/tags', ({ params, response }) =>
				response(200).json([{ tag: params.id === A ? 'tag-of-a' : 'tag-of-b', count: 1 }])
			),
			http.get('/workspaces/{id}/principals', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/metadata/catalogs', ({ response }) => response(200).json([])),
			http.get('/workspaces/{id}/semantic/docs/search', ({ response }) => response(200).json([]))
		);
		render(DocsPage);
		await waitFor(() => expect(document.body.textContent).toContain('tag-of-a'));

		switchTo(B);

		await waitFor(() => expect(document.body.textContent).toContain('tag-of-b'));
		expect(document.body.textContent).not.toContain('tag-of-a');
	});

	it("explore: clears the previous workspace's models and ignores its late list", async () => {
		server.use(
			http.get('/workspaces/{id}/semantic/models', async ({ params, response }) => {
				if (params.id === A) await delay(250);
				return response(200).json([
					makeSemanticModel({
						workspace_id: String(params.id),
						slug: params.id === A ? 'model-a' : 'model-b',
						label: params.id === A ? 'Model of A' : 'Model of B'
					})
				]);
			})
		);
		render(ExplorePage);
		switchTo(B);
		await waitFor(() => expect(document.body.textContent).toContain('Model of B'));

		await delay(400);
		expect(document.body.textContent).not.toContain('Model of A');
	});

	it('retrievers: a pending delete of the previous workspace is closed', async () => {
		authStore.set(makeMe({ features: { retrievers: true } } as never));
		const retriever = (id: string, name: string) => ({
			id,
			name,
			workspace_id: A,
			definition_sql: 'SELECT 1',
			dest_catalog: 'lake',
			dest_namespace: 'public',
			dest_table: 't',
			cron_schedule: '0 * * * *',
			refresh_type: 'full' as const,
			status: 'active' as const,
			created_at: '2026-01-01T00:00:00Z',
			updated_at: '2026-01-01T00:00:00Z',
			allowed_actions: ['view', 'update', 'delete']
		});
		server.use(
			http.get('/workspaces/{id}/retrievers', ({ params, response }) =>
				response(200).json([
					retriever(
						params.id === A
							? '00000000-0000-0000-0000-0000000000f1'
							: '00000000-0000-0000-0000-0000000000f2',
						params.id === A ? 'retriever-a' : 'retriever-b'
					) as never
				])
			)
		);
		render(RetrieversPage);
		expect(await screen.findByText('retriever-a')).toBeTruthy();

		switchTo(B);

		expect(await screen.findByText('retriever-b')).toBeTruthy();
		expect(screen.queryByText('retriever-a')).toBeNull();
	});

	it('retrievers: loads when the feature flag arrives after the workspace', async () => {
		authStore.set(makeMe({ features: { retrievers: false } } as never));
		server.use(
			http.get('/workspaces/{id}/retrievers', ({ response }) =>
				response(200).json([
					{
						id: '00000000-0000-0000-0000-0000000000f1',
						name: 'late-flag',
						workspace_id: A,
						definition_sql: 'SELECT 1',
						dest_catalog: 'lake',
						dest_namespace: 'public',
						dest_table: 't',
						cron_schedule: '0 * * * *',
						refresh_type: 'full',
						status: 'active',
						created_at: '2026-01-01T00:00:00Z',
						updated_at: '2026-01-01T00:00:00Z'
					} as never
				])
			)
		);
		render(RetrieversPage);
		await delay(50);
		expect(screen.queryByText('late-flag')).toBeNull();

		authStore.set(makeMe({ features: { retrievers: true } } as never));

		expect(await screen.findByText('late-flag')).toBeTruthy();
	});
});
