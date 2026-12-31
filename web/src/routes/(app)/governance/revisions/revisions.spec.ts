import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { describe, expect, it, vi } from 'vitest';
import { authStore } from '#lib/stores/auth.svelte.js';
import { http, server } from '../../../../test/server';
import {
	makeDataPolicyChanges,
	makeDataPolicyPublished,
	makeDataPolicyRevision,
	makeDataPolicyRevisionDetail,
	makeDataPolicyStatus,
	makeMe
} from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import RevisionsPage from './+page.svelte';

vi.mock('#lib/ui/patterns/CodeBlock.svelte', async () => ({
	default: (await import('../../../../test/CodeBlockStub.svelte')).default
}));

const admin = () => makeMe({ global_actions: ['manage_data_policies'] });
const ada = '00000000-0000-0000-0000-000000000003';
const older = makeDataPolicyRevision({
	id: '00000000-0000-0000-0000-0000000000f0',
	number: 1,
	published: false,
	created_by: ada
});
const current = makeDataPolicyRevision({ number: 2, reason: 'reissue' });

function mock() {
	server.use(
		http.get('/data-policies/status', ({ response }) =>
			response(200).json(
				makeDataPolicyStatus({
					published: current,
					engines: [
						{
							engine_id: '00000000-0000-0000-0000-0000000000a1',
							engine_name: 'trino',
							data_policies: true,
							health: 'unhealthy',
							reason: 'lease_expired',
							active_revision: older.id,
							reported_at: '2026-01-01T00:00:00Z'
						}
					]
				})
			)
		),
		http.get('/data-policies/revisions', ({ response }) => response(200).json([current, older])),
		http.post('/audit/resolve', ({ response }) =>
			response(200).json({
				users: { [ada]: { name: 'Ada Lovelace' } },
				workspaces: {},
				connections: {},
				catalogs: {}
			})
		),
		http.get('/users', ({ response }) =>
			response(200).json({
				data: [],
				pagination: { page: 1, per_page: 100, total: 0, total_pages: 1 }
			})
		),
		http.get('/teams', ({ response }) => response(200).json([])),
		http.get('/service-accounts', ({ response }) => response(200).json([])),
		http.get('/data-policies/revisions/{id}/rollback-preview', ({ response }) =>
			response(200).json(
				makeDataPolicyChanges([
					{
						change: 'removed',
						before: makeDataPolicyPublished({ name: 'gone-by-rollback' }),
						fields: []
					}
				])
			)
		)
	);
}

