import { fireEvent, screen, within } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../../test/server';
import {
	makeCatalog,
	makeDataPolicy,
	makeDataPolicyPreview,
	makeMe
} from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import SubjectsPage from './+page.svelte';

vi.mock('#lib/ui/patterns/CodeBlock.svelte', async () => ({
	default: (await import('../../../../test/CodeBlockStub.svelte')).default
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/governance/subjects'), params: {} }
}));

const ana = '00000000-0000-0000-0000-0000000000a0';
const bo = '00000000-0000-0000-0000-0000000000b0';

const person = (id: string, name: string) => ({
	id,
	name,
	email: `${name.toLowerCase()}@example.com`,
	role: 'member' as const,
	auth_provider: 'local' as const,
	kind: 'human' as const,
	status: 'active' as const,
	created_at: '2026-01-01T00:00:00Z'
});

type PreviewBody = { subject: Record<string, unknown>; assumed_groups?: string[] };

const customers = {
	schema: 'sales',
	table: 'customers',
	rows: 'filtered' as const,
	filter: "((region = 'EU'))",
	row_policies: ['team-eu'],
	masks: [
		{
			column: 'email',
			expression: "'***'",
			policy: 'email-mask',
			shadowed: ['old-mask'],
			conflict: false
		}
	]
};
const orders = {
	schema: 'sales',
	table: 'orders',
	rows: 'none' as const,
	filter: 'false',
	row_policies: [],
	masks: []
};

/** The calls the preview endpoint received. */
function mock(answer: (body: PreviewBody) => ReturnType<typeof makeDataPolicyPreview>) {
	const calls: PreviewBody[] = [];
	server.use(
		http.get('/catalogs', ({ response }) =>
			response(200).json([
				{
					...makeCatalog({ name: 'governed', allowed_actions: ['manage_data_policies'] }),
					origin: 'source',
					bindings: [],
					needs_attention: false,
					table_health: false,
					read_only: false
				}
			])
		),
		http.get('/catalogs/{id}/data-policies', ({ response }) =>
			response(200).json({
				enabled: true,
				names: ['governed'],
				draft: false,
				shared_warehouses: [],
				policies: [makeDataPolicy({ id: 'f1', name: 'team-eu' })]
			})
		),
		http.post('/catalogs/{id}/data-policies/preview', async ({ request, response }) => {
			const body = (await request.json()) as PreviewBody;
			calls.push(body);
			return response(200).json(answer(body));
		}),
		http.get('/users', ({ response }) =>
			response(200).json({
				data: [person(ana, 'Ana'), person(bo, 'Bo')],
				pagination: { page: 1, per_page: 100, total: 2, total_pages: 1 }
			})
		),
		http.get('/teams', ({ response }) => response(200).json([])),
		http.get('/service-accounts', ({ response }) => response(200).json([])),
		http.get('/engines', ({ response }) => response(200).json([]))
	);
	return calls;
}

async function choose(name: string) {
	await fireEvent.change(await screen.findByRole('combobox', { name: 'Subject' }), {
		target: { value: name }
	});
	await fireEvent.click(screen.getByRole('button', { name: 'Show' }));
}

