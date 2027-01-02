import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { HttpResponse, http as mswHttp } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../test/server';
import { toasts } from '#lib/ui/toasts.svelte.js';
import ColumnTagsEditor from './ColumnTagsEditor.svelte';

const CATALOG = '00000000-0000-0000-0000-0000000000c1';

function renderEditor(
	overrides: {
		column?: { name: string; tags: string[]; tagsError?: string | null };
		knownTags?: string[];
		onSaved?: () => void;
		onReload?: () => Promise<{ tags: string[]; tagsError: string | null } | null>;
	} = {}
) {
	const props = {
		open: true,
		catalogId: CATALOG,
		schema: 'sales',
		table: 'customers',
		column: overrides.column ?? { name: 'email', tags: ['pii'] },
		knownTags: overrides.knownTags ?? ['pii', 'contact'],
		onSaved: overrides.onSaved ?? vi.fn(),
		onReload: overrides.onReload
	};
	return { ...render(ColumnTagsEditor, { props }), props };
}

async function addTag(value: string) {
	const input = screen.getByLabelText('Add a tag');
	await fireEvent.input(input, { target: { value } });
	await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
}

describe('ColumnTagsEditor', () => {
	beforeEach(() => {
		server.resetHandlers();
		for (const item of toasts.items) toasts.dismiss(item.id);
	});

	it('adds tags from the input and the known suggestions, and saves with based_on', async () => {
		let body: unknown = null;
		server.use(
			http.put(
				'/catalogs/{id}/tables/{schema}/{table}/column-tags',
				async ({ request, response }) => {
					body = await request.json();
					return response(200).json({
						columns: [{ name: 'email', tags: ['contact', 'pii', 'region'] }]
					});
				}
			)
		);
		const onSaved = vi.fn();
		renderEditor({ onSaved });

		// The suggestion already on the column is not offered again.
		expect(screen.getByRole('button', { name: 'Add tag contact' })).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Add tag pii' })).toBeNull();

		await addTag('region');
		await fireEvent.click(screen.getByRole('button', { name: 'Add tag contact' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(onSaved).toHaveBeenCalled());
		expect(body).toEqual({
			columns: [{ name: 'email', tags: ['contact', 'pii', 'region'], based_on: ['pii'] }]
		});
	});

	it('rejects a tag that is not a short lowercase name', async () => {
		renderEditor();

		await addTag('PII');

		expect((await screen.findByText(/starts with a lowercase letter/i)).textContent).toBeTruthy();
		expect(screen.queryByText('PII')).toBeNull();
		expect(screen.getByRole('button', { name: 'Remove tag pii' })).toBeTruthy();
	});

	it('asks before removing a tag and says it can show the column', async () => {
		let body: unknown = null;
		server.use(
			http.put(
				'/catalogs/{id}/tables/{schema}/{table}/column-tags',
				async ({ request, response }) => {
					body = await request.json();
					return response(200).json({ columns: [{ name: 'email', tags: [] }] });
				}
			)
		);
		const onSaved = vi.fn();
		renderEditor({ onSaved });

		expect(screen.getByText(/can show the column/i)).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Remove tag pii' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		expect(await screen.findByText('Remove tags from email')).toBeTruthy();
		const confirm = screen.getByRole('button', { name: 'Remove tags' });
		expect(body).toBeNull();
		await fireEvent.click(confirm);

		await waitFor(() => expect(onSaved).toHaveBeenCalled());
		expect(body).toEqual({ columns: [{ name: 'email', tags: [], based_on: ['pii'] }] });
	});

	it('on a concurrent change, shows the conflict and reads the tags again', async () => {
		server.use(
			http.put('/catalogs/{id}/tables/{schema}/{table}/column-tags', ({ response }) =>
				response(409).json({ code: 'concurrent_change', message: 'changed' })
			)
		);
		const onReload = vi.fn(async () => ({ tags: ['email', 'pii'], tagsError: null }));
		renderEditor({ onReload });

		await addTag('region');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		expect(await screen.findByText('The resource changed since you loaded it.')).toBeTruthy();
		// Save stays disabled until the tags are read again.
		expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true);
		await fireEvent.click(screen.getByRole('button', { name: 'Read again' }));

		await waitFor(() => expect(onReload).toHaveBeenCalled());
		expect(await screen.findByRole('button', { name: 'Remove tag email' })).toBeTruthy();
		expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true);
	});

	it('keeps Read again available when a reread fails, and clears it when it succeeds', async () => {
		server.use(
			http.put('/catalogs/{id}/tables/{schema}/{table}/column-tags', ({ response }) =>
				response(409).json({ code: 'concurrent_change', message: 'changed' })
			)
		);
		const onReload = vi
			.fn(async () => ({ tags: ['contact'], tagsError: null as string | null }))
			.mockRejectedValueOnce(new Error('network'));
		renderEditor({ onReload });

		await addTag('region');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await fireEvent.click(await screen.findByRole('button', { name: 'Read again' }));

		await waitFor(() => expect(onReload).toHaveBeenCalledTimes(1));
		// The failed reread shows its error but keeps the action.
		expect(await screen.findByRole('button', { name: 'Read again' })).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Read again' }));

		await waitFor(() => expect(onReload).toHaveBeenCalledTimes(2));
		expect(await screen.findByRole('button', { name: 'Remove tag contact' })).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Read again' })).toBeNull();
	});

	it('captures onSaved when the save starts', async () => {
		let release: (response: Response) => void = () => {};
		const gate = new Promise<Response>((resolve) => (release = resolve));
		server.use(
			mswHttp.put('/api/v1/catalogs/:id/tables/:schema/:table/column-tags', async () => await gate)
		);
		const first = vi.fn();
		const second = vi.fn();
		const view = renderEditor({ onSaved: first });

		await addTag('contact');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await view.rerender({ ...view.props, onSaved: second });
		release(
			HttpResponse.json({ columns: [{ name: 'email', tags: ['contact', 'pii'] }] }, { status: 200 })
		);

		await waitFor(() => expect(first).toHaveBeenCalled());
		expect(second).not.toHaveBeenCalled();
	});

	it('repairs a column whose stored tags cannot be read, without based_on', async () => {
		let body: unknown = null;
		server.use(
			http.put(
				'/catalogs/{id}/tables/{schema}/{table}/column-tags',
				async ({ request, response }) => {
					body = await request.json();
					return response(200).json({ columns: [{ name: 'email', tags: [] }] });
				}
			)
		);
		const onSaved = vi.fn();
		renderEditor({
			column: { name: 'email', tags: [], tagsError: 'tag "PII" is not a short lowercase name' },
			onSaved
		});

		expect(screen.getByText(/The stored value cannot be read/i)).toBeTruthy();
		expect(screen.getByText(/tag "PII" is not/i)).toBeTruthy();
		const save = screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement;
		expect(save.disabled).toBe(false);
		await fireEvent.click(save);

		expect(await screen.findByText('Replace the tags of email?')).toBeTruthy();
		const confirm = screen.getByRole('dialog', { name: 'Replace the tags of email?' });
		expect(within(confirm).getByText(/column will have no tags/i)).toBeTruthy();
		expect(within(confirm).getByText(/can show the column/i)).toBeTruthy();
		expect(body).toBeNull();
		await fireEvent.click(within(confirm).getByRole('button', { name: 'Replace tags' }));
		await waitFor(() => expect(onSaved).toHaveBeenCalled());
		expect(body).toEqual({ columns: [{ name: 'email', tags: [] }] });
	});

	it('lists the tags a repair leaves on the column', async () => {
		let body: unknown = null;
		server.use(
			http.put(
				'/catalogs/{id}/tables/{schema}/{table}/column-tags',
				async ({ request, response }) => {
					body = await request.json();
					return response(200).json({ columns: [{ name: 'email', tags: ['pii'] }] });
				}
			)
		);
		const onSaved = vi.fn();
		renderEditor({
			column: { name: 'email', tags: [], tagsError: 'tag "PII" is not a short lowercase name' },
			onSaved
		});

		await addTag('pii');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		const confirm = await screen.findByRole('dialog', { name: 'Replace the tags of email?' });
		expect(within(confirm).getByText(/gives the column these tags: pii/i)).toBeTruthy();
		expect(within(confirm).getByText(/can show the column/i)).toBeTruthy();
		await fireEvent.click(within(confirm).getByRole('button', { name: 'Replace tags' }));

		await waitFor(() => expect(onSaved).toHaveBeenCalled());
		expect(body).toEqual({ columns: [{ name: 'email', tags: ['pii'] }] });
	});

	it('does not ask to discard an unreadable column that was left untouched', async () => {
		renderEditor({
			column: { name: 'email', tags: [], tagsError: 'tag "PII" is not a short lowercase name' }
		});

		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));

		expect(screen.queryByText('Discard unsaved changes?')).toBeNull();
		expect(screen.queryByRole('dialog', { name: 'Tags of email' })).toBeNull();
	});

	it('keeps the dialog open while a save is in flight and shows the refusal', async () => {
		let release: (response: Response) => void = () => {};
		const gate = new Promise<Response>((resolve) => (release = resolve));
		server.use(
			mswHttp.put('/api/v1/catalogs/:id/tables/:schema/:table/column-tags', async () => await gate)
		);
		renderEditor();

		await addTag('contact');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		const close = screen.getByRole('button', { name: 'Close' }) as HTMLButtonElement;
		expect(close.disabled).toBe(true);
		await fireEvent.click(close);
		const dialog = screen.getByRole('dialog', { name: 'Tags of email' }) as HTMLDialogElement;
		// A native close (Chromium's repeated Esc) reopens while the request runs.
		dialog.close();
		expect(dialog.hasAttribute('open')).toBe(true);

		release(
			HttpResponse.json(
				{ code: 'catalog_refused', message: 'the catalog refused the request' },
				{ status: 403 }
			)
		);
		expect(await screen.findByText('The catalog refused the change')).toBeTruthy();
	});

	it('says the catalog refused the change for its own refusal code', async () => {
		server.use(
			http.put('/catalogs/{id}/tables/{schema}/{table}/column-tags', ({ response }) =>
				response(422).json({
					code: 'catalog_refused',
					message: 'the catalog refused the change',
					errors: []
				})
			)
		);
		renderEditor();

		await addTag('contact');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		expect(await screen.findByText('The catalog refused the change')).toBeTruthy();
		expect(screen.getByText(/did not accept the request or the change/i)).toBeTruthy();
		expect(screen.queryByText(/Fix the highlighted fields/i)).toBeNull();
	});

	it('keeps a refusal by Baleia distinct from a refusal by the catalog', async () => {
		server.use(
			http.put('/catalogs/{id}/tables/{schema}/{table}/column-tags', ({ response }) =>
				response(403).json({
					code: 'forbidden',
					message:
						"only the owner of the catalog's connection or an admin may manage its data policies"
				})
			)
		);
		renderEditor();

		await addTag('contact');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		expect(await screen.findByText('Not allowed')).toBeTruthy();
		expect(screen.queryByText('The catalog refused the change')).toBeNull();
	});

	it('shows a toast when the dialog closed before a failed save answered', async () => {
		let release: (response: Response) => void = () => {};
		const gate = new Promise<Response>((resolve) => (release = resolve));
		server.use(
			mswHttp.put('/api/v1/catalogs/:id/tables/:schema/:table/column-tags', async () => await gate)
		);
		const view = renderEditor();
		const before = toasts.items.length;

		await addTag('contact');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		// The parent closes the editor (a table change) while the request runs.
		await view.rerender({ ...view.props, open: false });
		release(
			HttpResponse.json(
				{ code: 'catalog_refused', message: 'the catalog refused the request' },
				{ status: 403 }
			)
		);

		await waitFor(() =>
			expect(toasts.items.slice(before).some((item) => item.tone === 'error')).toBe(true)
		);
	});

	it('shows a message when the error response has no body', async () => {
		server.use(
			mswHttp.put(
				'/api/v1/catalogs/:id/tables/:schema/:table/column-tags',
				() => new HttpResponse(null, { status: 502 })
			)
		);
		renderEditor();

		await addTag('contact');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		expect(await screen.findByText('Service unavailable')).toBeTruthy();
	});

	it('words data_policies_unsupported for tags in this editor', async () => {
		server.use(
			http.put('/catalogs/{id}/tables/{schema}/{table}/column-tags', ({ response }) =>
				response(409).json({
					code: 'data_policies_unsupported',
					message: 'this connection authorizes each user; writing tags on it is not supported yet'
				})
			)
		);
		renderEditor();

		await addTag('contact');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		expect(await screen.findByText('Tags cannot be written on this connection')).toBeTruthy();
	});

	it('says when the column is gone after a conflict and disables Save', async () => {
		server.use(
			http.put('/catalogs/{id}/tables/{schema}/{table}/column-tags', ({ response }) =>
				response(409).json({ code: 'concurrent_change', message: 'changed' })
			)
		);
		const onReload = vi.fn(async () => null);
		renderEditor({ onReload });

		await addTag('region');
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));
		await fireEvent.click(await screen.findByRole('button', { name: 'Read again' }));

		expect(await screen.findByText(/no longer in the table/i)).toBeTruthy();
		expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true);
	});
});
