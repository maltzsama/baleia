import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../../../test/server';
import { makeGlossaryEntry, makeMe, makeWorkspace } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import type { SearchGlossaryInsights } from '#lib/search/client.js';
import SearchGlossaryPage from './+page.svelte';

const ENTRY = makeGlossaryEntry();

function mockWorkspace() {
	server.use(http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()])));
}

describe('Models · Search glossary (#943, #1019)', () => {
	beforeEach(() => {
		workspaceStore.select(makeWorkspace());
		server.use(
			http.get('/workspaces/{id}/search/glossary/insights', ({ response }) =>
				response(200).json({ entries: [] })
			)
		);
	});

	it('shows visible matches, unused words and model-label suggestions', async () => {
		mockWorkspace();
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				response(200).json({ entries: [ENTRY], allowed_actions: ['view'] })
			),
			http.get('/workspaces/{id}/search/glossary/insights', ({ response }) =>
				response(200).json({
					entries: [
						{
							entry_id: ENTRY.id,
							term: ENTRY.term,
							members: [
								{
									value: 'receita',
									matches: [{ kind: 'semantic_model', id: 'model-1', label: 'Receita líquida' }],
									suggestions: ['liquida']
								},
								{ value: 'faturamento', matches: [], suggestions: ['receita'] },
								{ value: 'revenue', matches: [], suggestions: ['orders'] }
							]
						}
					]
				})
			)
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });
		expect(await screen.findByText('receita: 1')).toBeTruthy();
		expect(await screen.findByText('faturamento: 0')).toBeTruthy();
		expect(
			(await screen.findAllByText('No visible model or metric matches this word.')).length
		).toBe(2);
		expect(
			await screen.findByText(
				/Related words from visible models and metrics: liquida, receita, orders/
			)
		).toBeTruthy();
	});

	it('lets an editor add a set of synonyms and shows it', async () => {
		let entries = [ENTRY];
		const created: unknown[] = [];
		mockWorkspace();
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				response(200).json({ entries, allowed_actions: ['view', 'edit'] })
			),
			http.post('/workspaces/{id}/search/glossary', async ({ request, response }) => {
				created.push(await request.json());
				const added = makeGlossaryEntry({
					id: '00000000-0000-0000-0000-0000000000e2',
					term: 'churn',
					synonyms: ['cancelamento']
				});
				entries = [...entries, added];
				return response(201).json(added);
			})
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });

		expect(await screen.findByText('faturamento, revenue')).toBeTruthy();
		await fireEvent.input(screen.getByLabelText('Term'), { target: { value: 'Churn' } });
		await fireEvent.input(screen.getByLabelText('Synonyms'), {
			target: { value: 'cancelamento,  ' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Add' }));

		await waitFor(() => expect(created).toEqual([{ term: 'Churn', synonyms: ['cancelamento'] }]));
		expect(await screen.findByText('cancelamento')).toBeTruthy();
		expect((screen.getByLabelText('Term') as HTMLInputElement).value).toBe('');
	});

	it('says a term that already has an entry', async () => {
		mockWorkspace();
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				response(200).json({ entries: [ENTRY], allowed_actions: ['view', 'edit'] })
			),
			http.post('/workspaces/{id}/search/glossary', ({ response }) =>
				response(409).json({ code: 'conflict', message: 'this term already has an entry' })
			)
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });

		await screen.findByText('faturamento, revenue');
		await fireEvent.input(screen.getByLabelText('Term'), { target: { value: 'receita' } });
		await fireEvent.input(screen.getByLabelText('Synonyms'), { target: { value: 'x1' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Add' }));

		expect((await screen.findByRole('alert')).textContent).toBe('This term already has an entry.');
	});

	it('asks to confirm, with what changes, before removing an entry', async () => {
		let entries = [ENTRY];
		let removed = '';
		mockWorkspace();
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				response(200).json({ entries, allowed_actions: ['view', 'edit'] })
			),
			http.delete('/workspaces/{id}/search/glossary/{entry_id}', ({ params, response }) => {
				removed = String(params.entry_id);
				entries = [];
				return response(204).empty();
			})
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });

		await screen.findByText('faturamento, revenue');
		await fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
		const dialog = await screen.findByRole('dialog');
		expect(
			within(dialog).getByText(
				/Searching for “receita” will no longer also look for faturamento, revenue/
			)
		).toBeTruthy();
		expect(removed).toBe('');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Remove' }));

		await waitFor(() => expect(removed).toBe(ENTRY.id));
		expect(await screen.findByText('No synonyms yet')).toBeTruthy();
	});

	it('only reads the glossary for a member who cannot edit', async () => {
		mockWorkspace();
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				response(200).json({ entries: [ENTRY], allowed_actions: ['view'] })
			)
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });

		expect(await screen.findByText('faturamento, revenue')).toBeTruthy();
		expect(screen.getByText('You can read the glossary. Editors can change it.')).toBeTruthy();
		expect(screen.queryByLabelText('Term')).toBeNull();
		expect(screen.queryByRole('button', { name: 'Remove' })).toBeNull();
	});

	it('shows an error with a retry when the glossary does not load', async () => {
		let fail = true;
		mockWorkspace();
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				fail
					? response(404).json({ code: 'not_found', message: 'workspace not found' })
					: response(200).json({ entries: [], allowed_actions: ['view'] })
			)
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });

		expect(await screen.findByRole('button', { name: /try again/i })).toBeTruthy();
		fail = false;
		await fireEvent.click(screen.getByRole('button', { name: /try again/i }));
		expect(await screen.findByText('No synonyms yet')).toBeTruthy();
	});

	// #1019: the glossary lives next to the models, and says how to get back.
	it('links back to the models', async () => {
		mockWorkspace();
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				response(200).json({ entries: [ENTRY], allowed_actions: ['view', 'edit'] })
			)
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });

		const back = await screen.findByRole('link', { name: 'Models' });

		expect(back.getAttribute('href')).toBe('/models');
	});
});

