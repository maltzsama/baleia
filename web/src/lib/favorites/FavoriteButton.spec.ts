import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { authStore } from '#lib/stores/auth.svelte.js';
import { favorites } from '#lib/stores/favorites.svelte.js';
import { toasts } from '#lib/ui/toasts.svelte.js';
import { http, server } from '../../test/server';
import { makeMe } from '../../test/factories';
import FavoriteButton from './FavoriteButton.svelte';

const WS = '00000000-0000-0000-0000-0000000000a1';
const Q = '00000000-0000-0000-0000-0000000000b1';

function mount() {
	render(FavoriteButton, {
		props: { workspaceId: WS, kind: 'saved_query', id: Q, name: 'Revenue' }
	});
}

describe('FavoriteButton (#1213)', () => {
	beforeEach(() => authStore.set(makeMe()));
	afterEach(() => {
		cleanup();
		favorites.clear();
	});

	it('is a toggle named for the item, off until the favorites are known', async () => {
		server.use(
			http.get('/workspaces/{id}/favorites', ({ response }) => response(200).json({ data: [] }))
		);
		mount();
		const star = screen.getByRole('button', { name: 'Favorite Revenue' });
		expect((star as HTMLButtonElement).disabled).toBe(true);
		await waitFor(() => expect((star as HTMLButtonElement).disabled).toBe(false));
		expect(star.getAttribute('aria-pressed')).toBe('false');
		expect(star.getAttribute('title')).toBe('Add to favorites');
	});

	it('marks and unmarks, and shows which it is', async () => {
		server.use(
			http.get('/workspaces/{id}/favorites', ({ response }) => response(200).json({ data: [] })),
			http.put('/workspaces/{id}/favorites/{kind}/{resource_id}', ({ response }) =>
				response(200).json({
					kind: 'saved_query',
					resource_id: Q,
					name: 'Revenue',
					created_at: '2026-01-01T00:00:00Z'
				})
			),
			http.delete(
				'/workspaces/{id}/favorites/{kind}/{resource_id}',
				() => new HttpResponse(null, { status: 204 })
			)
		);
		mount();
		const star = await screen.findByRole('button', { name: 'Favorite Revenue' });
		await waitFor(() => expect((star as HTMLButtonElement).disabled).toBe(false));
		await fireEvent.click(star);
		await waitFor(() => expect(star.getAttribute('aria-pressed')).toBe('true'));
		expect(star.getAttribute('title')).toBe('Remove from favorites');
		await fireEvent.click(star);
		await waitFor(() => expect(star.getAttribute('aria-pressed')).toBe('false'));
	});

	it('tells the person when it could not change, and stays as it was', async () => {
		toasts.items.length = 0;
		server.use(
			http.get('/workspaces/{id}/favorites', ({ response }) => response(200).json({ data: [] })),
			http.put('/workspaces/{id}/favorites/{kind}/{resource_id}', () =>
				HttpResponse.json({ code: 'not_found', message: 'gone' }, { status: 404 })
			)
		);
		mount();
		const star = await screen.findByRole('button', { name: 'Favorite Revenue' });
		await waitFor(() => expect((star as HTMLButtonElement).disabled).toBe(false));
		await fireEvent.click(star);
		await waitFor(() => expect(toasts.items.some((t) => t.tone === 'error')).toBe(true));
		expect(star.getAttribute('aria-pressed')).toBe('false');
	});

	it('does not open the row it sits in', async () => {
		server.use(
			http.get('/workspaces/{id}/favorites', ({ response }) => response(200).json({ data: [] })),
			http.put('/workspaces/{id}/favorites/{kind}/{resource_id}', ({ response }) =>
				response(200).json({
					kind: 'saved_query',
					resource_id: Q,
					name: 'Revenue',
					created_at: '2026-01-01T00:00:00Z'
				})
			)
		);
		// A click that reaches the page is one a row around the star would also see.
		let reachedPage = 0;
		const count = () => reachedPage++;
		document.body.addEventListener('click', count);
		mount();
		const star = await screen.findByRole('button', { name: 'Favorite Revenue' });
		await waitFor(() => expect((star as HTMLButtonElement).disabled).toBe(false));
		await fireEvent.click(star);
		expect(reachedPage).toBe(0);
		document.body.removeEventListener('click', count);
	});

	it('stays usable after a failed read: it asks to try again and then works', async () => {
		let reads = 0;
		server.use(
			http.get('/workspaces/{id}/favorites', ({ response }) => {
				reads++;
				if (reads === 1)
					return HttpResponse.json({ code: 'internal', message: 'down' }, { status: 500 });
				return response(200).json({ data: [] });
			})
		);
		mount();
		const star = await screen.findByRole('button', { name: 'Favorite Revenue' });
		await waitFor(() =>
			expect(star.getAttribute('title')).toBe('Could not load your favorites. Click to try again.')
		);
		expect((star as HTMLButtonElement).disabled).toBe(false);
		await fireEvent.click(star);
		await waitFor(() => expect(star.getAttribute('title')).toBe('Add to favorites'));
		expect(reads).toBe(2);
	});
});
