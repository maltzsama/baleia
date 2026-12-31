import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { delay, HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../../test/server';
import {
	makeCatalog,
	makeDataPolicy,
	makeDataPolicyChanges,
	makeDataPolicyPublished,
	makeDataPolicyStatus,
	makeMe,
	makeMetadataCatalog,
	makeTableDetail,
	makeWorkspace
} from '../../../test/factories';
import { renderPage } from '../../../test/render';
import { EditorView } from '@codemirror/view';
import { clearMetadataCache } from '#lib/metadata/client.js';
import GovernancePage from './+page.svelte';

vi.mock('#lib/ui/patterns/CodeBlock.svelte', async () => ({
	default: (await import('../../../test/CodeBlockStub.svelte')).default
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/governance'), params: {} }
}));

const catalogId = '00000000-0000-0000-0000-0000000000e2';
const ada = '00000000-0000-0000-0000-000000000003';

type CatalogAction = NonNullable<Parameters<typeof makeCatalog>[0]>['allowed_actions'];

const summary = (actions: CatalogAction) => ({
	...makeCatalog({ id: catalogId, name: 'governed', allowed_actions: actions }),
	origin: 'source',
	bindings: [],
	needs_attention: false,
	table_health: false,
	read_only: false
});

const filter = makeDataPolicy({ subjects: [{ user: ada }] });
const mask = makeDataPolicy({
	id: '00000000-0000-0000-0000-0000000000d2',
	name: 'email-mask',
	kind: 'column_mask',
	column: 'email',
	mode: null,
	priority: 5,
	subjects: [{ everyone: true }],
	expression: "'***'",
	template: 'constant',
	validation: 'invalid',
	invalid_reason: 'type_mismatch',
	invalid_detail: 'varchar(3)',
	writes: { insert: 'refused', update: 'refused', delete: 'refused', merge: 'refused' }
});

// GET /catalogs as the server answers it: `action` keeps the catalogs that
// allow it.
function catalogsAnswer(list: ReturnType<typeof summary>[]) {
	return http.get('/catalogs', ({ request, response }) => {
		const action = new URL(request.url).searchParams.get('action');
		return response(200).json(
			action ? list.filter((c) => (c.allowed_actions as string[]).includes(action)) : list
		);
	});
}

// The text of an SQL editor, and an edit of it as a person makes one.
const editorOf = (el: HTMLElement) => EditorView.findFromDOM(el) as EditorView;
const textOf = (el: HTMLElement) => editorOf(el).state.doc.toString();
function typeInto(el: HTMLElement, text: string) {
	const view = editorOf(el);
	view.dispatch({
		changes: { from: 0, to: view.state.doc.length, insert: text },
		userEvent: 'input.type'
	});
}

function directory() {
	return [
		http.get('/workspaces', ({ response }) => response(200).json([])),
		http.get('/engines', ({ response }) => response(200).json([])),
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
		),
		http.get('/teams', ({ response }) => response(200).json([])),
		http.get('/service-accounts', ({ response }) => response(200).json([]))
	];
}

// What publishing would change: a mask edited, a row filter added and one removed.
const draftChanges = () =>
	makeDataPolicyChanges([
		{
			change: 'changed',
			before: makeDataPolicyPublished({
				kind: 'column_mask',
				column: 'email',
				mode: null,
				priority: 5,
				name: 'email-mask',
				subjects: [{ everyone: true }],
				expression: "'***'"
			}),
			after: makeDataPolicyPublished({
				kind: 'column_mask',
				column: 'email',
				mode: null,
				priority: 5,
				name: 'email-mask',
				subjects: [{ everyone: true }, { user: ada }],
				expression: "'###'"
			}),
			fields: ['subjects', 'expression']
		},
		{
			change: 'added',
			after: makeDataPolicyPublished({ name: 'br-only', expression: "country = 'BR'" }),
			fields: []
		},
		{
			change: 'removed',
			before: makeDataPolicyPublished({ name: 'old-filter', expression: 'false' }),
			fields: []
		}
	]);

