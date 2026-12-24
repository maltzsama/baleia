import { fireEvent, screen, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it } from 'vitest';
import type { components } from '#lib/api/schema.js';
import { http, server } from '../../../../test/server';
import { makeEngine, makeMe } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import WorkloadPage from './+page.svelte';

type WorkloadRule = components['schemas']['WorkloadRule'];
type EngineQueues = components['schemas']['EngineQueues'];

const ENGINE = '00000000-0000-0000-0000-000000000004';

const ruleA: WorkloadRule = {
	id: '00000000-0000-0000-0000-0000000000a1',
	position: 1,
	enabled: true,
	match: { origin: 'retriever' },
	class: 'background',
	max_class: null,
	weight: 2,
	created_at: '2026-01-01T00:00:00Z',
	updated_at: '2026-01-01T00:00:00Z'
};

const ruleB: WorkloadRule = {
	id: '00000000-0000-0000-0000-0000000000b2',
	position: 2,
	enabled: true,
	match: {},
	class: 'interactive',
	max_class: null,
	weight: 1,
	created_at: '2026-01-01T00:00:00Z',
	updated_at: '2026-01-01T00:00:00Z'
};

function makeQueues(overrides: Partial<components['schemas']['EngineQueue']> = {}): EngineQueues {
	return {
		engine_id: ENGINE,
		max_running_total: null,
		classes: [
			{
				class: 'interactive',
				max_running: 20,
				max_queued: 200,
				queue_timeout_ms: 300000,
				runtime_timeout_ms: 300000,
				running: 1,
				queued: 0,
				oldest_wait_ms: null,
				...overrides
			},
			{
				class: 'heavy',
				max_running: 3,
				max_queued: 50,
				queue_timeout_ms: 1800000,
				runtime_timeout_ms: 1800000,
				running: 0,
				queued: 0,
				oldest_wait_ms: null
			},
			{
				class: 'background',
				max_running: 2,
				max_queued: 100,
				queue_timeout_ms: 86400000,
				runtime_timeout_ms: 86400000,
				running: 0,
				queued: 0,
				oldest_wait_ms: null
			}
		]
	};
}

