<script lang="ts">
	import { untrack } from 'svelte';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { resolve } from '$app/paths';
	import { engineReadiness, type EngineReadiness } from '#lib/engines/admin.js';
	import { loadEngines } from '#lib/engines/client.js';
	import { describeError } from '#lib/errors/catalog.js';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';

	// `engineId` is empty for an engine that serves everyone alike: nothing is asked.
	let { engineId, engine }: { engineId: string; engine: string } = $props();

	// One question per engine while the workbench is open, whichever tab shows it.
	let answers = $state<Record<string, EngineReadiness>>({});
	let checking = $state<Record<string, boolean>>({});
	// Blocked engines whose page the user may open.
	let viewable = $state<Record<string, boolean>>({});
	const asked: Record<string, true> = {};
	// Engines whose last question got no answer from Baleia.
	let unanswered = $state<Record<string, boolean>>({});

	async function check(id: string) {
		asked[id] = true;
		checking[id] = true;
		try {
			answers[id] = await engineReadiness(id);
			unanswered[id] = false;
			if (answers[id].state !== 'blocked') return;
			// GET /engines lists only what the user may open; without it, no link.
			viewable[id] = (await loadEngines().catch(() => [])).some((e) => e.id === id);
		} catch {
			unanswered[id] = true;
		} finally {
			checking[id] = false;
		}
	}

	$effect(() => {
		const id = engineId;
		if (id && !asked[id]) untrack(() => void check(id));
	});

	const answer = $derived(answers[engineId]);
	const code = $derived(answer?.state === 'not_checked' ? answer.code : undefined);
	const about = $derived(code?.startsWith('user_') ? describeError(code) : null);
	const failed = $derived(
		unanswered[engineId]
			? m.workbench_engine_check_failed({ engine })
			: code === 'unreachable'
				? m.workbench_engine_unreachable({ engine })
				: code === 'timeout'
					? m.workbench_engine_timeout({ engine })
					: code === 'refused'
						? m.workbench_engine_refused({ engine })
						: ''
	);
</script>

<div role="status">
	{#if failed || about || answer?.state === 'blocked'}
		<div
			class="flex flex-wrap items-center gap-2 border-b border-border bg-bg-toolbar px-3 py-1 text-[11px]"
		>
			<TriangleAlertIcon class="size-3.5 shrink-0" aria-hidden="true" />
			{#if failed}
				<p>{failed}</p>
				<Button loading={checking[engineId]} onclick={() => check(engineId)}>
					{m.engines_readiness_check_again()}
				</Button>
			{:else if about}
				<p>
					<strong>{about.title}.</strong>
					{about.explanation}
					{about.remediation}
				</p>
			{:else}
				<p>{m.workbench_engine_blocked({ engine })}</p>
				{#if viewable[engineId]}
					<a class="font-semibold underline" href={resolve(`engines/${engineId}`)}>
						{m.workbench_engine_open()}
					</a>
				{/if}
			{/if}
		</div>
	{/if}
</div>
