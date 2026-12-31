import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { components } from '#lib/api/schema.js';
import { clearEnginesCache } from '#lib/engines/client.js';
import { clearMetadataCache } from '#lib/metadata/client.js';
import { editor } from '#lib/stores/editor.svelte.js';
import { catalogAccessStore } from '#lib/stores/catalogAccess.svelte.js';
import { workspaceStore } from '#lib/stores/workspace.svelte.js';
import { http, server } from '../../test/server';
import { makeEngine, makeWorkspace, makeWorkspaceTarget } from '../../test/factories';
import QueryEditor from './QueryEditor.svelte';

vi.mock('#lib/workbench/drafts.js', async (importOriginal) => ({
	...(await importOriginal<typeof import('#lib/workbench/drafts.js')>()),
	loadDrafts: vi.fn(async () => []),
	saveDrafts: vi.fn(async () => {}),
	clearDrafts: vi.fn(async () => {})
}));

type Target = components['schemas']['WorkspaceTarget'];
type Readiness = components['schemas']['EngineReadiness'];
type Withheld = components['schemas']['WithheldCatalog'];

const WS = '00000000-0000-0000-0000-000000000001';
const SQE = '00000000-0000-0000-0000-0000000000e1';
const TRINO = '00000000-0000-0000-0000-0000000000e2';
const SALES = '00000000-0000-0000-0000-0000000000c1';

function target(n: number, overrides: Partial<Target> = {}): Target {
	return makeWorkspaceTarget({
		binding_id: `00000000-0000-0000-0000-00000000b00${n}`,
		catalog_id: `00000000-0000-0000-0000-00000000a00${n}`,
		catalog_name: `cat${n}`,
		engine_id: SQE,
		engine_name: 'lake',
		engine_kind: 'sqe',
		...overrides
	});
}

const onTrino = (n: number, overrides: Partial<Target> = {}) =>
	target(n, {
		engine_id: TRINO,
		engine_name: 'warehouse',
		engine_kind: 'trino',
		...overrides
	});

const withheldSales: Withheld = {
	binding_id: '00000000-0000-0000-0000-00000000b009',
	catalog_id: SALES,
	catalog_name: 'sales',
	engine_id: SQE,
	engine_name: 'lake'
};

/** The workbench, and how many times each engine was asked about. */
function serve({
	targets = [target(1)],
	readiness = { state: 'ready' } as Readiness,
	withheld = [] as Withheld[],
	viewable = false
} = {}) {
	const asked: string[] = [];
	server.use(
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace({ id: WS })])),
		http.get('/workspaces/{id}/targets', ({ response }) => response(200).json(targets)),
		http.get('/workspaces/{id}/withheld-catalogs', ({ response }) => response(200).json(withheld)),
		http.get('/workspaces/{id}/engines', ({ response }) =>
			response(200).json([
				{ id: SQE, name: 'lake', kind: 'sqe', identity_mode: 'per_user' },
				{ id: TRINO, name: 'warehouse', kind: 'trino', identity_mode: 'connection' }
			])
		),
		// Only the engines the user may open.
		http.get('/engines', ({ response }) =>
			response(200).json(viewable ? [makeEngine({ id: SQE })] : [])
		),
		http.get('/engines/{id}/readiness', ({ params, response }) => {
			asked.push(String(params.id));
			return response(200).json(readiness);
		})
	);
	return asked;
}

const select = (label: string) => screen.getByLabelText(label) as HTMLSelectElement;
const shown = () =>
	screen
		.queryAllByRole('status')
		.map((node) => node.textContent?.replace(/\s+/g, ' ').trim())
		.filter(Boolean)
		.join(' | ');

async function open() {
	render(QueryEditor);
	await waitFor(() => expect(select('Engine').value).not.toBe(''));
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 50));