describe('settings workload page', () => {
	beforeEach(() => {
		localStorage.clear();
		window.history.replaceState(null, '', '/settings/workload');
	});

	it('renders the capacities, the rules and the live queue', async () => {
		server.use(
			http.get('/engines', ({ response }) => response(200).json([makeEngine({ id: ENGINE })])),
			http.get('/workload-rules', ({ response }) => response(200).json([ruleA, ruleB])),
			http.get('/engines/{id}/queues', ({ response }) => response(200).json(makeQueues()))
		);
		const me = makeMe();
		me.global_actions = [...(me.global_actions ?? []), 'manage_workload'];
		renderPage(WorkloadPage, { me, url: '/settings/workload' });

		expect(await screen.findByText('Interactive')).toBeTruthy();
		const maxRunning = (await screen.findByLabelText(
			'Max running Interactive'
		)) as HTMLInputElement;
		expect(maxRunning.value).toBe('20');
		expect(screen.getByText(/Origin: Retriever/)).toBeTruthy();
		expect(screen.getAllByText('Background').length).toBeGreaterThan(0);
	});

	it('reorders a rule by patching the new positions', async () => {
		const patches: { id: string; body: Record<string, unknown> }[] = [];
		server.use(
			http.get('/engines', ({ response }) => response(200).json([makeEngine({ id: ENGINE })])),
			http.get('/workload-rules', ({ response }) => response(200).json([ruleA, ruleB])),
			http.get('/engines/{id}/queues', ({ response }) => response(200).json(makeQueues())),
			http.patch('/workload-rules/{rule_id}', async ({ params, request, response }) => {
				const body = (await request.json()) as Record<string, unknown>;
				patches.push({ id: params.rule_id, body });
				const rule = params.rule_id === ruleA.id ? ruleA : ruleB;
				return response(200).json({ ...rule, ...body });
			})
		);
		const me = makeMe();
		me.global_actions = [...(me.global_actions ?? []), 'manage_workload'];
		renderPage(WorkloadPage, { me, url: '/settings/workload' });

		const down = await screen.findAllByRole('button', { name: 'Move down' });
		await fireEvent.click(down[0]);

		await waitFor(() => expect(patches.length).toBeGreaterThanOrEqual(2));
		expect(patches).toContainEqual({
			id: ruleA.id,
			body: expect.objectContaining({ position: 2 })
		});
		expect(patches).toContainEqual({
			id: ruleB.id,
			body: expect.objectContaining({ position: 1 })
		});
	});

	it('asks before closing a class that still has queued runs', async () => {
		let saved = 0;
		server.use(
			http.get('/engines', ({ response }) => response(200).json([makeEngine({ id: ENGINE })])),
			http.get('/workload-rules', ({ response }) => response(200).json([])),
			http.get('/engines/{id}/queues', ({ response }) =>
				response(200).json(makeQueues({ queued: 2 }))
			),
			http.put('/engines/{id}/queues', ({ response }) => {
				saved++;
				return response(200).json(makeQueues());
			})
		);
		const me = makeMe();
		me.global_actions = [...(me.global_actions ?? []), 'manage_workload'];
		renderPage(WorkloadPage, { me, url: '/settings/workload' });

		const maxRunning = await screen.findByLabelText('Max running Interactive');
		await fireEvent.input(maxRunning, { target: { value: '0' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save capacities' }));

		expect(
			await screen.findByText(/Closing it \(max running 0\) leaves them waiting/)
		).toBeTruthy();
		expect(saved).toBe(0);
	});
});

describe('Trino resource-group handover (#635)', () => {
	async function saveFor(
		kind: string,
		stored = false,
		beforeSave: () => Promise<void> = async () => {}
	): Promise<Record<string, unknown>> {
		let body: Record<string, unknown> = {};
		server.use(
			http.get('/engines', ({ response }) =>
				response(200).json([makeEngine({ id: ENGINE, kind })])
			),
			http.get('/workload-rules', ({ response }) => response(200).json([])),
			http.get('/engines/{id}/queues', ({ response }) =>
				response(200).json({ ...makeQueues(), trino_resource_groups_enabled: stored })
			),
			http.put('/engines/{id}/queues', async ({ request, response }) => {
				body = (await request.json()) as Record<string, unknown>;
				return response(200).json(makeQueues());
			})
		);
		const me = makeMe();
		me.global_actions = [...(me.global_actions ?? []), 'manage_workload'];
		renderPage(WorkloadPage, { me, url: '/settings/workload' });

		await screen.findByLabelText('Max running Interactive');
		await beforeSave();
		await fireEvent.click(screen.getByRole('button', { name: 'Save capacities' }));
		await waitFor(() => expect(body.classes).toBeTruthy());
		return body;
	}

	it('offers and sends the switch for a Trino engine', async () => {
		const body = await saveFor('trino');
		expect(screen.getByRole('checkbox', { name: /resource groups/i })).toBeTruthy();
		expect(body.trino_resource_groups_enabled).toBe(false);
	});

	it('lets another engine turn off a switch stored on', async () => {
		const body = await saveFor('postgresql', true, async () => {
			const checkbox = await screen.findByRole('checkbox', { name: /resource groups/i });
			expect((checkbox as HTMLInputElement).checked).toBe(true);
			await fireEvent.click(checkbox);
		});
		expect(body.trino_resource_groups_enabled).toBe(false);
	});

	it('hides and omits the switch for any other engine', async () => {
		const body = await saveFor('postgresql');
		expect(screen.queryByRole('checkbox', { name: /resource groups/i })).toBeNull();
		expect('trino_resource_groups_enabled' in body).toBe(false);
	});
});

it('shows an error when the queues cannot be loaded', async () => {
	server.use(
		http.get('/engines', ({ response }) => response(200).json([makeEngine({ id: ENGINE })])),
		http.get('/workload-rules', ({ response }) => response(200).json([])),
		http.get('/engines/{id}/queues', ({ response }) =>
			response(403).json({ code: 'forbidden', message: 'not allowed' })
		)
	);
	const me = makeMe();
	me.global_actions = [...(me.global_actions ?? []), 'manage_workload'];
	renderPage(WorkloadPage, { me, url: '/settings/workload' });

	expect(await screen.findByText('Could not load the workload settings')).toBeTruthy();
});

// #1228: the statement limits are typed into number inputs and saved.
describe('workload rule form (#1228)', () => {
	let created: Record<string, unknown>[];
	let updated: Record<string, unknown>[];

	function arrange(rules: WorkloadRule[] = [ruleB]) {
		created = [];
		updated = [];
		server.use(
			http.get('/engines', ({ response }) => response(200).json([makeEngine({ id: ENGINE })])),
			http.get('/workload-rules', ({ response }) => response(200).json(rules)),
			http.get('/engines/{id}/queues', ({ response }) => response(200).json(makeQueues())),
			http.post('/workload-rules', async ({ request, response }) => {
				const body = (await request.json()) as Record<string, unknown>;
				created.push(body);
				return response(201).json({ ...ruleB, ...body } as WorkloadRule);
			}),
			http.patch('/workload-rules/{rule_id}', async ({ request, response }) => {
				const body = (await request.json()) as Record<string, unknown>;
				updated.push(body);
				return response(200).json({ ...rules[0], ...body } as WorkloadRule);
			})
		);
		const me = makeMe();
		me.global_actions = [...(me.global_actions ?? []), 'manage_workload'];
		renderPage(WorkloadPage, { me, url: '/settings/workload' });
	}

	async function openAdd() {
		await fireEvent.click(await screen.findByRole('button', { name: 'Add rule' }));
		return screen.findByRole('dialog');
	}

	async function type(dialog: HTMLElement, label: string, value: string) {
		await fireEvent.input(within(dialog).getByLabelText(label), { target: { value } });
	}

	beforeEach(() => {
		localStorage.clear();
		window.history.replaceState(null, '', '/settings/workload');
	});

	it('saves a rule with both limits typed into the inputs', async () => {
		arrange();
		const dialog = await openAdd();
		await type(dialog, 'Min statements', '2');
		await type(dialog, 'Max statements', '5');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(created).toHaveLength(1));
		expect(created[0].match).toEqual({ min_statements: 2, max_statements: 5 });
	});

	it('saves with only one limit, or neither', async () => {
		arrange();
		let dialog = await openAdd();
		await type(dialog, 'Max statements', '7');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(created).toHaveLength(1));
		expect(created[0].match).toEqual({ max_statements: 7 });

		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		dialog = await openAdd();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(created).toHaveLength(2));
		expect(created[1].match).toEqual({});
	});

	it('drops a limit that was cleared while editing', async () => {
		const rule = { ...ruleB, match: { min_statements: 2, max_statements: 5 } };
		arrange([rule]);
		await fireEvent.click(await screen.findByRole('button', { name: 'Edit rule' }));
		const dialog = await screen.findByRole('dialog');
		expect((within(dialog).getByLabelText('Min statements') as HTMLInputElement).value).toBe('2');
		await type(dialog, 'Min statements', '');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(updated).toHaveLength(1));
		expect(updated[0].match).toEqual({ max_statements: 5 });
	});

	it('shows a field error for an invalid limit and sends nothing', async () => {
		arrange();
		const dialog = await openAdd();
		await type(dialog, 'Min statements', '0');
		await type(dialog, 'Max statements', '2.5');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		expect(
			await within(dialog).findAllByText('Enter a whole number of 1 or more, or leave it empty.')
		).toHaveLength(2);
		expect(
			within(dialog)
				.getAllByRole('alert')
				.some((alert) => alert.textContent?.includes('Fix the highlighted fields'))
		).toBe(true);
		expect(created).toHaveLength(0);
	});

	it('shows a field error when the minimum is above the maximum', async () => {
		arrange();
		const dialog = await openAdd();
		await type(dialog, 'Min statements', '9');
		await type(dialog, 'Max statements', '3');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		expect(
			await within(dialog).findByText('The minimum cannot be above the maximum.')
		).toBeTruthy();
		expect(created).toHaveLength(0);
	});

	it('explains a weight below 1', async () => {
		arrange();
		const dialog = await openAdd();
		await type(dialog, 'Weight', '0');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		expect(await within(dialog).findByText('Enter a whole number of 1 or more.')).toBeTruthy();
		expect(created).toHaveLength(0);
	});

	it('does not read an incomplete number as a cleared limit', async () => {
		const rule = { ...ruleB, match: { min_statements: 2, max_statements: 5 } };
		arrange([rule]);
		await fireEvent.click(await screen.findByRole('button', { name: 'Edit rule' }));
		const dialog = await screen.findByRole('dialog');
		const min = within(dialog).getByLabelText('Min statements') as HTMLInputElement;
		// The browser reports text such as "1e" as blank with badInput set.
		Object.defineProperty(min, 'validity', { value: { badInput: true }, configurable: true });
		await fireEvent.input(min, { target: { value: '' } });
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		expect(
			await within(dialog).findByText('Enter a whole number of 1 or more, or leave it empty.')
		).toBeTruthy();
		expect(updated).toHaveLength(0);

		// Deliberately clearing it still saves without that bound.
		Object.defineProperty(min, 'validity', { value: { badInput: false }, configurable: true });
		await fireEvent.input(min, { target: { value: '' } });
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(updated).toHaveLength(1));
		expect(updated[0].match).toEqual({ max_statements: 5 });
	});

	it('opens Add rule without the errors of an earlier attempt', async () => {
		arrange();
		let dialog = await openAdd();
		await type(dialog, 'Weight', '0');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));
		expect(await within(dialog).findByText('Enter a whole number of 1 or more.')).toBeTruthy();

		await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		dialog = await openAdd();
		expect((within(dialog).getByLabelText('Weight') as HTMLInputElement).value).toBe('1');
		expect(within(dialog).queryByText('Enter a whole number of 1 or more.')).toBeNull();
	});
});

