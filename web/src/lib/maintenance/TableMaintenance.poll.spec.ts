import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { http, server } from '../../test/server';
import {
	makeMaintenanceRun,
	makeStoredMaintenancePolicy,
	makeTableMaintenance
} from '../../test/factories';

type Entry = {
	fn: (signal: AbortSignal) => Promise<unknown>;
	opts: {
		until: (value: unknown) => boolean;
		onValue?: (value: unknown) => void;
		intervals?: number[];
		maxDurationMs?: number;
	};
	stop: ReturnType<typeof vi.fn>;
	/** Ends the poll the way poll() does: with a value or a status. */
	end: (result: unknown) => void;
};
const polls = vi.hoisted(() => [] as Entry[]);
// The real poll() is covered by its own spec: here its options and the way the
// page answers it are what matter.
vi.mock('#lib/util/poll.js', () => ({
	poll: (fn: Entry['fn'], opts: Entry['opts']) => {
		let end!: (result: unknown) => void;
		const done = new Promise((resolve) => (end = resolve));
		const entry: Entry = { fn, opts, stop: vi.fn(), end };
		polls.push(entry);
		return { stop: entry.stop, done };
	}
}));

import TableMaintenance from './TableMaintenance.svelte';

const CATALOG = '00000000-0000-0000-0000-0000000000c1';
const props = { catalogId: CATALOG, namespace: 'sales', table: 'orders' };
const PATH = '/catalogs/{catalog_id}/tables/{namespace}/{table}/maintenance';
const signal = new AbortController().signal;

const running = makeMaintenanceRun({ operations: ['optimize'], status: 'running' });
const finished = { ...running, status: 'finished' as const };

function serve(runs: ReturnType<typeof makeMaintenanceRun>[], onGet?: () => void) {
	server.use(
		http.get(PATH, ({ response }) => {
			onGet?.();
			return response(200).json(
				makeTableMaintenance({ policy: makeStoredMaintenancePolicy(), runs })
			);
		})
	);
}

// #1254: a running maintenance run is followed with poll(): bounded, paused in
// hidden tabs, never overlapping, tolerant of a failed request, and it never
// touches what the user is editing.
describe('TableMaintenance run polling', () => {
	beforeEach(() => {
		polls.length = 0;
	});

	it('does not poll when no run is active', async () => {
		serve([finished]);
		render(TableMaintenance, { props });
		await screen.findByRole('group', { name: 'Optimize' });

		expect(polls).toHaveLength(0);
	});

	it('polls through poll(), with a time limit, until the run ends', async () => {
		serve([running]);
		render(TableMaintenance, { props });
		await waitFor(() => expect(polls).toHaveLength(1));

		const [entry] = polls;
		expect(entry.opts.maxDurationMs).toBeGreaterThan(0);
		expect(entry.opts.intervals).toEqual([5000]);
		expect(entry.opts.until(makeTableMaintenance({ runs: [running] }))).toBe(false);
		expect(entry.opts.until(makeTableMaintenance({ runs: [finished] }))).toBe(true);
	});

	it('shows the finished run without touching unsaved edits', async () => {
		serve([running]);
		render(TableMaintenance, { props });
		await waitFor(() => expect(polls).toHaveLength(1));
		const expire = await screen.findByRole('group', { name: 'Expire snapshots' });
		await fireEvent.input(within(expire).getByLabelText('Snapshots'), { target: { value: '77' } });

		polls[0].opts.onValue?.(
			makeTableMaintenance({ policy: makeStoredMaintenancePolicy(), runs: [finished] })
		);

		await waitFor(() => expect(screen.getAllByText('Finished').length).toBeGreaterThan(0));
		expect((within(expire).getByLabelText('Snapshots') as HTMLInputElement).value).toBe('77');
	});

	it('does not read the table again on its first look', async () => {
		let reads = 0;
		serve([running], () => reads++);
		render(TableMaintenance, { props });
		await waitFor(() => expect(polls).toHaveLength(1));
		expect(reads).toBe(1);

		await polls[0].fn(signal);
		expect(reads).toBe(1);
		await polls[0].fn(signal);
		expect(reads).toBe(2);
	});

	it('lets a failed request go to poll() instead of stopping the updates', async () => {
		let failing = false;
		server.use(
			http.get(PATH, ({ response }) =>
				failing
					? (new Response(null, { status: 503 }) as never)
					: response(200).json(
							makeTableMaintenance({ policy: makeStoredMaintenancePolicy(), runs: [running] })
						)
			)
		);
		render(TableMaintenance, { props });
		await waitFor(() => expect(polls).toHaveLength(1));
		await polls[0].fn(signal);

		failing = true;
		await expect(polls[0].fn(signal)).rejects.toBeTruthy();

		expect(polls[0].stop).not.toHaveBeenCalled();
		expect(polls).toHaveLength(1);
	});

	it('stops following a table that is no longer shown, and drops its late answer', async () => {
		serve([running]);
		const view = render(TableMaintenance, { props });
		await waitFor(() => expect(polls).toHaveLength(1));
		const old = polls[0];

		await view.rerender({ ...props, table: 'customers' });

		await waitFor(() => expect(old.stop).toHaveBeenCalled());
		// The new table has loaded and is followed on its own.
		await waitFor(() => expect(polls).toHaveLength(2));
		const before = screen.queryAllByText('Finished').length;
		old.opts.onValue?.(makeTableMaintenance({ runs: [finished] }));
		await new Promise((resolve) => setTimeout(resolve, 50));
		// The shown table still has its own running run: nothing of the old one landed.
		expect(screen.queryAllByText('Finished').length).toBe(before);
	});

	it('does not start a new poll after giving up at the time limit', async () => {
		serve([running]);
		render(TableMaintenance, { props });
		await waitFor(() => expect(polls).toHaveLength(1));

		polls[0].end('timeout');
		await new Promise((resolve) => setTimeout(resolve, 50));

		expect(polls).toHaveLength(1);
	});

	it('follows a later run after a poll ended normally', async () => {
		serve([running]);
		render(TableMaintenance, { props });
		await waitFor(() => expect(polls).toHaveLength(1));

		polls[0].opts.onValue?.(
			makeTableMaintenance({ policy: makeStoredMaintenancePolicy(), runs: [finished] })
		);
		polls[0].end(makeTableMaintenance({ runs: [finished] }));
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(polls).toHaveLength(1);

		polls[0].opts.onValue?.(
			makeTableMaintenance({ policy: makeStoredMaintenancePolicy(), runs: [running] })
		);
		await waitFor(() => expect(polls).toHaveLength(2));
	});
});
