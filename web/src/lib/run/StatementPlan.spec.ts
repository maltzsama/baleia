import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it } from 'vitest';
import { HttpResponse } from 'msw';
import { http, server } from '../../test/server';
import StatementPlan from './StatementPlan.svelte';
import type { PlanStage, StatementPlan as Plan } from './plan';

const WS = '00000000-0000-0000-0000-000000000001';
const EXECUTION = '00000000-0000-0000-0000-0000000000e1';

function stage(id: string, extra: Partial<PlanStage> = {}, measured: PlanStage['measured'] = {}) {
	return {
		id: `q.${id}`,
		state: 'FINISHED',
		tasks: 1,
		operators: [],
		operators_truncated: false,
		parent_id: null,
		...extra,
		measured
	} as PlanStage;
}

const available = (stages: PlanStage[], extra: Partial<Plan> = {}): Plan => ({
	availability: 'available',
	basis: 'measured',
	reason: null,
	stages,
	stages_truncated: false,
	...extra
});

const unavailable = (reason: NonNullable<Plan['reason']>): Plan => ({
	availability: 'unavailable',
	basis: 'measured',
	reason,
	stages: [],
	stages_truncated: false
});

function serve(plan: Plan, onRead?: () => void) {
	server.use(
		http.get(
			'/workspaces/{id}/executions/{execution_id}/statements/{position}/plan',
			({ response }) => {
				onRead?.();
				return response(200).json(plan);
			}
		)
	);
}

function mount() {
	render(StatementPlan, { props: { workspaceId: WS, executionId: EXECUTION, position: 1 } });
}

const tree = [
	stage('0', {}, { cpu_ms: 500, input_rows: 40, input_bytes: 1024, output_rows: 7 }),
	stage(
		'1',
		{
			parent_id: 'q.0',
			tasks: 4,
			operators: [
				{
					type: 'HashAggregationOperator',
					plan_node_id: '2',
					cpu_ms: 6000,
					wall_ms: 6100,
					input_rows: 3_000_000,
					spilled_bytes: 2 * 1024 ** 3
				}
			],
			operators_truncated: true
		},
		{
			cpu_ms: 9000,
			task_cpu_ms_min: 500,
			task_cpu_ms_max: 7000,
			spilled_bytes: 2 * 1024 ** 3,
			peak_memory_bytes: 1.5 * 1024 ** 3
		}
	),
	stage('2', { parent_id: 'q.0' }, { cpu_ms: 1000 })
];