// #1257: ids are picked by name, shown by name, and never dropped when gone.
describe('workload rule pickers (#1257)', () => {
	const TEAM = '00000000-0000-4000-8000-0000000000e1';
	const GONE_TEAM = '00000000-0000-4000-8000-0000000000e2';
	const USER = '00000000-0000-4000-8000-0000000000e3';

	type Row = { id: string; name: string; detail?: string };
	const directory: Record<string, Row[]> = {
		team: [{ id: TEAM, name: 'Data platform' }],
		user: [{ id: USER, name: 'Ada', detail: 'ada@example.test' }],
		engine: [{ id: ENGINE, name: 'Trino prod', detail: 'trino' }]
	};

	let created: Record<string, unknown>[];
	let updated: Record<string, unknown>[];
	let tested: Record<string, unknown>[];
	let askedKinds: string[];

	/** Serves the directory by kind; a kind in `failing` answers 403. */
	function arrange(rules: WorkloadRule[], failing: string[] = []) {
		created = [];
		updated = [];
		tested = [];
		askedKinds = [];
		server.use(
			http.get('/engines', ({ response }) => response(200).json([makeEngine({ id: ENGINE })])),
			http.get('/workload-rules', ({ response }) => response(200).json(rules)),
			http.get('/engines/{id}/queues', ({ response }) => response(200).json(makeQueues())),
			http.get('/lookup/resources', ({ request, response }) => {
				const url = new URL(request.url);
				const kind = url.searchParams.get('kind') ?? '';
				askedKinds.push(kind);
				if (failing.includes(kind)) return response(403).json({ code: 'forbidden', message: 'no' });
				const ids = url.searchParams.getAll('ids');
				const rows = (directory[kind] ?? []).filter((r) => !ids.length || ids.includes(r.id));
				return response(200).json({ data: rows });
			}),
			http.post('/workload-rules', async ({ request, response }) => {
				const body = (await request.json()) as Record<string, unknown>;
				created.push(body);
				return response(201).json({ ...ruleB, ...body } as WorkloadRule);
			}),
			http.patch('/workload-rules/{rule_id}', async ({ request, response }) => {
				const body = (await request.json()) as Record<string, unknown>;
				updated.push(body);
				return response(200).json({ ...rules[0], ...body } as WorkloadRule);
			}),
			http.post('/workload-rules:test', async ({ request, response }) => {
				tested.push((await request.json()) as Record<string, unknown>);
				return response(200).json({ class: 'heavy', reason: 'origin:editor', weight: 1 });
			})
		);
		const me = makeMe();
		me.global_actions = [...(me.global_actions ?? []), 'manage_workload'];
		renderPage(WorkloadPage, { me, url: '/settings/workload' });
	}

	async function pick(root: HTMLElement | typeof document.body, label: string, option: RegExp) {
		// The page also has an engine <select>, which is a combobox too: the picker is the text one.
		const box = within(root)
			.getAllByRole('combobox', { name: label })
			.find((el) => el.getAttribute('aria-autocomplete') === 'list')!;
		await fireEvent.focus(box);
		await fireEvent.click(await within(root).findByRole('option', { name: option }));
	}

	beforeEach(() => {
		localStorage.clear();
		window.history.replaceState(null, '', '/settings/workload');
	});

	it('shows the names a rule matches, and says an id that is gone is gone', async () => {
		arrange([
			{ ...ruleA, match: { team_id: TEAM, user_id: USER, role: 'admin' } },
			{ ...ruleB, match: { team_id: GONE_TEAM } }
		]);
		expect(await screen.findByText(/Team: Data platform/)).toBeTruthy();
		expect(screen.getByText(/User: Ada/)).toBeTruthy();
		expect(screen.getByText(/Role: Admin/)).toBeTruthy();
		expect(screen.getByText(/Team: No longer exists \(00000000\)/)).toBeTruthy();
		// One request per kind, not one per rule.
		expect(askedKinds.filter((k) => k === 'team')).toHaveLength(1);
	});

	it('shows the short id, not "gone", when the names could not be asked', async () => {
		arrange([{ ...ruleA, match: { team_id: TEAM } }], ['team']);
		expect(await screen.findByText(/Team: 00000000/)).toBeTruthy();
		expect(screen.queryByText(/No longer exists/)).toBeNull();
	});

	it('picks by name and sends the ids, with the role from a fixed list', async () => {
		arrange([ruleB]);
		await fireEvent.click(await screen.findByRole('button', { name: 'Add rule' }));
		const dialog = await screen.findByRole('dialog');
		await pick(dialog, 'Team', /Data platform/);
		await pick(dialog, 'User', /Ada/);
		await pick(dialog, 'Engine', /Trino prod/);
		const role = within(dialog).getByLabelText('Role') as HTMLSelectElement;
		expect([...role.options].map((o) => o.textContent)).toEqual(['All', 'Admin', 'Member']);
		await fireEvent.change(role, { target: { value: 'member' } });
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(created).toHaveLength(1));
		expect(created[0].match).toEqual({
			team_id: TEAM,
			user_id: USER,
			engine_id: ENGINE,
			role: 'member'
		});
	});

	it('keeps an id that is gone when the rule is edited and saved', async () => {
		arrange([{ ...ruleA, match: { team_id: GONE_TEAM, origin: 'retriever' } }]);
		await fireEvent.click(await screen.findByRole('button', { name: 'Edit rule' }));
		const dialog = await screen.findByRole('dialog');
		expect(await within(dialog).findByText(/No longer exists/)).toBeTruthy();
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(updated).toHaveLength(1));
		expect(updated[0].match).toEqual({ team_id: GONE_TEAM, origin: 'retriever' });
		// Saving reloads the rules and asks their names again: let that land in the test.
		await waitFor(() => expect(askedKinds.filter((k) => k === 'team')).toHaveLength(3));
	});

	it('tests a rule with every condition the API supports', async () => {
		arrange([ruleB]);
		await screen.findByRole('button', { name: 'Add rule' });
		await pick(document.body, 'Team', /Data platform/);
		await pick(document.body, 'Engine', /Trino prod/);
		await fireEvent.change(screen.getByLabelText('Role'), { target: { value: 'admin' } });
		await fireEvent.input(screen.getByLabelText('Statements in the run'), {
			target: { value: '3' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Test a run' }));

		await waitFor(() => expect(tested).toHaveLength(1));
		expect(tested[0]).toEqual({
			origin: 'editor',
			team_id: TEAM,
			engine_id: ENGINE,
			role: 'admin',
			statements: 3
		});
		expect(await screen.findByText(/Would be classified Heavy because origin:editor/)).toBeTruthy();
	});

	it('refuses an invalid statement count in the test and sends nothing', async () => {
		arrange([ruleB]);
		await screen.findByRole('button', { name: 'Add rule' });
		await fireEvent.input(screen.getByLabelText('Statements in the run'), {
			target: { value: '0' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Test a run' }));
		expect(
			await screen.findByText('Enter a whole number of 1 or more, or leave it empty.')
		).toBeTruthy();
		expect(tested).toHaveLength(0);
	});
});

describe('workload settings without Trino (#1425)', () => {
	function mount() {
		const me = makeMe();
		me.global_actions = [...(me.global_actions ?? []), 'manage_workload'];
		renderPage(WorkloadPage, { me, url: '/settings/workload' });
	}

	it('shows an empty state with no engine and asks for no queues', async () => {
		server.use(
			http.get('/engines', ({ response }) => response(200).json([])),
			http.get('/workload-rules', ({ response }) => response(200).json([]))
		);
		mount();

		expect(await screen.findByText('No engines')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Open engines' })).toBeTruthy();
		expect(screen.queryByRole('status')).toBeNull();
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('shows the queues of a direct engine without the Trino resource groups', async () => {
		server.use(
			http.get('/engines', ({ response }) =>
				response(200).json([makeEngine({ id: ENGINE, kind: 'postgresql', class: 'direct' })])
			),
			http.get('/workload-rules', ({ response }) => response(200).json([])),
			http.get('/engines/{id}/queues', ({ response }) => response(200).json(makeQueues()))
		);
		mount();

		expect(await screen.findByLabelText('Max running Interactive')).toBeTruthy();
		expect(screen.queryByRole('checkbox', { name: /resource groups/i })).toBeNull();
		expect(screen.queryByRole('alert')).toBeNull();
	});
});
