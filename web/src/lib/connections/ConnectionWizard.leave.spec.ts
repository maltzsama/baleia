import { fireEvent, render, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
	makeBindingSupport,
	makeCatalog,
	makeCategory,
	makeCreatedConnection,
	makeEngine,
	makeProvider,
	makeTestResult,
	makeWorkspace
} from '../../test/factories';
import { http, server } from '../../test/server';
type Leave = (navigation: {
	cancel: () => void;
	to: { url: URL } | null;
	willUnload: boolean;
}) => void;
const nav = vi.hoisted(() => ({ guards: [] as Leave[] }));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: (callback: Leave) => nav.guards.push(callback)
}));

import ConnectionWizard from './ConnectionWizard.svelte';

const ENGINE = '00000000-0000-0000-0000-000000000004';
const OTHER_CONNECTION = '00000000-0000-0000-0000-000000000009';

function mockApi() {
	server.use(
		http.get('/connection-providers', ({ response }) => response(200).json([makeProvider()])),
		http.get('/connection-categories', ({ response }) => response(200).json([makeCategory()])),
		http.get('/engines', ({ response }) =>
			response(200).json([
				makeEngine({
					id: ENGINE,
					name: 'warehouse',
					kind: 'testengine',
					connection_id: OTHER_CONNECTION
				})
			])
		),
		http.get('/engines/{id}/binding-support', ({ response }) =>
			response(200).json({ testdb: makeBindingSupport() })
		),
		http.post('/catalog-connections/test', ({ response }) => response(200).json(makeTestResult())),
		// The creation request registers everything: no second request creates
		// the engine or the catalogs, and an unmocked one fails the test.
		http.post('/catalog-connections', ({ response }) =>
			response(201).json(makeCreatedConnection())
		),
		http.get('/connections/{connection_id}/catalogs', ({ response }) =>
			response(200).json([makeCatalog()])
		),
		http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()]))
	);
}

async function fillConfiguration() {
	await fireEvent.click(await screen.findByText('Test Database'));
	await fireEvent.input(screen.getByLabelText('Connection name *'), {
		target: { value: 'analytics' }
	});
	await fireEvent.input(screen.getByLabelText('Host *'), { target: { value: 'db' } });
	await fireEvent.input(screen.getByLabelText('Database *'), {
		target: { value: 'analytics' }
	});
	await fireEvent.input(screen.getByLabelText('Password *'), {
		target: { value: 'secret' }
	});
}

async function reachTestStep() {
	await fillConfiguration();
	await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
	await fireEvent.click(screen.getByRole('radio', { name: /^Direct/ }));
	await fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
}

function leave() {
	const cancel = vi.fn();
	nav.guards.at(-1)?.({
		cancel,
		to: { url: new URL('/connections', window.location.origin) },
		willUnload: false
	});
	return cancel;
}

// #1236: leaving the wizard with a half-filled connection asks first; a
// created connection has nothing left to lose.
describe('ConnectionWizard leaving', () => {
	beforeEach(() => {
		nav.guards.length = 0;
		mockApi();
	});

	it('does not ask before anything was typed', async () => {
		render(ConnectionWizard);
		await screen.findByText('Test Database');

		expect(leave()).not.toHaveBeenCalled();
	});

	it('asks once the configuration or a secret was typed', async () => {
		render(ConnectionWizard);
		await fillConfiguration();

		expect(leave()).toHaveBeenCalledOnce();
	});

	it('stops asking once the connection is created', async () => {
		render(ConnectionWizard);
		await reachTestStep();
		await fireEvent.click(screen.getByRole('button', { name: 'Test connection' }));
		await screen.findByText('Tested');
		await fireEvent.click(screen.getByRole('button', { name: 'Create' }));
		await screen.findByText('Created');

		expect(leave()).not.toHaveBeenCalled();
	});
});