function mockCatalog(
	options: {
		actions?: CatalogAction;
		draft?: boolean;
		enabled?: boolean;
		changes?: ReturnType<typeof makeDataPolicyChanges>;
		shared?: { catalog: string; other: string }[];
	} = {}
) {
	server.use(
		...directory(),
		catalogsAnswer([summary(options.actions ?? ['view', 'manage_data_policies'])]),
		http.get('/catalogs/{id}/data-policies', ({ response }) =>
			response(200).json({
				enabled: options.enabled ?? true,
				names: ['governed'],
				draft: options.draft ?? true,
				shared_warehouses: options.shared ?? [],
				policies: options.enabled === false ? [] : [filter, mask]
			})
		),
		http.get('/catalogs/{id}/data-policies/changes', ({ response }) =>
			response(200).json(options.changes ?? draftChanges())
		),
		http.get('/catalogs/{id}/data-policies/definer-views', ({ response }) =>
			response(200).json([
				{
					view: 'governed.sales.eu_customers',
					owner: 'u_owner',
					reads: ['governed.sales.customers'],
					trusted: false,
					unreadable: false
				}
			])
		),
		http.get('/data-policies/status', ({ response }) => response(200).json(makeDataPolicyStatus()))
	);
}

const admin = () => makeMe({ global_actions: ['create_connection', 'manage_data_policies'] });