describe('QueryEditor notices', () => {
	beforeEach(() => {
		clearEnginesCache();
		clearMetadataCache();
		localStorage.clear();
		editor.resetTabs();
	});

	it.each([
		['user_sign_in_required', 'Identity-provider account required.'],
		['user_token_expired', 'Sign in again.'],
		['user_token_client_mismatch', 'Token issued to another application.'],
		['user_token_unsupported', 'Token format not supported.']
	] as const)('says why the user cannot use the only engine: %s', async (code, title) => {
		serve({ readiness: { state: 'not_checked', code } });
		await open();

		expect(await screen.findByText(title)).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Check again' })).toBeNull();
		expect(screen.queryByRole('button', { name: /Run/ })?.hasAttribute('disabled')).toBe(false);
	});

	it.each([false, true])(
		'says nobody can use a blocked engine, with a link to who may view it: %s',
		async (viewable) => {
			serve({ readiness: { state: 'blocked' }, viewable });
			await open();

			expect(await screen.findByText(/Nobody can use engine lake right now/)).toBeTruthy();
			expect(screen.queryByText(/binding/)).toBeNull();
			await settle();
			const link = screen.queryByRole('link', { name: 'Open engine' });
			expect(link?.getAttribute('href') ?? null).toBe(viewable ? `/engines/${SQE}` : null);
		}
	);

	it.each([
		['unreachable', 'Baleia could not reach engine lake.'],
		['timeout', 'Engine lake did not answer in time.'],
		['refused', 'Engine lake did not accept the check of your account.']
	] as const)('offers to check again: %s', async (code, text) => {
		serve({ readiness: { state: 'not_checked', code } });
		await open();
		expect(await screen.findByText(text)).toBeTruthy();

		const asked = serve();
		await fireEvent.click(screen.getByRole('button', { name: 'Check again' }));
		await waitFor(() => expect(screen.queryByText(text)).toBeNull());
		expect(asked).toEqual([SQE]);
	});

	it('says nothing when there is no catalog to check with', async () => {
		const asked = serve({ readiness: { state: 'not_checked', code: 'no_catalog' } });
		await open();
		await waitFor(() => expect(asked).toHaveLength(1));
		await settle();

		expect(shown()).toBe('');
	});

	it('asks once per engine, whatever the tab', async () => {
		const asked = serve({
			targets: [target(1), target(2), onTrino(3)],
			readiness: { state: 'blocked' }
		});
		await open();
		expect(await screen.findByText(/Nobody can use/)).toBeTruthy();
		const first = editor.activeId;

		editor.addTab({ bindingId: target(2).binding_id });
		await settle();
		editor.addTab({ bindingId: onTrino(3).binding_id });
		await waitFor(() => expect(screen.queryByText(/Nobody can use/)).toBeNull());
		await fireEvent.click(screen.getByRole('tab', { name: new RegExp(editor.tabs[0].name) }));
		expect(editor.activeId).toBe(first);
		expect(await screen.findByText(/Nobody can use/)).toBeTruthy();
		await settle();

		expect(asked).toEqual([SQE]);
	});

	it('asks nothing and shows nothing for another engine', async () => {
		const asked = serve({ targets: [onTrino(1)], readiness: { state: 'blocked' } });
		await open();
		await settle();

		expect(asked).toEqual([]);
		expect(shown()).toBe('');
		expect(screen.queryByText(/left out/)).toBeNull();
	});

	it('says why the target of a saved query is not there, on its own tab only', async () => {
		serve({
			targets: [onTrino(1), onTrino(2, { catalog_id: SALES, catalog_name: 'sales' })],
			withheld: [withheldSales]
		});
		await open();
		const why =
			'Catalog sales is not on engine lake: it, or a catalog on the same warehouse, has data policies that the engine does not apply, or they could not be read. Use it on warehouse.';

		editor.addTab({
			savedId: 'q1',
			bindingId: withheldSales.binding_id,
			savedBindingId: withheldSales.binding_id
		});
		await waitFor(() => expect(shown()).toBe(why));
		expect(screen.queryByText(/Saved target is not available/)).toBeNull();
		expect(screen.getByText('1 catalog left out')).toBeTruthy();
		expect(screen.getByRole('listitem').textContent).toBe(why);

		const saved = editor.activeId;
		editor.addTab();
		await waitFor(() => expect(editor.activeId).not.toBe(saved));
		await waitFor(() => expect(shown()).toBe(''));

		await fireEvent.click(screen.getByRole('tab', { name: new RegExp(editor.tabs[1].name) }));
		await waitFor(() => expect(shown()).toBe(why));
		await fireEvent.change(select('Catalog'), { target: { value: onTrino(2).binding_id } });
		await waitFor(() => expect(shown()).toBe(''));
	});

	it('names no engine that the workspace cannot run the catalog on', async () => {
		// One catalog, left out of two engines.
		serve({ targets: [], withheld: [withheldSales, { ...withheldSales, binding_id: 'x' }] });
		editor.setTarget(editor.activeId, withheldSales.binding_id, '');
		render(QueryEditor);

		expect(await screen.findByText('1 catalog left out')).toBeTruthy();
		expect(screen.getAllByRole('listitem')).toHaveLength(2);
		await waitFor(() =>
			expect(shown()).toBe(
				'Catalog sales is not on engine lake: it, or a catalog on the same warehouse, has data policies that the engine does not apply, or they could not be read.'
			)
		);
	});

	it('keeps the general text for a saved target that is gone for another reason', async () => {
		serve({ targets: [onTrino(1), target(2)] });
		await open();

		editor.addTab({ bindingId: 'gone', savedBindingId: 'gone' });
		expect(await screen.findByText(/Saved target is not available/)).toBeTruthy();
		await fireEvent.change(select('Engine'), { target: { value: SQE } });
		await waitFor(() => expect(shown()).toBe(''));
	});

	it('stops saying it once the saved target is back', async () => {
		serve({ targets: [onTrino(1)] });
		await open();
		editor.addTab({ bindingId: target(2).binding_id, savedBindingId: target(2).binding_id });
		expect(await screen.findByText(/Saved target is not available/)).toBeTruthy();

		serve({ targets: [onTrino(1), target(2)] });
		catalogAccessStore.changed();
		await waitFor(() => expect(shown()).toBe(''));
	});

	it('says when it cannot read what is left out, and tries again', async () => {
		serve();
		server.use(
			http.get('/workspaces/{id}/withheld-catalogs', () =>
				HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
			)
		);
		await open();
		expect(await screen.findByText(/Could not check which catalogs are left out/)).toBeTruthy();
		expect(select('Catalog').value).toBe(target(1).binding_id);

		serve({ withheld: [withheldSales] });
		await fireEvent.click(screen.getByRole('button', { name: /Retry|Try again/ }));
		expect(await screen.findByText('1 catalog left out')).toBeTruthy();
		expect(screen.queryByText(/Could not check which catalogs/)).toBeNull();
	});

	it('says when the engine could not be asked about, and asks again', async () => {
		serve();
		server.use(
			http.get('/engines/{id}/readiness', () =>
				HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
			)
		);
		await open();
		const text = 'Could not check whether you can use engine lake.';
		expect(await screen.findByText(text)).toBeTruthy();

		const asked = serve();
		await fireEvent.click(screen.getByRole('button', { name: 'Check again' }));
		await waitFor(() => expect(screen.queryByText(text)).toBeNull());
		expect(asked).toEqual([SQE]);
	});

	it('still says that an engine is blocked when the engines cannot be listed', async () => {
		serve({ readiness: { state: 'blocked' } });
		server.use(
			http.get('/engines', () =>
				HttpResponse.json({ code: 'internal', message: 'boom' }, { status: 500 })
			)
		);
		await open();
		expect(await screen.findByText(/Nobody can use engine lake/)).toBeTruthy();
		await settle();
		expect(screen.queryByText(/Could not check/)).toBeNull();
	});

	it('forgets what a tab lost when the workspace changes', async () => {
		serve({ targets: [onTrino(1)] });
		const other = makeWorkspace({ id: '00000000-0000-0000-0000-000000000002', name: 'other' });
		await open();
		editor.setTarget(editor.activeId, 'gone', '');
		editor.activeTab.savedBindingId = 'gone';
		editor.addTab({ bindingId: onTrino(1).binding_id });
		editor.activate(editor.tabs[0].id);
		expect(await screen.findByText(/Saved target is not available/)).toBeTruthy();

		workspaceStore.select(other);
		await waitFor(() => expect(shown()).toBe(''));
	});
});
