import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { authStore } from '#lib/stores/auth.svelte.js';
import { makeEngine, makeMe } from '../../test/factories';
import { http, server } from '../../test/server';
import EngineSettings from './EngineSettings.svelte';

const ENGINE = '00000000-0000-4000-8000-0000000000e1';

type Patch = Record<string, unknown>;

function arrange(engine = makeEngine({ id: ENGINE }), patches: Patch[] = []) {
	const onupdated = vi.fn();
	server.use(
		http.patch('/engines/{id}', async ({ request, response }) => {
			const body = (await request.json()) as Patch;
			patches.push(body);
			return response(200).json({ ...engine, ...body } as never);
		})
	);
	render(EngineSettings, { props: { engine, onupdated } });
	return { onupdated, patches, engine };
}

describe('engine settings', () => {
	beforeEach(() => {
		authStore.set(makeMe());
	});

	describe('data policies', () => {
		it('states what the setting does and does not do', () => {
			arrange();
			expect(
				screen.getByText('This engine is not marked as enforcing data policies.')
			).toBeTruthy();
			expect(screen.getByText(/Baleia does not configure the engine/)).toBeTruthy();
			expect(screen.getByText(/BALEIA_DATA_POLICIES=opa/)).toBeTruthy();
		});

		it('asks with the consequences, then sends only data_policies', async () => {
			const { onupdated, patches } = arrange();
			await fireEvent.click(screen.getByRole('button', { name: 'Mark as enforcing' }));
			const dialog = await screen.findByRole('dialog');
			expect(within(dialog).getByText(/can then carry row filters and column masks/)).toBeTruthy();
			expect(within(dialog).getByText(/the data comes back unfiltered/)).toBeTruthy();
			// Nothing is sent until it is confirmed.
			expect(patches).toEqual([]);

			await fireEvent.click(within(dialog).getByRole('button', { name: 'Mark as enforcing' }));
			await waitFor(() => expect(patches).toEqual([{ data_policies: true }]));
			expect(onupdated).toHaveBeenCalledWith(expect.objectContaining({ data_policies: true }));
		});

		it('does not send anything when the confirmation is cancelled', async () => {
			const { patches } = arrange();
			await fireEvent.click(screen.getByRole('button', { name: 'Mark as enforcing' }));
			const dialog = await screen.findByRole('dialog');
			await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
			expect(patches).toEqual([]);
		});

		it('says what stopping does, and explains the API refusal for this engine', async () => {
			const engine = makeEngine({ id: ENGINE, data_policies: true });
			const onupdated = vi.fn();
			server.use(
				http.patch('/engines/{id}', ({ response }) =>
					response(422).json({
						code: 'data_policies_unenforced',
						message: 'the engine has a binding of a catalog that has data policies',
						errors: []
					})
				)
			);
			render(EngineSettings, { props: { engine, onupdated } });
			expect(screen.getByText('This engine is marked as enforcing data policies.')).toBeTruthy();
			await fireEvent.click(screen.getByRole('button', { name: 'Stop marking as enforcing' }));
			const dialog = await screen.findByRole('dialog');
			expect(within(dialog).getByText(/The change is refused while a bound catalog/)).toBeTruthy();
			await fireEvent.click(
				within(dialog).getByRole('button', { name: 'Stop marking as enforcing' })
			);
			expect(
				await within(dialog).findByText(/a catalog bound to this engine has data policies/)
			).toBeTruthy();
			// The refused change leaves the engine as it was.
			expect(onupdated).not.toHaveBeenCalled();
			expect(screen.getByRole('dialog')).toBeTruthy();
		});

		it('shows the reported state to whoever may manage data policies', async () => {
			authStore.set(makeMe({ global_actions: ['manage_data_policies'] }));
			server.use(
				http.get('/data-policies/status', ({ response }) =>
					response(200).json({
						enabled: true,
						expected_policy_digest: 'd',
						engines: [
							{
								engine_id: ENGINE,
								engine_name: 'trino',
								data_policies: true,
								health: 'unhealthy',
								reason: 'lease_expired',
								active_revision: 'rev-7',
								reported_at: '2026-01-01T00:00:00Z'
							}
						]
					})
				)
			);
			arrange(makeEngine({ id: ENGINE, data_policies: true }));
			expect(await screen.findByText('Unhealthy')).toBeTruthy();
			expect(screen.getByText(/lease passed: users are denied/)).toBeTruthy();
			expect(screen.getByText('rev-7')).toBeTruthy();
		});

		it('does not read or show the reported state without the permission', () => {
			arrange();
			expect(screen.queryByText('Reported state:')).toBeNull();
		});

		it('says so when the reported state cannot be read', async () => {
			authStore.set(makeMe({ global_actions: ['manage_data_policies'] }));
			server.use(
				http.get('/data-policies/status', ({ response }) =>
					response(403).json({ code: 'forbidden', message: 'boom' })
				)
			);
			arrange();
			expect(await screen.findByText('The reported state could not be read.')).toBeTruthy();
		});
	});

	describe('cost routing', () => {
		const threshold = () => screen.getByLabelText('Threshold') as HTMLInputElement;
		const unit = () => screen.getByLabelText('Unit') as HTMLSelectElement;
		const save = () => screen.getByRole('button', { name: 'Save' });

		it('saves the switch and a threshold in readable units, as bytes', async () => {
			const { patches, onupdated } = arrange();
			await fireEvent.click(screen.getByLabelText('Route expensive queries to heavy'));
			await fireEvent.input(threshold(), { target: { value: '10' } });
			await fireEvent.change(unit(), { target: { value: 'GiB' } });
			await fireEvent.click(save());
			await waitFor(() =>
				expect(patches).toEqual([{ cost_routing_enabled: true, cost_threshold_bytes: 10737418240 }])
			);
			expect(onupdated).toHaveBeenCalled();
		});

		it('takes a decimal that makes whole bytes', async () => {
			const { patches } = arrange();
			await fireEvent.input(threshold(), { target: { value: '1.5' } });
			await fireEvent.change(unit(), { target: { value: 'GiB' } });
			await fireEvent.click(save());
			await waitFor(() =>
				expect(patches).toEqual([{ cost_routing_enabled: false, cost_threshold_bytes: 1610612736 }])
			);
		});

		it('shows a stored threshold without rounding it', () => {
			arrange(makeEngine({ id: ENGINE, cost_routing_enabled: true, cost_threshold_bytes: 1537 }));
			expect(threshold().value).toBe('1537');
			expect(unit().value).toBe('B');
		});

		it('shows a round stored threshold in the largest exact unit', () => {
			arrange(
				makeEngine({ id: ENGINE, cost_routing_enabled: true, cost_threshold_bytes: 10737418240 })
			);
			expect(threshold().value).toBe('10');
			expect(unit().value).toBe('GiB');
		});

		it('clears a stored threshold with clear_cost_threshold, not null', async () => {
			const { patches } = arrange(
				makeEngine({ id: ENGINE, cost_routing_enabled: true, cost_threshold_bytes: 1073741824 })
			);
			await fireEvent.input(threshold(), { target: { value: '' } });
			await fireEvent.click(save());
			await waitFor(() =>
				expect(patches).toEqual([{ cost_routing_enabled: true, clear_cost_threshold: true }])
			);
		});

		it('does not ask the API to clear a threshold that was never set', async () => {
			const { patches } = arrange();
			await fireEvent.click(screen.getByLabelText('Route expensive queries to heavy'));
			await fireEvent.click(save());
			await waitFor(() => expect(patches).toEqual([{ cost_routing_enabled: true }]));
		});

		it.each([
			['abc', 'Enter a positive number.'],
			['0', 'Enter a positive number.'],
			['-3', 'Enter a positive number.'],
			['0.3', 'That is not a whole number of bytes. Use a smaller unit.']
		])('refuses %j without calling the API', async (text, message) => {
			const { patches } = arrange();
			await fireEvent.input(threshold(), { target: { value: text } });
			await fireEvent.change(unit(), { target: { value: text === '0.3' ? 'KiB' : 'B' } });
			await fireEvent.click(save());
			expect(await screen.findByText(message)).toBeTruthy();
			expect(patches).toEqual([]);
		});

		it('refuses a value too large to store exactly', async () => {
			const { patches } = arrange();
			await fireEvent.input(threshold(), { target: { value: '9000' } });
			await fireEvent.change(unit(), { target: { value: 'TiB' } });
			await fireEvent.click(save());
			expect(await screen.findByText('That is more than can be stored exactly.')).toBeTruthy();
			expect(patches).toEqual([]);
		});

		it('keeps Save off until something changes', async () => {
			arrange();
			expect((save() as HTMLButtonElement).disabled).toBe(true);
			await fireEvent.input(threshold(), { target: { value: '5' } });
			expect((save() as HTMLButtonElement).disabled).toBe(false);
		});

		it('warns that routing without a threshold does nothing', async () => {
			arrange();
			await fireEvent.click(screen.getByLabelText('Route expensive queries to heavy'));
			expect(screen.getByText(/has no threshold, so it does nothing/)).toBeTruthy();
		});

		it("shows the API's refusal and keeps what was typed", async () => {
			server.use(
				http.patch('/engines/{id}', ({ response }) =>
					response(422).json({
						code: 'validation_error',
						message: 'cost_threshold_bytes must be at least 1',
						errors: []
					})
				)
			);
			render(EngineSettings, { props: { engine: makeEngine({ id: ENGINE }), onupdated: vi.fn() } });
			await fireEvent.input(threshold(), { target: { value: '7' } });
			await fireEvent.click(save());
			expect(await screen.findByRole('alert')).toBeTruthy();
			expect(threshold().value).toBe('7');
		});
	});

	describe('without the update action', () => {
		beforeEach(() => {
			arrange(
				makeEngine({
					id: ENGINE,
					allowed_actions: ['view'],
					cost_routing_enabled: true,
					cost_threshold_bytes: 1073741824
				})
			);
		});

		it('shows the values and offers no way to change them', () => {
			expect(screen.getByText('You can see these settings but not change them.')).toBeTruthy();
			expect(screen.queryByRole('button', { name: 'Mark as enforcing' })).toBeNull();
			expect(screen.queryByRole('button', { name: 'Save' })).toBeNull();
			expect((screen.getByLabelText('Threshold') as HTMLInputElement).disabled).toBe(true);
			expect((screen.getByLabelText('Unit') as HTMLSelectElement).disabled).toBe(true);
			expect(
				(screen.getByLabelText('Route expensive queries to heavy') as HTMLInputElement).disabled
			).toBe(true);
			expect((screen.getByLabelText('Threshold') as HTMLInputElement).value).toBe('1');
		});
	});
});