describe('StatementPlan (#1212)', () => {
	afterEach(() => cleanup());

	it('reads nothing until it is asked for', async () => {
		let reads = 0;
		serve(available(tree), () => reads++);
		mount();
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(reads).toBe(0);
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		expect(await screen.findByText('Measured')).toBeTruthy();
		expect(reads).toBe(1);
		expect(
			screen.getByRole('button', { name: 'Hide stage performance' }).getAttribute('aria-expanded')
		).toBe('true');
	});

	it('says it is measured, and that showing it never runs the query', async () => {
		serve(available(tree));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		expect(await screen.findByText(/never runs the query/)).toBeTruthy();
		expect(screen.queryByText(/estimate(d)? (rows|cost)/i)).toBeNull();
	});

	it('calls out expensive, skewed and spilling stages with the numbers behind them', async () => {
		serve(available(tree));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		const highlights = await screen.findByRole('region', { name: 'Highlights' });
		const text = highlights.textContent ?? '';
		expect(text).toContain('Stage 1 used 86% of the CPU time (9.0 s of 11 s)');
		expect(text).toContain(
			'the busiest of 4 tasks used 7.0 s of CPU, 3.1× the average task (2.3 s)'
		);
		expect(text).toContain('Stage 1 spilled 2.0 GiB to disk (peak memory 1.5 GiB)');
	});

	it('lists every stage in a table, with the tree shown by indentation and marks in words', async () => {
		serve(available(tree));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		const table = await screen.findByRole('table', { name: /Stages of this statement, from/ });
		const rows = within(table).getAllByRole('row');
		expect(rows).toHaveLength(4);
		expect(within(rows[2]).getByText('Expensive')).toBeTruthy();
		expect(within(rows[2]).getByText('Skew')).toBeTruthy();
		expect(within(rows[2]).getByText('Spill')).toBeTruthy();
	});

	it('shows the selected stage and its operators, and says when operators were cut', async () => {
		serve(available(tree));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		await screen.findByRole('region', { name: 'Highlights' });
		await fireEvent.click(screen.getAllByRole('button', { name: 'Show stage 1' })[0]);
		const detail = await screen.findByRole('region', { name: 'Stage 1 details' });
		expect(within(detail).getByText('HashAggregationOperator')).toBeTruthy();
		expect(within(detail).getByText(/the most expensive ones are shown/)).toBeTruthy();
		// A value the engine did not report is a dash, never a zero.
		expect(within(detail).getAllByText('—').length).toBeGreaterThan(0);
	});

	it('moves between stages with the arrow keys', async () => {
		serve(available(tree));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		const graph = await screen.findByRole('group', {
			name: /Stages of this statement\. Use the arrow keys/
		});
		const nodes = within(graph).getAllByRole('button');
		expect(nodes).toHaveLength(3);
		expect(nodes[0].getAttribute('tabindex')).toBe('0');
		expect(nodes[1].getAttribute('tabindex')).toBe('-1');
		await fireEvent.keyDown(nodes[0], { key: 'ArrowDown' });
		await waitFor(() => expect(nodes[1].getAttribute('aria-pressed')).toBe('true'));
		expect(screen.getByRole('region', { name: 'Stage 1 details' })).toBeTruthy();
		await fireEvent.keyDown(nodes[1], { key: 'ArrowLeft' });
		await waitFor(() => expect(nodes[0].getAttribute('aria-pressed')).toBe('true'));
		await fireEvent.keyDown(nodes[0], { key: 'End' });
		await waitFor(() => expect(nodes[2].getAttribute('aria-pressed')).toBe('true'));
	});

	it('names every stage node with the text drawn on it, known CPU or not', async () => {
		serve(available([...tree, stage('3', { parent_id: 'q.0' }, {})]));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		const graph = await screen.findByRole('group', { name: /Use the arrow keys/ });
		// What axe's label-content-name-mismatch compares: the visible text, with
		// punctuation dropped, must be contained in the accessible name.
		const plain = (text: string) =>
			text
				.replace(/[^\p{L}\p{N}\s.]/gu, ' ')
				.replace(/\s+/g, ' ')
				.trim()
				.toLowerCase();
		const nodes = within(graph).getAllByRole('button');
		expect(nodes).toHaveLength(4);
		for (const node of nodes) {
			// Axe reads the text nodes as they are, with nothing added between them.
			const drawn = node.textContent ?? '';
			expect(plain(node.getAttribute('aria-label') ?? '')).toContain(plain(drawn));
		}
	});

	it('leaves the browser shortcuts alone when a modifier key is held', async () => {
		serve(available(tree));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		const graph = await screen.findByRole('group', { name: /Use the arrow keys/ });
		const nodes = within(graph).getAllByRole('button');
		await fireEvent.keyDown(nodes[0], { key: 'ArrowDown' });
		await waitFor(() => expect(nodes[1].getAttribute('aria-pressed')).toBe('true'));
		// Alt+Left is Back: it neither moves to the parent nor is cancelled.
		const back = new KeyboardEvent('keydown', {
			key: 'ArrowLeft',
			altKey: true,
			bubbles: true,
			cancelable: true
		});
		nodes[1].dispatchEvent(back);
		expect(back.defaultPrevented).toBe(false);
		expect(nodes[1].getAttribute('aria-pressed')).toBe('true');
	});

	it('names each node with its stage, CPU and what it is called out for', async () => {
		serve(available(tree));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		const node = await screen.findByRole('button', {
			name: /^Stage 1, CPU 9\.0 s, Expensive, Skew, Spill$/
		});
		expect(node).toBeTruthy();
	});

	it('does not call a stage expensive when the plan was cut, and says so', async () => {
		serve(
			available([tree[0], tree[2], stage('9', { parent_id: 'q.0' }, { cpu_ms: 1500 })], {
				stages_truncated: true
			})
		);
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		expect(await screen.findByText('The query has more stages than are shown.')).toBeTruthy();
		expect(screen.queryByText(/of the CPU time/)).toBeNull();
	});

	it('gives each node an accessible name that contains the text it shows', async () => {
		serve(available(tree));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		// Stage 0 shows "finished" under its name; the name says it too (WCAG 2.5.3).
		expect(
			await screen.findByRole('button', { name: 'Stage 0, CPU 500 ms, finished' })
		).toBeTruthy();
	});

	it('says no stage stands out when none does', async () => {
		serve(available([stage('0', {}, { cpu_ms: 100 })]));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		expect(await screen.findByText(/No stage stands out/)).toBeTruthy();
	});

	it('says when stages were cut', async () => {
		serve(available(tree, { stages_truncated: true }));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		expect(await screen.findByText('The query has more stages than are shown.')).toBeTruthy();
	});

	it.each([
		['engine_unsupported', /does not report stages/],
		['not_retained', /no longer keeps this run/],
		['no_engine_query', /never reached the engine/],
		['no_stages', /reports no stages for it/],
		['engine_error', /could not be read just now/]
	] as const)('explains why there are no stages: %s', async (reason, message) => {
		serve(unavailable(reason));
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		expect(await screen.findByText(message)).toBeTruthy();
		expect(screen.queryByRole('table')).toBeNull();
	});

	it('reports a failed read and reads again on retry', async () => {
		let calls = 0;
		server.use(
			http.get(
				'/workspaces/{id}/executions/{execution_id}/statements/{position}/plan',
				({ response }) => {
					calls++;
					if (calls === 1) {
						return HttpResponse.json(
							{ code: 'internal', message: 'down' },
							{ status: 500 }
						) as never;
					}
					return response(200).json(available(tree));
				}
			)
		);
		mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Show stage performance' }));
		expect(await screen.findByRole('alert')).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(await screen.findByText('Measured')).toBeTruthy();
		expect(calls).toBe(2);
	});
});
