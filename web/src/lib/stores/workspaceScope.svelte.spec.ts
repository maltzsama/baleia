import { flushSync } from 'svelte';
import { describe, expect, it } from 'vitest';
import { makeWorkspace } from '../../test/factories';
import { workspaceStore } from './workspace.svelte';
import { watchWorkspace } from './workspaceScope.svelte';

const A = '00000000-0000-0000-0000-0000000000a1';
const B = '00000000-0000-0000-0000-0000000000b2';

function watch(alsoWhen?: () => unknown) {
	const calls: [string, string | null][] = [];
	const stop = $effect.root(() => {
		watchWorkspace((id, previous) => calls.push([id, previous]), alsoWhen);
	});
	flushSync();
	return { calls, stop };
}

describe('watchWorkspace', () => {
	it('reports the first workspace as the initial load and a later one as a switch', () => {
		workspaceStore.select(makeWorkspace({ id: A }));
		const { calls, stop } = watch();
		expect(calls).toEqual([[A, null]]);

		workspaceStore.select(makeWorkspace({ id: B }));
		flushSync();
		expect(calls.at(-1)).toEqual([B, A]);
		stop();
	});

	it('does not report the same workspace reloaded as a new object', () => {
		workspaceStore.select(makeWorkspace({ id: A }));
		const { calls, stop } = watch();

		workspaceStore.select(makeWorkspace({ id: A, name: 'renamed' }));
		flushSync();
		expect(calls).toEqual([[A, null]]);
		stop();
	});

	it('runs again when the extra value changes, for the same workspace', () => {
		workspaceStore.select(makeWorkspace({ id: A }));
		let flag = $state(false);
		const { calls, stop } = watch(() => flag);

		flag = true;
		flushSync();
		expect(calls).toEqual([
			[A, null],
			[A, A]
		]);
		stop();
	});
});
