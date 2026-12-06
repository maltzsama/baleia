import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { http, server } from '../test/server';
import { load } from './+page';

async function target(): Promise<string> {
	try {
		await load({} as never);
	} catch (redirect) {
		return (redirect as { location: string }).location;
	}
	return '';
}

function setup(configured: boolean | 'down') {
	server.use(
		http.get('/setup/status', ({ response }) =>
			configured === 'down'
				? (new Response(null, { status: 500 }) as never)
				: response(200).json({ is_configured: configured } as never)
		)
	);
}

describe('root route', () => {
	beforeEach(() => localStorage.clear());
	afterEach(() => localStorage.clear());

	it('opens the SQL editor', async () => {
		setup(true);
		expect(await target()).toBe('/sql');
	});

	it('ignores a legacy Home preference', async () => {
		setup(true);
		localStorage.setItem('baleia.landing', 'home');
		expect(await target()).toBe('/sql');
	});

	it('still sends a workspace that was never set up to the first-run setup', async () => {
		setup(false);
		localStorage.setItem('baleia.landing', 'home');
		expect(await target()).toBe('/setup');
	});

	it('does not trap the person on /setup when the server cannot be reached', async () => {
		setup('down');
		expect(await target()).toBe('/sql');
	});
});
