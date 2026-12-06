import { fireEvent, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it } from 'vitest';
import { http, server } from '../../../../test/server';
import { makeMe, makeMonitoringSettings } from '../../../../test/factories';
import { renderPage } from '../../../../test/render';
import MonitoringPage from './+page.svelte';

describe('monitoring settings page', () => {
	beforeEach(() => {
		localStorage.clear();
		window.history.replaceState(null, '', '/settings/monitoring');
		server.use(
			http.get('/admin/monitoring-settings', ({ response }) =>
				response(200).json(makeMonitoringSettings())
			)
		);
	});

	function clusterInput() {
		return screen.getByLabelText('Cluster poll interval (seconds)') as HTMLInputElement;
	}
	function queryInput() {
		return screen.getByLabelText('Query poll interval (seconds)') as HTMLInputElement;
	}
	function saveButton() {
		return screen.getByRole('button', { name: 'Save intervals' }) as HTMLButtonElement;
	}

	it('shows the stored intervals, the bounds from the server and that nothing was saved', async () => {
		renderPage(MonitoringPage, { me: makeMe(), url: '/settings/monitoring' });

		await screen.findByLabelText('Cluster poll interval (seconds)');
		expect(clusterInput().value).toBe('30');
		expect(queryInput().value).toBe('30');
		expect(screen.getAllByText('Between 5 and 600 seconds. The default is 30.')).toHaveLength(2);
		expect(screen.getByText('Never saved: the defaults are in use.')).toBeTruthy();
		expect(saveButton().disabled).toBe(true);
	});

	it('saves each interval independently and shows when it was saved', async () => {
		let body: unknown;
		server.use(
			http.put('/admin/monitoring-settings', async ({ request, response }) => {
				body = await request.json();
				return response(200).json(
					makeMonitoringSettings({
						cluster_poll_seconds: 10,
						query_poll_seconds: 30,
						updated_at: new Date().toISOString()
					})
				);
			})
		);
		renderPage(MonitoringPage, { me: makeMe(), url: '/settings/monitoring' });
		await screen.findByLabelText('Cluster poll interval (seconds)');

		await fireEvent.input(clusterInput(), { target: { value: '10' } });
		expect(saveButton().disabled).toBe(false);
		await fireEvent.click(saveButton());

		await waitFor(() => expect(screen.getByText(/Last saved/)).toBeTruthy());
		expect(body).toEqual({ cluster_poll_seconds: 10, query_poll_seconds: 30 });
		expect(clusterInput().value).toBe('10');
		expect(saveButton().disabled).toBe(true);
	});

	it('locks both fields while a save is in flight so a later edit is not lost', async () => {
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		server.use(
			http.put('/admin/monitoring-settings', async ({ response }) => {
				await gate;
				return response(200).json(
					makeMonitoringSettings({ cluster_poll_seconds: 45, updated_at: new Date().toISOString() })
				);
			})
		);
		renderPage(MonitoringPage, { me: makeMe(), url: '/settings/monitoring' });
		await screen.findByLabelText('Cluster poll interval (seconds)');

		await fireEvent.input(clusterInput(), { target: { value: '45' } });
		await fireEvent.click(saveButton());

		await waitFor(() => expect(queryInput().disabled).toBe(true));
		expect(clusterInput().disabled).toBe(true);
		release();
		await waitFor(() => expect(queryInput().disabled).toBe(false));
	});

	it('blocks a value outside the bounds before calling the server', async () => {
		renderPage(MonitoringPage, { me: makeMe(), url: '/settings/monitoring' });
		await screen.findByLabelText('Cluster poll interval (seconds)');

		await fireEvent.input(queryInput(), { target: { value: '2' } });

		expect(screen.getByText('Enter a whole number between 5 and 600.')).toBeTruthy();
		expect(saveButton().disabled).toBe(true);
	});

	it('shows what the server refused on the field it names', async () => {
		server.use(
			http.put('/admin/monitoring-settings', ({ response }) =>
				response(422).json({
					code: 'validation_error',
					message: 'poll interval out of range',
					errors: [],
					fields: [
						{
							field: 'cluster_poll_seconds',
							code: 'out_of_range',
							params: { min: '5', max: '600' }
						}
					]
				})
			)
		);
		renderPage(MonitoringPage, { me: makeMe(), url: '/settings/monitoring' });
		await screen.findByLabelText('Cluster poll interval (seconds)');

		await fireEvent.input(clusterInput(), { target: { value: '45' } });
		await fireEvent.click(saveButton());

		expect(await screen.findByText('This value is out of range.')).toBeTruthy();
	});

	it('says so when the schedules cannot be updated', async () => {
		server.use(
			http.put('/admin/monitoring-settings', ({ response }) =>
				response(503).json({
					code: 'service_unavailable',
					message: 'the schedule service is unavailable'
				})
			)
		);
		renderPage(MonitoringPage, { me: makeMe(), url: '/settings/monitoring' });
		await screen.findByLabelText('Cluster poll interval (seconds)');

		await fireEvent.input(queryInput(), { target: { value: '60' } });
		await fireEvent.click(saveButton());

		expect(await screen.findByRole('alert')).toBeTruthy();
		expect(screen.getByText('The service is unavailable.')).toBeTruthy();
	});

	it('renders the API error when the caller is not authorized', async () => {
		server.use(
			http.get('/admin/monitoring-settings', ({ response }) =>
				response(403).json({ code: 'forbidden', message: 'administrator role required' })
			)
		);
		renderPage(MonitoringPage, { me: makeMe(), url: '/settings/monitoring' });

		expect(await screen.findByText('You do not have permission to do this.')).toBeTruthy();
	});
});
