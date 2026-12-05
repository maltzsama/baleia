import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse, delay } from 'msw';
import { describe, expect, it } from 'vitest';
import { http, server } from '../../test/server';
import ActivityPanel from './ActivityPanel.svelte';

const ALICE = '00000000-0000-0000-0000-0000000000a1';

const event = (id: number, overrides: Record<string, unknown> = {}) => ({
	id,
	occurred_at: '2026-10-01T12:00:00Z',
	actor_kind: 'user' as const,
	actor_id: ALICE,
	action: `engine.update-${id}`,
	resource_type: 'engine',
	resource_id: 'e1',
	outcome: 'allowed' as const,
	...overrides
});

function serveResolve(users: Record<string, { name: string }> = {}) {
	server.use(http.post('/audit/resolve', ({ response }) => response(200).json({ users })));
}

// #1242: the Activity tab always says what it is showing.
describe('ActivityPanel', () => {
	it('lists the events with the actor names', async () => {
		server.use(
			http.get('/audit/events', ({ response }) => response(200).json({ items: [event(1)] }))
		);
		serveResolve({ [ALICE]: { name: 'Alice' } });
		render(ActivityPanel, { props: { resourceType: 'engine', resourceId: 'e1' } });

		expect(await screen.findByText('engine.update-1')).toBeTruthy();
		expect(await screen.findByText('by Alice')).toBeTruthy();
	});

	it('falls back to the id when the name cannot be resolved', async () => {
		server.use(
			http.get('/audit/events', ({ response }) => response(200).json({ items: [event(1)] })),
			http.post('/audit/resolve', () =>
				HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 })
			)
		);
		render(ActivityPanel, { props: { resourceType: 'engine', resourceId: 'e1' } });

		expect(await screen.findByText(`by ${ALICE}`)).toBeTruthy();
	});

	it('shows the actor kind when there is no actor id', async () => {
		server.use(
			http.get('/audit/events', ({ response }) =>
				response(200).json({ items: [event(1, { actor_id: null, actor_kind: 'service' })] })
			)
		);
		render(ActivityPanel, { props: { resourceType: 'engine', resourceId: 'e1' } });

		expect(await screen.findByText('by service')).toBeTruthy();
	});

	it('says there is no activity when there are no events', async () => {
		server.use(http.get('/audit/events', ({ response }) => response(200).json({ items: [] })));
		render(ActivityPanel, { props: { resourceType: 'engine', resourceId: 'e1' } });

		expect(await screen.findByText('No activity recorded yet.')).toBeTruthy();
		expect(screen.getByRole('heading', { name: 'Activity' })).toBeTruthy();
	});

	it('says the activity could not be loaded, and retries', async () => {
		let failing = true;
		server.use(
			http.get('/audit/events', ({ response }) =>
				failing
					? (HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 }) as never)
					: response(200).json({ items: [event(1)] })
			)
		);
		serveResolve();
		render(ActivityPanel, { props: { resourceType: 'engine', resourceId: 'e1' } });

		expect(await screen.findByText('Could not load Activity')).toBeTruthy();
		failing = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));

		expect(await screen.findByText('engine.update-1')).toBeTruthy();
		expect(screen.queryByText('Could not load Activity')).toBeNull();
	});

	it('reloads when the resource changes and ignores the late answer of the old one', async () => {
		server.use(
			http.get('/audit/events', async ({ request, response }) => {
				const id = new URL(request.url).searchParams.get('resource_id');
				if (id === 'e1') await delay(300);
				return response(200).json({
					items: [event(id === 'e1' ? 1 : 2, { action: `engine.of-${id}`, actor_id: null })]
				});
			})
		);
		const view = render(ActivityPanel, { props: { resourceType: 'engine', resourceId: 'e1' } });

		await view.rerender({ resourceType: 'engine', resourceId: 'e2' });
		expect(await screen.findByText('engine.of-e2')).toBeTruthy();

		await new Promise((resolve) => setTimeout(resolve, 450));
		expect(screen.queryByText('engine.of-e1')).toBeNull();
		expect(screen.getByText('engine.of-e2')).toBeTruthy();
	});

	it('does not keep the old resource events while the new ones load', async () => {
		server.use(
			http.get('/audit/events', async ({ request, response }) => {
				const id = new URL(request.url).searchParams.get('resource_id');
				if (id === 'e2') await delay(300);
				return response(200).json({
					items: [event(1, { action: `engine.of-${id}`, actor_id: null })]
				});
			})
		);
		const view = render(ActivityPanel, { props: { resourceType: 'engine', resourceId: 'e1' } });
		await screen.findByText('engine.of-e1');

		await view.rerender({ resourceType: 'engine', resourceId: 'e2' });

		await waitFor(() => expect(screen.queryByText('engine.of-e1')).toBeNull());
		expect(await screen.findByText('engine.of-e2')).toBeTruthy();
	});
});
