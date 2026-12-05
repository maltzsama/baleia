import { describe, expect, it } from 'vitest';
import { trackChanges } from './changes.svelte';

describe('trackChanges', () => {
	it('is clean until a field differs from the baseline, and clean again once marked', () => {
		const cleanup = $effect.root(() => {
			let name = $state('a');
			const tags = $state<string[]>([]);
			const changes = trackChanges(() => ({ name, tags }));

			expect(changes.dirty).toBe(false);
			name = 'b';
			expect(changes.dirty).toBe(true);
			name = 'a';
			expect(changes.dirty).toBe(false);

			tags.push('x');
			expect(changes.dirty).toBe(true);
			changes.markClean();
			expect(changes.dirty).toBe(false);
		});
		cleanup();
	});
});