// #1276: edit an entry, search the glossary, add a suggestion after review.
describe('Models · Search glossary editing (#1276)', () => {
	const entryId = ENTRY.id;
	let entries = [ENTRY];
	let sent: { term: string; synonyms: string[]; expected_updated_at: string }[] = [];
	let insights: SearchGlossaryInsights = { entries: [] };

	beforeEach(() => {
		entries = [ENTRY];
		sent = [];
		insights = { entries: [] };
		workspaceStore.select(makeWorkspace());
		mockWorkspace();
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				response(200).json({ entries, allowed_actions: ['view', 'edit'] })
			),
			http.get('/workspaces/{id}/search/glossary/insights', ({ response }) =>
				response(200).json(insights)
			)
		);
	});

	function suggest() {
		insights = {
			entries: [
				{
					entry_id: entryId,
					term: ENTRY.term,
					members: [
						{ value: 'receita', matches: [], suggestions: ['liquida', 'revenue'] },
						{ value: 'faturamento', matches: [], suggestions: ['bruto'] }
					]
				}
			]
		};
	}

	it('edits the term and synonyms and names the update time it read', async () => {
		server.use(
			http.put('/workspaces/{id}/search/glossary/{entry_id}', async ({ request, response }) => {
				sent.push((await request.json()) as (typeof sent)[number]);
				const saved = makeGlossaryEntry({
					term: 'receita liquida',
					synonyms: ['faturamento'],
					updated_at: '2026-02-01T00:00:00Z'
				});
				entries = [saved];
				return response(200).json(saved);
			})
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });
		await screen.findByText('faturamento, revenue');

		await fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.input(within(dialog).getByLabelText('Term'), {
			target: { value: 'Receita Líquida' }
		});
		await fireEvent.input(within(dialog).getByLabelText('Synonyms'), {
			target: { value: 'faturamento' }
		});
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		await waitFor(() =>
			expect(sent).toEqual([
				{
					term: 'Receita Líquida',
					synonyms: ['faturamento'],
					expected_updated_at: ENTRY.updated_at
				}
			])
		);
		expect(await screen.findByText('receita liquida')).toBeTruthy();
		expect(screen.queryByRole('dialog')).toBeNull();
	});

	it('does not send a repeated word or a synonym equal to the term', async () => {
		server.use(
			http.put('/workspaces/{id}/search/glossary/{entry_id}', async ({ request, response }) => {
				sent.push((await request.json()) as (typeof sent)[number]);
				return response(200).json(ENTRY);
			})
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });
		await screen.findByText('faturamento, revenue');
		await fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
		const dialog = await screen.findByRole('dialog');

		for (const typed of ['revenue, Revenue', 'faturamento, RECEITA']) {
			await fireEvent.input(within(dialog).getByLabelText('Synonyms'), {
				target: { value: typed }
			});
			await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));
			expect((await within(dialog).findByRole('alert')).textContent).toContain('only once');
		}
		expect(sent).toEqual([]);
	});

	it('warns instead of overwriting when someone else changed the entry first', async () => {
		let attempt = 0;
		server.use(
			http.put('/workspaces/{id}/search/glossary/{entry_id}', async ({ request, response }) => {
				sent.push((await request.json()) as (typeof sent)[number]);
				attempt += 1;
				if (attempt === 1) {
					entries = [
						makeGlossaryEntry({
							synonyms: ['sales'],
							updated_at: '2026-03-01T00:00:00Z'
						})
					];
					return HttpResponse.json(
						{ code: 'version_conflict', message: 'changed', params: {} },
						{ status: 409 }
					);
				}
				return response(200).json(makeGlossaryEntry({ synonyms: ['mine'] }));
			})
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });
		await screen.findByText('faturamento, revenue');
		await fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.input(within(dialog).getByLabelText('Synonyms'), { target: { value: 'mine' } });
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		const alert = await within(dialog).findByRole('alert');
		expect(alert.textContent).toContain('Someone else changed this entry');
		expect(alert.textContent).toContain('sales');
		// What the person typed is still there, and nothing else was sent.
		expect((within(dialog).getByLabelText('Synonyms') as HTMLInputElement).value).toBe('mine');
		expect(sent).toHaveLength(1);

		// Saving again names the version the person has now seen.
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(sent).toHaveLength(2));
		expect(sent[1].expected_updated_at).toBe('2026-03-01T00:00:00Z');
	});

	it('says a term another entry has, and keeps the form', async () => {
		server.use(
			http.put('/workspaces/{id}/search/glossary/{entry_id}', () =>
				HttpResponse.json({ code: 'conflict', message: 'taken' }, { status: 409 })
			)
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });
		await screen.findByText('faturamento, revenue');
		await fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.input(within(dialog).getByLabelText('Term'), { target: { value: 'churn' } });
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		expect((await within(dialog).findByRole('alert')).textContent).toBe(
			'This term already has an entry.'
		);
		expect((within(dialog).getByLabelText('Term') as HTMLInputElement).value).toBe('churn');
	});

	it('closes with a message when the entry was removed meanwhile', async () => {
		server.use(
			http.put('/workspaces/{id}/search/glossary/{entry_id}', () =>
				HttpResponse.json({ code: 'not_found', message: 'gone' }, { status: 404 })
			)
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });
		await screen.findByText('faturamento, revenue');
		await fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
	});

	it('offers no edit to a member who cannot edit', async () => {
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				response(200).json({ entries, allowed_actions: ['view'] })
			)
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });
		await screen.findByText('faturamento, revenue');
		expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull();
	});

	it('only adds a suggestion after the person reviews it and saves', async () => {
		suggest();
		server.use(
			http.put('/workspaces/{id}/search/glossary/{entry_id}', async ({ request, response }) => {
				sent.push((await request.json()) as (typeof sent)[number]);
				return response(200).json(ENTRY);
			})
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });
		const chip = await screen.findByRole('button', { name: 'Add “liquida” to “receita”' });
		// A word the entry already has is not suggested.
		expect(screen.queryByRole('button', { name: /Add “revenue”/ })).toBeNull();
		await fireEvent.click(chip);

		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByRole('status').textContent).toContain('Nothing is saved');
		expect((within(dialog).getByLabelText('Synonyms') as HTMLInputElement).value).toBe(
			'faturamento, revenue, liquida'
		);
		expect(sent).toEqual([]);

		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(sent).toHaveLength(1));
		expect(sent[0].synonyms).toEqual(['faturamento', 'revenue', 'liquida']);
	});

	it('shows suggestions as plain text to a member who cannot edit', async () => {
		suggest();
		server.use(
			http.get('/workspaces/{id}/search/glossary', ({ response }) =>
				response(200).json({ entries, allowed_actions: ['view'] })
			)
		);
		renderPage(SearchGlossaryPage, { me: makeMe() });
		expect(await screen.findByText(/Related words from visible models and metrics/)).toBeTruthy();
		expect(screen.queryByRole('button', { name: /Add “/ })).toBeNull();
	});

	it('searches terms and synonyms without case or accents', async () => {
		entries = [
			ENTRY,
			makeGlossaryEntry({
				id: '00000000-0000-0000-0000-0000000000e2',
				term: 'churn',
				synonyms: ['cancelamento', 'evasão']
			})
		];
		renderPage(SearchGlossaryPage, { me: makeMe() });
		await screen.findByText('cancelamento, evasão');
		const box = screen.getByLabelText('Search the glossary');

		await fireEvent.input(box, { target: { value: 'EVASAO' } });
		expect(screen.getByText('cancelamento, evasão')).toBeTruthy();
		expect(screen.queryByText('faturamento, revenue')).toBeNull();

		await fireEvent.input(box, { target: { value: 'revenue' } });
		expect(screen.getByText('faturamento, revenue')).toBeTruthy();
		expect(screen.queryByText('cancelamento, evasão')).toBeNull();

		await fireEvent.input(box, { target: { value: 'zzz' } });
		expect(screen.getByText('No entry matches')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Clear search' }));
		expect(screen.getByText('cancelamento, evasão')).toBeTruthy();
		expect(screen.getByText('faturamento, revenue')).toBeTruthy();
	});
});