// #1146: revisions, rollback and each engine's active revision (ADR 0028).
describe('governance revisions', () => {
	it('is for global admins only (FD9)', async () => {
		renderPage(RevisionsPage, { me: makeMe({ global_actions: ['create_connection'] }) });
		expect(await screen.findByText('Revisions are for global admins')).toBeTruthy();
	});

	// /auth/me can arrive after the page mounts: it loads then, not never.
	it('loads once the admin is known', async () => {
		mock();
		renderPage(RevisionsPage, { me: null });
		expect(screen.getByRole('status', { name: 'Loading data policies' })).toBeTruthy();
		authStore.set(admin());
		expect(await screen.findByText('Re-issue (fresh lease)')).toBeTruthy();
	});

	it('shows each engine health and active revision', async () => {
		mock();
		renderPage(RevisionsPage, { me: admin() });
		const engines = within(
			await screen.findByRole('region', { name: 'Active revision per engine' })
		);
		expect(engines.getByText('Unhealthy')).toBeTruthy();
		expect(engines.getByText("The active revision's lease passed: users are denied.")).toBeTruthy();
		expect(engines.getByText('not the published one yet')).toBeTruthy();
		expect(screen.getByText('Re-issue (fresh lease)')).toBeTruthy();
		expect(screen.getByText('rego-digest')).toBeTruthy();
	});

	// FD4: a rollback is confirmed and names what changes.
	it('confirms a rollback and lists a refusal', async () => {
		mock();
		const rolled = vi.fn();
		server.use(
			http.post('/data-policies/revisions/{id}/rollback', ({ params }) => {
				rolled(params.id);
				return HttpResponse.json(
					{
						code: 'data_policy_invalid',
						message: 'refused',
						problems: [{ code: 'catalog_name_conflict', detail: 'governed' }]
					},
					{ status: 422 }
				);
			})
		);
		renderPage(RevisionsPage, { me: admin() });
		await fireEvent.click(await screen.findByRole('button', { name: 'Roll back to revision #1' }));
		const dialog = await screen.findByRole('dialog', { name: 'Roll back to revision #1' });
		expect(within(dialog).getByText(/Subjects are taken as they are today/)).toBeTruthy();
		await within(dialog).findByText(/gone-by-rollback/);
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Roll back' }));

		await waitFor(() => expect(rolled).toHaveBeenCalledWith(older.id));
		const refused = await screen.findByRole('region', { name: 'The rollback was refused' });
		expect(within(refused).getByText(/engine catalog name governed/)).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Roll back to revision #2' })).toBeNull();
	});

	// #1263: who made a revision, what it holds, and what it changes.
	it('shows each revision author by name, Baleia for automatic ones', async () => {
		mock();
		renderPage(RevisionsPage, { me: admin() });
		expect(await screen.findByText('Ada Lovelace')).toBeTruthy();
		expect(screen.getByText('Baleia (automatic)')).toBeTruthy();
	});

	it('falls back to the directory when names cannot be resolved', async () => {
		mock();
		server.use(
			http.post('/audit/resolve', () =>
				HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
			),
			http.get('/users', ({ response }) =>
				response(200).json({
					data: [
						{
							id: ada,
							name: 'Ada Lovelace',
							email: 'ada@example.com',
							role: 'member',
							auth_provider: 'local',
							kind: 'human',
							status: 'active',
							created_at: '2026-01-01T00:00:00Z'
						}
					],
					pagination: { page: 1, per_page: 100, total: 1, total_pages: 1 }
				})
			)
		);
		renderPage(RevisionsPage, { me: admin() });
		expect(await screen.findByText('Ada Lovelace')).toBeTruthy();
	});

	it('says an author is unavailable when the name cannot be resolved', async () => {
		mock();
		server.use(
			http.post('/audit/resolve', ({ response }) =>
				response(200).json({ users: {}, workspaces: {}, connections: {}, catalogs: {} })
			)
		);
		renderPage(RevisionsPage, { me: admin() });
		expect(await screen.findByText('Unavailable')).toBeTruthy();
	});

	it('opens a revision, lists its policies and compares it with another', async () => {
		mock();
		const compared = vi.fn();
		server.use(
			http.get('/data-policies/revisions/{id}', ({ response }) =>
				response(200).json(
					makeDataPolicyRevisionDetail({
						revision: current
					})
				)
			),
			http.get('/data-policies/revisions/{id}/changes', ({ params, request, response }) => {
				compared(params.id, new URL(request.url).searchParams.get('against'));
				return response(200).json(
					makeDataPolicyChanges([
						{
							change: 'changed',
							before: makeDataPolicyPublished({ expression: 'false' }),
							after: makeDataPolicyPublished({ expression: 'true' }),
							fields: ['expression']
						}
					])
				);
			})
		);
		renderPage(RevisionsPage, { me: admin() });
		await fireEvent.click(await screen.findByRole('button', { name: 'View revision #2' }));
		const drawer = within(await screen.findByRole('dialog', { name: 'Revision #2' }));
		expect(await drawer.findByText(/Row filter eu-only on sales\.customers/)).toBeTruthy();
		expect(drawer.getByText('Everyone')).toBeTruthy();
		// The published revision is not offered against itself.
		const select = drawer.getByLabelText('Compare with') as HTMLSelectElement;
		expect(Array.from(select.options).map((o) => o.textContent)).not.toContain(
			'The published revision'
		);

		await fireEvent.change(select, { target: { value: older.id } });
		await waitFor(() => expect(compared).toHaveBeenCalledWith(current.id, older.id));
		expect(await drawer.findByText(/1 changed/)).toBeTruthy();
		expect(drawer.getByRole('region', { name: 'Expression: Before' }).textContent).toBe('false');
		expect(drawer.getByRole('region', { name: 'Expression: After' }).textContent).toBe('true');
	});

	it('compares an older revision with the published one by default', async () => {
		mock();
		const compared = vi.fn();
		server.use(
			http.get('/data-policies/revisions/{id}', ({ response }) =>
				response(200).json(makeDataPolicyRevisionDetail({ revision: older, catalogs: [] }))
			),
			http.get('/data-policies/revisions/{id}/changes', ({ params, request, response }) => {
				compared(params.id, new URL(request.url).searchParams.get('against'));
				return response(200).json(makeDataPolicyChanges([]));
			})
		);
		renderPage(RevisionsPage, { me: admin() });
		await fireEvent.click(await screen.findByRole('button', { name: 'View revision #1' }));
		const drawer = within(await screen.findByRole('dialog', { name: 'Revision #1' }));
		expect(await drawer.findByText('No policies.')).toBeTruthy();
		await fireEvent.change(drawer.getByLabelText('Compare with'), {
			target: { value: 'published' }
		});
		await waitFor(() => expect(compared).toHaveBeenCalledWith(older.id, null));
		expect(await drawer.findByText('No policy changes.')).toBeTruthy();
	});

	it('says when a revision cannot be read, and retries', async () => {
		mock();
		let fail = true;
		server.use(
			http.get('/data-policies/revisions/{id}', ({ response }) =>
				fail
					? HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
					: response(200).json(makeDataPolicyRevisionDetail({ revision: older }))
			)
		);
		renderPage(RevisionsPage, { me: admin() });
		await fireEvent.click(await screen.findByRole('button', { name: 'View revision #1' }));
		const drawer = within(await screen.findByRole('dialog', { name: 'Revision #1' }));
		expect(await drawer.findByText('Could not load the revision')).toBeTruthy();
		fail = false;
		await fireEvent.click(drawer.getByRole('button', { name: 'Try again' }));
		expect(await drawer.findByText(/Row filter eu-only on sales\.customers/)).toBeTruthy();
	});

	it('warns in the rollback review about a catalog that shares a warehouse', async () => {
		mock();
		server.use(
			http.get('/data-policies/revisions/{id}/rollback-preview', ({ response }) =>
				response(200).json(
					makeDataPolicyChanges([], {
						shared_warehouses: [{ catalog: 'governed', other: 'copy' }]
					})
				)
			)
		);
		renderPage(RevisionsPage, { me: admin() });
		await fireEvent.click(await screen.findByRole('button', { name: 'Roll back to revision #1' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Roll back to revision #1' }));
		expect(await dialog.findByText(/copy reads the same data without the policies/)).toBeTruthy();
	});

	it('names the previewed changes in the rollback, and reads them again when they changed', async () => {
		mock();
		const rolled = vi.fn();
		let previews = 0;
		server.use(
			http.get('/data-policies/revisions/{id}/rollback-preview', () => {
				previews++;
				return HttpResponse.json({
					...makeDataPolicyChanges([
						{
							change: 'removed',
							before: makeDataPolicyPublished({ name: 'gone-by-rollback' }),
							fields: []
						}
					]),
					review: `preview-${previews}`
				});
			}),
			http.post('/data-policies/revisions/{id}/rollback', async ({ request }) => {
				const body = await request.json();
				rolled(body);
				return body?.review === 'preview-1'
					? HttpResponse.json({ code: 'concurrent_change', message: 'changed' }, { status: 409 })
					: HttpResponse.json(makeDataPolicyRevision({ number: 3 }), { status: 201 });
			})
		);
		renderPage(RevisionsPage, { me: admin() });
		await fireEvent.click(await screen.findByRole('button', { name: 'Roll back to revision #1' }));
		const dialog = within(await screen.findByRole('dialog', { name: 'Roll back to revision #1' }));
		await dialog.findByText(/gone-by-rollback/);
		expect(dialog.queryByText(/on the same warehouse/)).toBeNull();
		const button = dialog.getByRole('button', { name: 'Roll back' }) as HTMLButtonElement;
		await waitFor(() => expect(button.disabled).toBe(false));
		await fireEvent.click(button);

		await waitFor(() => expect(rolled).toHaveBeenCalledWith({ review: 'preview-1' }));
		expect(await dialog.findByText(/were not the ones you reviewed/)).toBeTruthy();
		await waitFor(() => expect(previews).toBe(2));
		await dialog.findByText(/gone-by-rollback/);
		await waitFor(() =>
			expect(
				(dialog.getByRole('button', { name: 'Roll back' }) as HTMLButtonElement).disabled
			).toBe(false)
		);
		await fireEvent.click(dialog.getByRole('button', { name: 'Roll back' }));
		await waitFor(() => expect(rolled).toHaveBeenLastCalledWith({ review: 'preview-2' }));
	});
});