// #1146: the By object screen (ADR 0028).
describe('governance by object', () => {
	beforeEach(() => {
		document.body.innerHTML = '';
		clearMetadataCache();
	});

	it('lists a table policies with the guarantee, writes, DEFINER views and engines', async () => {
		mockCatalog();
		renderPage(GovernancePage, { me: admin() });

		const table = await screen.findByRole('region', { name: 'Policies on sales.customers' });
		const rows = within(table);
		expect(rows.getByText('eu-only')).toBeTruthy();
		expect(rows.getByText('User Ada Lovelace')).toBeTruthy();
		expect(rows.getByText('Everyone')).toBeTruthy();
		// FD7: the invalid reason is a localized message, the detail is the construct.
		expect(rows.getByText("The mask's type is not the column's type.")).toBeTruthy();
		expect(rows.getByText('varchar(3)')).toBeTruthy();
		// A mask refuses every write once it applies.
		expect(rows.getAllByText('refused')).toHaveLength(4);
		expect(await rows.findByText('governed.sales.eu_customers')).toBeTruthy();
		expect(rows.getByText('applies the policies of u_owner')).toBeTruthy();

		expect(screen.getByText('Policies hold on the Trino path only')).toBeTruthy();
		expect(screen.getByText(/Close the side doors/)).toBeTruthy();
		expect(screen.getByText('Unpublished changes')).toBeTruthy();
		expect(screen.getByRole('region', { name: 'Active revision per engine' })).toBeTruthy();
		expect(screen.getByText('Where subject attributes come from')).toBeTruthy();
	});

	// FD9: without manage_data_policies on a catalog it is not listed at all.
	it('lists no catalog the caller cannot govern', async () => {
		mockCatalog({ actions: ['view'] });
		renderPage(GovernancePage, { me: makeMe({ global_actions: ['create_connection'] }) });
		expect(await screen.findByText('No catalog to govern')).toBeTruthy();
	});

	it('finds a governable catalog past the first page of catalogs', async () => {
		mockCatalog();
		const other = (i: number) => ({
			...summary(['view', 'manage_data_policies']),
			id: `00000000-0000-0000-0000-${String(i).padStart(12, '0')}`,
			name: `other-${i}`
		});
		const seen: string[] = [];
		server.use(
			http.get('/catalogs', ({ request, response }) => {
				const params = new URL(request.url).searchParams;
				seen.push(`${params.get('action')}@${params.get('offset')}`);
				// The server filters on action; a full first page means another.
				const page =
					params.get('offset') === '0'
						? Array.from({ length: 200 }, (_, i) => other(i + 1))
						: [summary(['view', 'manage_data_policies'])];
				return response(200).json(page);
			})
		);
		renderPage(GovernancePage, { me: admin() });
		const select = await screen.findByRole('combobox', { name: 'Catalog' });
		await waitFor(() =>
			expect(within(select).getByRole('option', { name: 'governed' })).toBeTruthy()
		);
		expect(seen).toEqual(['manage_data_policies@0', 'manage_data_policies@200']);
	});

	it('shows a failed engine status with a retry', async () => {
		mockCatalog();
		let calls = 0;
		server.use(
			http.get('/data-policies/status', ({ response }) => {
				calls += 1;
				return calls === 1
					? response(403).json({ code: 'forbidden', message: 'boom' })
					: response(200).json(makeDataPolicyStatus());
			})
		);
		renderPage(GovernancePage, { me: admin() });
		expect(await screen.findByText("Could not load the engines' policy state")).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(await screen.findByRole('region', { name: 'Active revision per engine' })).toBeTruthy();
	});

	it('keeps the selected catalog when an earlier one answers late', async () => {
		const second = '00000000-0000-0000-0000-0000000000e3';
		mockCatalog();
		server.use(
			catalogsAnswer([
				summary(['view', 'manage_data_policies']),
				{ ...summary(['view', 'manage_data_policies']), id: second, name: 'second' }
			]),
			http.get('/catalogs/{id}/data-policies', async ({ params, response }) => {
				if (params.id === catalogId) await delay(150);
				return response(200).json({
					enabled: true,
					names: [],
					draft: false,
					shared_warehouses: [],
					policies: [
						params.id === catalogId
							? filter
							: makeDataPolicy({ id: 'late', name: 'second-only', subjects: [{ user: ada }] })
					]
				});
			})
		);
		renderPage(GovernancePage, { me: admin() });
		const select = await screen.findByRole('combobox', { name: 'Catalog' });
		await waitFor(() =>
			expect(within(select).getByRole('option', { name: 'second' })).toBeTruthy()
		);
		await fireEvent.change(select, { target: { value: second } });
		expect(await screen.findByText('second-only')).toBeTruthy();
		await new Promise((resolve) => setTimeout(resolve, 250));
		expect(screen.queryByText('eu-only')).toBeNull();
		expect(screen.getByText('second-only')).toBeTruthy();
	});

	it("offers no Publish from the previous catalog's draft while the next loads", async () => {
		const second = '00000000-0000-0000-0000-0000000000e3';
		mockCatalog({ draft: true });
		server.use(
			catalogsAnswer([
				summary(['view', 'manage_data_policies']),
				{ ...summary(['view', 'manage_data_policies']), id: second, name: 'second' }
			]),
			http.get('/catalogs/{id}/data-policies', async ({ params, response }) => {
				if (params.id === second) await delay(150);
				return response(200).json({
					enabled: true,
					names: [],
					draft: params.id === catalogId,
					shared_warehouses: [],
					policies: [filter]
				});
			})
		);
		renderPage(GovernancePage, { me: admin() });
		const publish = await screen.findByRole('button', { name: 'Publish' });
		expect((publish as HTMLButtonElement).disabled).toBe(false);
		await fireEvent.change(screen.getByRole('combobox', { name: 'Catalog' }), {
			target: { value: second }
		});
		expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull();
		expect(screen.queryByText('Unpublished changes')).toBeNull();
		expect(await screen.findByText('Published')).toBeTruthy();
	});

	it('hides editing controls when an external OPA governs', async () => {
		server.use(
			...directory(),
			catalogsAnswer([summary(['view', 'manage_data_policies'])]),
			http.get('/catalogs/{id}/data-policies', ({ response }) =>
				response(200).json({
					enabled: true,
					mode: 'external',
					names: [],
					draft: false,
					shared_warehouses: [],
					policies: [{ ...filter, allowed_actions: [] }]
				})
			),
			http.get('/catalogs/{id}/data-policies/definer-views', ({ response }) =>
				response(200).json([])
			)
		);
		renderPage(GovernancePage, { me: admin() });
		expect(await screen.findByText('eu-only')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Add policy' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Edit eu-only' })).toBeNull();
	});

	it('hides edit and delete without the policy allowed actions', async () => {
		server.use(
			...directory(),
			catalogsAnswer([summary(['view', 'manage_data_policies'])]),
			http.get('/catalogs/{id}/data-policies', ({ response }) =>
				response(200).json({
					enabled: true,
					names: [],
					draft: false,
					shared_warehouses: [],
					policies: [{ ...filter, allowed_actions: [] }]
				})
			),
			http.get('/catalogs/{id}/data-policies/definer-views', ({ response }) =>
				response(200).json([])
			)
		);
		renderPage(GovernancePage, { me: makeMe() });
		expect(await screen.findByText('eu-only')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Edit eu-only' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Delete eu-only' })).toBeNull();
	});

	it('says when data policies are off', async () => {
		mockCatalog({ enabled: false });
		renderPage(GovernancePage, { me: admin() });
		expect(await screen.findByText('Data policies are off')).toBeTruthy();
	});

	it('shows a retryable, catalog-backed error', async () => {
		server.use(
			...directory(),
			catalogsAnswer([summary(['manage_data_policies'])]),
			http.get('/catalogs/{id}/data-policies', () =>
				HttpResponse.json({ code: 'internal', message: 'pq: boom' }, { status: 500 })
			)
		);
		renderPage(GovernancePage, { me: makeMe() });
		expect(await screen.findByText('Could not load data policies')).toBeTruthy();
		expect(screen.queryByText(/pq: boom/)).toBeNull();
		expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy();
	});

	// FD4: deleting asks first, and says it applies until the next publish.
	it('confirms a delete with its consequences', async () => {
		mockCatalog();
		const deleted = vi.fn();
		server.use(
			http.delete('/data-policies/{id}', ({ params, response }) => {
				deleted(params.id);
				return response(204).empty();
			})
		);
		renderPage(GovernancePage, { me: admin() });
		await fireEvent.click(await screen.findByRole('button', { name: 'Delete eu-only' }));
		const dialog = await screen.findByRole('dialog', { name: 'Delete eu-only' });
		expect(within(dialog).getByText(/stays in force on the engines/)).toBeTruthy();
		expect(deleted).not.toHaveBeenCalled();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));
		await waitFor(() => expect(deleted).toHaveBeenCalledWith(filter.id));
	});

	it('lists every reason a publish is refused', async () => {
		mockCatalog();
		server.use(
			http.post('/catalogs/{id}/data-policies/publish', () =>
				HttpResponse.json(
					{
						code: 'data_policy_invalid',
						message: 'refused',
						problems: [
							{ code: 'invalid', policy_id: mask.id, detail: 'type_mismatch' },
							{ code: 'trusted_definer_view', detail: 'governed.sales.all_customers' }
						]
					},
					{ status: 422 }
				)
			)
		);
		renderPage(GovernancePage, { me: admin() });
		await fireEvent.click(await screen.findByRole('button', { name: 'Publish' }));
		const dialog = await screen.findByRole('dialog', { name: 'Publish the policies of governed' });
		await within(dialog).findByText(/1 added · 1 changed · 1 removed/);
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Publish' }));

		const refused = await screen.findByRole('region', { name: 'The publish was refused' });
		expect(
			within(refused).getByText("email-mask: The mask's type is not the column's type.")
		).toBeTruthy();
		expect(
			within(refused).getByText(/governed\.sales\.all_customers is owned by a trusted/)
		).toBeTruthy();
	});

	it('adds a mask from a template, with the hash warning', async () => {
		mockCatalog();
		const created = vi.fn();
		server.use(
			http.post('/catalogs/{id}/data-policies', async ({ request, response }) => {
				const body = await request.json();
				created(body);
				return response(201).json(makeDataPolicy({ ...body, column: body.column ?? null }));
			})
		);
		renderPage(GovernancePage, { me: admin() });
		await fireEvent.click(
			await screen.findByRole('button', { name: 'Add policy to sales.customers' })
		);
		const drawer = await screen.findByRole('dialog', { name: 'New data policy' });
		const form = within(drawer);
		await fireEvent.input(form.getByLabelText('Name'), { target: { value: 'email-hash' } });
		await fireEvent.change(form.getByLabelText('Kind'), { target: { value: 'column_mask' } });
		await fireEvent.input(form.getByLabelText('Column'), { target: { value: 'email' } });
		await fireEvent.change(form.getByLabelText('Subject kind'), { target: { value: 'everyone' } });
		await fireEvent.click(form.getByRole('button', { name: 'Add subject' }));
		await fireEvent.change(form.getByRole('combobox', { name: 'Template' }), {
			target: { value: 'sha256' }
		});
		expect(form.getByText(/unsalted hash of low-cardinality values/)).toBeTruthy();
		// The template writes the expression, and keeps it up to date.
		expect(textOf(form.getByLabelText('Expression'))).toBe('to_hex(sha256(to_utf8("email")))');
		await fireEvent.click(form.getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(created).toHaveBeenCalled());
		expect(created.mock.calls[0][0]).toMatchObject({
			name: 'email-hash',
			kind: 'column_mask',
			schema: 'sales',
			table: 'customers',
			column: 'email',
			subjects: [{ everyone: true }],
			expression: 'to_hex(sha256(to_utf8("email")))',
			template: 'sha256'
		});
	});

	// #1229: Save explains what blocks it instead of staying disabled.
	it('shows the allowed name format and what is missing when Save is pressed', async () => {
		mockCatalog();
		const created = vi.fn();
		server.use(
			http.post('/catalogs/{id}/data-policies', async ({ request, response }) => {
				created(await request.json());
				return response(201).json(makeDataPolicy());
			})
		);
		renderPage(GovernancePage, { me: admin() });
		await fireEvent.click(
			await screen.findByRole('button', { name: 'Add policy to sales.customers' })
		);
		const form = within(await screen.findByRole('dialog', { name: 'New data policy' }));
		const format =
			'Use lowercase letters, digits, hyphens or underscores, starting with a letter or digit, up to 64 characters.';
		const name = form.getByLabelText('Name') as HTMLInputElement;
		// The rule is next to the field before anything is typed.
		expect(form.getByText(format)).toBeTruthy();

		await fireEvent.input(name, { target: { value: 'EU Only' } });
		const save = form.getByRole('button', { name: 'Save' }) as HTMLButtonElement;
		expect(save.disabled).toBe(false);
		await fireEvent.click(save);

		await waitFor(() => expect(document.activeElement).toBe(name));
		expect(name.getAttribute('aria-invalid')).toBe('true');
		expect(form.getAllByRole('alert').some((alert) => alert.textContent === format)).toBe(true);
		expect(form.getByText('A policy needs at least one subject.')).toBeTruthy();
		expect(form.getByLabelText('Expression').getAttribute('aria-invalid')).toBe('true');
		// The editor's error is read with it.
		const described = form.getByLabelText('Expression').getAttribute('aria-describedby');
		expect(described && document.getElementById(described)?.textContent).toBeTruthy();
		expect(created).not.toHaveBeenCalled();

		await fireEvent.input(name, { target: { value: 'eu-only' } });
		await waitFor(() => expect(name.getAttribute('aria-invalid')).toBeNull());
	});

	// #1263: the changes are read before they are published, and the publish
	// makes the ones that were read.
	describe('reviewing a publish', () => {
		async function openPublish() {
			renderPage(GovernancePage, { me: admin() });
			await fireEvent.click(await screen.findByRole('button', { name: 'Publish' }));
			return within(
				await screen.findByRole('dialog', { name: 'Publish the policies of governed' })
			);
		}
		const counts = /1 added · 1 changed · 1 removed/;

		it('lists what is added, changed and removed, with both sides of a change', async () => {
			mockCatalog();
			const dialog = await openPublish();
			await dialog.findByText(counts);
			const text = dialog
				.getAllByRole('listitem')
				.filter((li) => li.querySelector('dl, .rounded-full'))
				.map((li) => li.textContent ?? '');
			expect(text.some((t) => t.includes('Changed') && t.includes('email-mask'))).toBe(true);
			expect(text.some((t) => t.includes('Added') && t.includes('br-only'))).toBe(true);
			expect(text.some((t) => t.includes('Removed') && t.includes('old-filter'))).toBe(true);
			// A change names what differs, not a blob.
			expect(dialog.getByText('Now applies to: User Ada Lovelace')).toBeTruthy();
			expect(dialog.getByRole('region', { name: 'Expression: Before' }).textContent).toBe("'***'");
			expect(dialog.getByRole('region', { name: 'Expression: After' }).textContent).toBe("'###'");
		});

		it('publishes the changes that were read, and not before they load', async () => {
			mockCatalog();
			const published = vi.fn();
			let release: () => void = () => {};
			const gate = new Promise<void>((resolve) => (release = resolve));
			server.use(
				http.get('/catalogs/{id}/data-policies/changes', async () => {
					await gate;
					return HttpResponse.json(draftChanges());
				}),
				http.post('/catalogs/{id}/data-policies/publish', async ({ request }) => {
					published(await request.json());
					return HttpResponse.json(
						{
							id: '00000000-0000-0000-0000-0000000000f9',
							number: 3,
							reason: 'publish',
							digest: 'abc',
							not_after: '2026-01-02T00:00:00Z',
							created_at: '2026-01-01T00:00:00Z',
							published: true
						},
						{ status: 201 }
					);
				})
			);
			const dialog = await openPublish();
			const publish = dialog.getByRole('button', { name: 'Publish' }) as HTMLButtonElement;
			expect(publish.disabled).toBe(true);
			release();
			await dialog.findByText(counts);
			await waitFor(() => expect(publish.disabled).toBe(false));
			await fireEvent.click(publish);
			await waitFor(() => expect(published).toHaveBeenCalledWith({ review: 'review-1' }));
		});

		it('reads the changes again when the draft changed during the review', async () => {
			mockCatalog();
			let reads = 0;
			server.use(
				http.get('/catalogs/{id}/data-policies/changes', () => {
					reads++;
					return HttpResponse.json(
						reads === 1 ? draftChanges() : { ...draftChanges(), review: 'review-2' }
					);
				}),
				http.post('/catalogs/{id}/data-policies/publish', () =>
					HttpResponse.json({ code: 'concurrent_change', message: 'changed' }, { status: 409 })
				)
			);
			const dialog = await openPublish();
			await dialog.findByText(counts);
			await fireEvent.click(dialog.getByRole('button', { name: 'Publish' }));

			expect(await dialog.findByText(/were not the ones you reviewed/)).toBeTruthy();
			await waitFor(() => expect(reads).toBe(2));
			await dialog.findByText(counts);
			expect((dialog.getByRole('button', { name: 'Publish' }) as HTMLButtonElement).disabled).toBe(
				false
			);
		});

		it('keeps Publish locked when the changes cannot be read, and retries', async () => {
			mockCatalog();
			let fail = true;
			server.use(
				http.get('/catalogs/{id}/data-policies/changes', () =>
					fail
						? HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
						: HttpResponse.json(draftChanges())
				)
			);
			const dialog = await openPublish();
			expect(await dialog.findByText(/You cannot confirm what you have not read/)).toBeTruthy();
			expect((dialog.getByRole('button', { name: 'Publish' }) as HTMLButtonElement).disabled).toBe(
				true
			);
			fail = false;
			await fireEvent.click(dialog.getByRole('button', { name: 'Try again' }));
			await dialog.findByText(counts);
			expect((dialog.getByRole('button', { name: 'Publish' }) as HTMLButtonElement).disabled).toBe(
				false
			);
		});

		it('shows a change between two people who share a name', async () => {
			const first = '00000000-0000-0000-0000-0000000000a1';
			const second = '00000000-0000-0000-0000-0000000000b2';
			mockCatalog({
				changes: makeDataPolicyChanges([
					{
						change: 'changed',
						before: makeDataPolicyPublished({ subjects: [{ user: first }] }),
						after: makeDataPolicyPublished({ subjects: [{ user: second }] }),
						fields: ['subjects']
					}
				])
			});
			const person = (id: string) => ({
				id,
				name: 'Alex Twin',
				email: `${id.slice(-2)}@example.com`,
				role: 'member' as const,
				auth_provider: 'local' as const,
				kind: 'human' as const,
				status: 'active' as const,
				created_at: '2026-01-01T00:00:00Z'
			});
			server.use(
				http.get('/users', ({ response }) =>
					response(200).json({
						data: [person(first), person(second)],
						pagination: { page: 1, per_page: 100, total: 2, total_pages: 1 }
					})
				)
			);
			const dialog = await openPublish();
			expect(await dialog.findByText(/Now applies to: User Alex Twin \(000000b2\)/)).toBeTruthy();
			expect(dialog.getByText(/No longer applies to: User Alex Twin \(000000a1\)/)).toBeTruthy();
		});

		// #1563: a warning on the policy screen and in the review; it blocks nothing.
		it('warns about a catalog that shares the warehouse', async () => {
			const shared = [{ catalog: 'governed', other: 'copy' }];
			mockCatalog({ shared, changes: makeDataPolicyChanges([], { shared_warehouses: shared }) });
			const dialog = await openPublish();
			const warning =
				'Catalogs governed and copy are on the same warehouse. On Trino, copy reads the same data without the policies of governed.';
			expect(await dialog.findByText(warning)).toBeTruthy();
			expect(dialog.getByText(/To settle it, remove one of the two catalogs/)).toBeTruthy();
			expect(screen.getAllByText(warning)).toHaveLength(2);
			const publish = dialog.getByRole('button', { name: 'Publish' }) as HTMLButtonElement;
			await waitFor(() => expect(publish.disabled).toBe(false));
		});

		it('warns about nothing when no warehouse is shared', async () => {
			mockCatalog();
			const dialog = await openPublish();
			await dialog.findByRole('button', { name: 'Publish' });
			expect(await dialog.findByText(/1 added|eu-only/)).toBeTruthy();
			expect(screen.queryByText(/on the same warehouse/)).toBeNull();
		});

		it('says so when nothing changes', async () => {
			mockCatalog({ changes: makeDataPolicyChanges([]) });
			const dialog = await openPublish();
			expect(await dialog.findByText('No policy changes.')).toBeTruthy();
		});
	});

	// #1262: names come from the stored metadata, and stay free text.
	describe('policy editor suggestions', () => {
		const wsId = '00000000-0000-0000-0000-0000000000f1';
		const tableId = '00000000-0000-0000-0000-0000000000f2';
		const names = (el: HTMLElement) =>
			Array.from(document.querySelectorAll(`datalist#${el.getAttribute('list')} option`), (o) =>
				o.getAttribute('value')
			);

		function mockMetadata(options: { granted?: boolean; schemas?: string[]; fail?: boolean } = {}) {
			clearMetadataCache();
			server.use(
				http.get('/workspaces', ({ response }) =>
					response(200).json(options.granted === false ? [] : [makeWorkspace({ id: wsId })])
				),
				http.get('/workspaces/{id}/metadata/catalogs', ({ response }) =>
					response(200).json([makeMetadataCatalog({ id: catalogId })])
				),
				http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/namespaces', ({ response }) =>
					options.fail
						? HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
						: response(200).json({
								freshness: { metadata_synced_at: '2026-01-01T00:00:00Z' },
								items: (options.schemas ?? ['sales', 'hr']).map((n) => ({ path: [n] }))
							})
				),
				http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/tables', ({ response }) =>
					response(200).json({
						freshness: { metadata_synced_at: '2026-01-01T00:00:00Z' },
						items: [{ id: tableId, name: 'customers', kind: 'table' }],
						next_cursor: null
					})
				),
				http.get('/workspaces/{id}/metadata/tables/{table_id}', ({ response }) =>
					response(200).json(
						makeTableDetail({
							id: tableId,
							namespace: ['sales'],
							name: 'customers',
							columns: [
								{
									ordinal: 1,
									name: 'email',
									native_type: 'string',
									type_system: 'iceberg',
									display_type: 'varchar',
									nullable: true
								},
								{
									ordinal: 2,
									name: 'order',
									native_type: 'string',
									type_system: 'iceberg',
									display_type: 'varchar(20)',
									nullable: true
								}
							]
						})
					)
				)
			);
		}

		async function openEditor(options: Parameters<typeof mockMetadata>[0] = {}) {
			mockCatalog();
			mockMetadata(options);
			renderPage(GovernancePage, { me: admin() });
			await fireEvent.click(
				await screen.findByRole('button', { name: 'Add policy to sales.customers' })
			);
			return within(await screen.findByRole('dialog', { name: 'New data policy' }));
		}

		it('suggests schemas, tables and columns, and warns on a name it does not know', async () => {
			const form = await openEditor();
			const schema = form.getByLabelText('Schema') as HTMLInputElement;
			await waitFor(() => expect(names(schema)).toEqual(['hr', 'sales']));
			const table = form.getByLabelText('Table') as HTMLInputElement;
			await waitFor(() => expect(names(table)).toEqual(['customers']));
			await fireEvent.change(form.getByLabelText('Kind'), { target: { value: 'column_mask' } });
			const column = form.getByLabelText('Column') as HTMLInputElement;
			await waitFor(() => expect(names(column)).toEqual(['email', 'order']));
			expect(form.queryByText(/Not in the stored metadata/)).toBeNull();

			await fireEvent.input(column, { target: { value: 'emial' } });
			expect(form.getByText(/Not in the stored metadata/)).toBeTruthy();
			// A warning never blocks: the name stays as typed.
			expect(column.value).toBe('emial');
		});

		it('takes the column type for the null template and quotes a reserved name', async () => {
			const form = await openEditor();
			await fireEvent.change(form.getByLabelText('Kind'), { target: { value: 'column_mask' } });
			const column = form.getByLabelText('Column') as HTMLInputElement;
			await waitFor(() => expect(names(column)).toContain('order'));
			await fireEvent.input(column, { target: { value: 'order' } });
			await fireEvent.change(form.getByRole('combobox', { name: 'Template' }), {
				target: { value: 'null_value' }
			});
			await waitFor(() =>
				expect(textOf(form.getByLabelText('Expression'))).toBe('CAST(NULL AS VARCHAR(20))')
			);
			await fireEvent.change(form.getByRole('combobox', { name: 'Template' }), {
				target: { value: 'sha256' }
			});
			expect(textOf(form.getByLabelText('Expression'))).toBe('to_hex(sha256(to_utf8("order")))');
		});

		it('follows the column until the SQL is edited, then becomes custom', async () => {
			const form = await openEditor();
			await fireEvent.change(form.getByLabelText('Kind'), { target: { value: 'column_mask' } });
			await fireEvent.input(form.getByLabelText('Column'), { target: { value: 'email' } });
			const template = form.getByRole('combobox', { name: 'Template' }) as HTMLSelectElement;
			await fireEvent.change(template, { target: { value: 'sha256' } });
			const expression = form.getByLabelText('Expression');
			expect(textOf(expression)).toBe('to_hex(sha256(to_utf8("email")))');
			expect(form.getByText(/Generated from the template/)).toBeTruthy();

			// The mask follows a changed column…
			await fireEvent.input(form.getByLabelText('Column'), { target: { value: 'phone' } });
			await waitFor(() => expect(textOf(expression)).toBe('to_hex(sha256(to_utf8("phone")))'));

			// …until a person edits the SQL: the template is then custom.
			typeInto(expression, 'upper("phone")');
			await waitFor(() => expect(template.value).toBe('custom'));
			await fireEvent.input(form.getByLabelText('Column'), { target: { value: 'email' } });
			expect(textOf(expression)).toBe('upper("phone")');
		});

		it('says when a table or column read fails after the schemas loaded', async () => {
			const form = await openEditor();
			server.use(
				http.get('/workspaces/{id}/metadata/catalogs/{catalog_id}/tables', () =>
					HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
				)
			);
			const schema = form.getByLabelText('Schema') as HTMLInputElement;
			await waitFor(() => expect(names(schema)).toEqual(['hr', 'sales']));
			await fireEvent.input(schema, { target: { value: 'hr' } });
			expect(await form.findByText(/Could not load suggestions/)).toBeTruthy();
			await fireEvent.input(form.getByLabelText('Table'), { target: { value: 'anything' } });
			expect((form.getByLabelText('Table') as HTMLInputElement).value).toBe('anything');
		});

		it('types the names by hand, and says so, when no workspace shows the catalog', async () => {
			const form = await openEditor({ granted: false });
			expect(await form.findByText(/No stored metadata is available to you/)).toBeTruthy();
			const schema = form.getByLabelText('Schema') as HTMLInputElement;
			expect(schema.getAttribute('list')).toBeNull();
			await fireEvent.input(schema, { target: { value: 'anything' } });
			expect(form.queryByText(/Not in the stored metadata/)).toBeNull();
		});

		it('says when the suggestions could not be loaded and still allows typing', async () => {
			const form = await openEditor({ fail: true });
			expect(await form.findByText(/Could not load suggestions/)).toBeTruthy();
			await fireEvent.input(form.getByLabelText('Schema'), { target: { value: 'sales' } });
			expect((form.getByLabelText('Schema') as HTMLInputElement).value).toBe('sales');
		});

		it('opens a saved policy whose table the metadata lacks, and keeps its expression', async () => {
			mockCatalog();
			mockMetadata({ schemas: ['hr'] });
			renderPage(GovernancePage, { me: admin() });
			await fireEvent.click(await screen.findByRole('button', { name: /Edit email-mask/ }));
			const form = within(await screen.findByRole('dialog', { name: 'Edit email-mask' }));
			expect((form.getByLabelText('Schema') as HTMLInputElement).value).toBe('sales');
			expect((form.getByLabelText('Column') as HTMLInputElement).value).toBe('email');
			expect(await form.findByText(/Not in the stored metadata/)).toBeTruthy();
			// Saved by hand as `'***'` under the constant template: it still is what that makes.
			expect(textOf(form.getByLabelText('Expression'))).toBe("'***'");
		});
	});

	// #1236: closing the policy editor by any method asks while it has changes.
	describe('closing the policy editor', () => {
		async function openEditor() {
			mockCatalog();
			renderPage(GovernancePage, { me: admin() });
			await fireEvent.click(
				await screen.findByRole('button', { name: 'Add policy to sales.customers' })
			);
			return screen.findByRole('dialog', { name: 'New data policy' });
		}

		const escape = (dialog: HTMLElement) => {
			const event = new Event('cancel', { cancelable: true });
			dialog.dispatchEvent(event);
			return event;
		};

		it('closes at once when nothing was changed', async () => {
			const drawer = await openEditor();

			expect(escape(drawer).defaultPrevented).toBe(false);
			await fireEvent.click(within(drawer).getByRole('button', { name: 'Cancel' }));
			expect(within(drawer).queryByRole('alertdialog')).toBeNull();
			await waitFor(() => expect(drawer.hasAttribute('open')).toBe(false));
		});

		it('asks on Escape and on Cancel once the form changed, and keeps the edits', async () => {
			const drawer = await openEditor();
			const form = within(drawer);
			await fireEvent.input(form.getByLabelText('Name'), { target: { value: 'eu-only' } });

			expect(escape(drawer).defaultPrevented).toBe(true);
			expect(
				await form.findByRole('alertdialog', { name: 'Discard unsaved changes?' })
			).toBeTruthy();
			await fireEvent.click(form.getByRole('button', { name: 'Keep editing' }));
			expect(drawer.hasAttribute('open')).toBe(true);
			expect((form.getByLabelText('Name') as HTMLInputElement).value).toBe('eu-only');

			await fireEvent.click(form.getByRole('button', { name: 'Cancel' }));
			expect(await form.findByRole('alertdialog')).toBeTruthy();
			await fireEvent.click(form.getByRole('button', { name: 'Discard changes' }));
			await waitFor(() => expect(drawer.hasAttribute('open')).toBe(false));
		});
	});
});