// #1264: what the policies do for one subject, draft beside published (ADR 0031).
describe('governance by subject', () => {
	it('shows the draft and what is published apart, with filters, masks and default-deny', async () => {
		const calls = mock(() =>
			makeDataPolicyPreview({
				draft: { tables: [customers, orders], excluded: [] },
				published: { tables: [customers], excluded: [] },
				published_revision_id: '00000000-0000-0000-0000-0000000000f1'
			})
		);
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(ana);

		expect(await screen.findByText('For User Ana')).toBeTruthy();
		const draft = within(await screen.findByRole('region', { name: 'Draft of governed' }));
		expect(draft.getByText("((region = 'EU'))")).toBeTruthy();
		expect(draft.getByText("'***'")).toBeTruthy();
		expect(draft.getByText('Also matches, lower priority: old-mask')).toBeTruthy();
		const noRows = draft.getByText('sales.orders').closest('tr')!;
		expect(within(noRows).getByText('No rows')).toBeTruthy();
		// What is in force does not have orders yet: the two sides differ.
		const published = within(screen.getByRole('region', { name: 'Published for governed' }));
		expect(published.queryByText('sales.orders')).toBeNull();
		expect(published.getByText('sales.customers')).toBeTruthy();
		expect(screen.getByText('Differs from published')).toBeTruthy();
		expect(calls[0].subject).toEqual({ user: ana });
		expect(calls[0].assumed_groups).toEqual([]);
	});

	it('says nothing is published and what the draft leaves out', async () => {
		mock(() =>
			makeDataPolicyPreview({
				draft: { tables: [orders], excluded: ['broken'] },
				published: null
			})
		);
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(ana);

		expect(await screen.findByText('Nothing is published for this catalog yet.')).toBeTruthy();
		expect(
			screen.getByText('Left out of the draft because they are not valid: broken')
		).toBeTruthy();
		expect(screen.queryByText('Same as published')).toBeNull();
	});

	it('says when the draft is what is published', async () => {
		mock(() =>
			makeDataPolicyPreview({
				draft: { tables: [customers], excluded: [] },
				published: { tables: [customers], excluded: [] }
			})
		);
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(ana);
		expect(await screen.findByText('Same as published')).toBeTruthy();
	});

	it('offers the groups the policies name and previews again with the ones assumed', async () => {
		const calls = mock((body) =>
			makeDataPolicyPreview({
				referenced_groups: ['analysts', 'auditors'],
				identity: {
					teams: [],
					assumed_groups: body.assumed_groups ?? [],
					missing: ['groups']
				},
				draft: {
					tables: body.assumed_groups?.includes('analysts') ? [customers] : [orders],
					excluded: []
				}
			})
		);
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(ana);
		const draft = () => within(screen.getByRole('region', { name: 'Draft of governed' }));
		expect(await screen.findByText('sales.orders')).toBeTruthy();

		await fireEvent.click(screen.getByRole('checkbox', { name: 'analysts' }));
		expect(await screen.findByText('sales.customers')).toBeTruthy();
		expect(draft().queryByText('sales.orders')).toBeNull();
		expect(calls.map((c) => c.assumed_groups)).toEqual([[], ['analysts']]);
	});

	it('does not offer groups for a group subject, which already is one', async () => {
		mock(() => makeDataPolicyPreview({ referenced_groups: ['analysts'] }));
		renderPage(SubjectsPage, { me: makeMe() });
		await fireEvent.change(await screen.findByRole('combobox', { name: 'Subject kind' }), {
			target: { value: 'group' }
		});
		await fireEvent.input(screen.getByLabelText('Group name'), { target: { value: 'analysts' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Show' }));
		await screen.findByText(/Groups come from each user/);
		expect(screen.queryByRole('checkbox', { name: 'analysts' })).toBeNull();
	});

	it('shows a failed preview with a retry instead of an empty result', async () => {
		let fail = true;
		mock(() => makeDataPolicyPreview({ draft: { tables: [customers], excluded: [] } }));
		server.use(
			http.post('/catalogs/{id}/data-policies/preview', ({ response }) =>
				fail
					? response(404).json({ code: 'not_found', message: 'boom' })
					: response(200).json(
							makeDataPolicyPreview({ draft: { tables: [customers], excluded: [] } })
						)
			)
		);
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(ana);
		expect(await screen.findByText('Could not preview the policies')).toBeTruthy();
		expect(screen.queryByRole('region', { name: 'Draft of governed' })).toBeNull();
		expect(screen.queryByRole('region', { name: 'Published for governed' })).toBeNull();
		fail = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(await screen.findByText('sales.customers')).toBeTruthy();
	});

	it('says no policy applies when nothing is filtered or masked on either side', async () => {
		mock(() => makeDataPolicyPreview());
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(bo);
		expect(await screen.findByText('No policy applies')).toBeTruthy();
	});

	it('keeps the group choices while it refreshes and after a refresh fails', async () => {
		let fail = false;
		mock(() =>
			makeDataPolicyPreview({
				referenced_groups: ['analysts'],
				draft: { tables: [customers], excluded: [] }
			})
		);
		server.use(
			http.post('/catalogs/{id}/data-policies/preview', ({ response }) =>
				fail
					? response(404).json({ code: 'not_found', message: 'boom' })
					: response(200).json(
							makeDataPolicyPreview({
								referenced_groups: ['analysts'],
								draft: { tables: [customers], excluded: [] }
							})
						)
			)
		);
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(ana);
		const group = await screen.findByRole('checkbox', { name: 'analysts' });
		fail = true;
		await fireEvent.click(group);
		expect(await screen.findByText('Could not preview the policies')).toBeTruthy();
		// The assumption can still be taken back.
		const again = screen.getByRole('checkbox', { name: 'analysts' }) as HTMLInputElement;
		expect(again.checked).toBe(true);
		fail = false;
		await fireEvent.click(again);
		expect(await screen.findByText('sales.customers')).toBeTruthy();
	});

	it('shows the draft policies that were left out even when nothing else applies', async () => {
		mock(() => makeDataPolicyPreview({ draft: { tables: [], excluded: ['broken'] } }));
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(ana);
		expect(
			await screen.findByText('Left out of the draft because they are not valid: broken')
		).toBeTruthy();
		expect(screen.queryByText('No policy applies')).toBeNull();
	});

	it('says when the subject is in teams the caller cannot read', async () => {
		mock(() =>
			makeDataPolicyPreview({
				identity: { teams: [], assumed_groups: [], missing: ['groups', 'teams'] },
				draft: { tables: [orders], excluded: [] }
			})
		);
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(ana);
		expect(await screen.findByText(/in teams you cannot read/)).toBeTruthy();
	});

	it('shows tied masks as a conflict instead of choosing one', async () => {
		mock(() =>
			makeDataPolicyPreview({
				draft: {
					tables: [
						{
							...customers,
							masks: [
								{ column: 'email', expression: '', policy: 'a', shadowed: ['b'], conflict: true }
							]
						}
					],
					excluded: []
				}
			})
		);
		renderPage(SubjectsPage, { me: makeMe() });
		await choose(ana);
		expect((await screen.findAllByRole('alert'))[0].textContent).toContain('a, b tie');
	});
});
