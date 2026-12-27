<script lang="ts">
	import { untrack } from 'svelte';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import { engineReadiness, type EngineReadiness } from './admin.js';

	let { engineId }: { engineId: string } = $props();

	let readiness = $state<EngineReadiness | null>(null);
	let loading = $state(true);
	let error = $state('');
	// The answer of a previous engine must not land on this one.
	let generation = 0;

	const reasons: Record<NonNullable<EngineReadiness['code']>, () => string> = {
		user_sign_in_required: () => m.engines_readiness_sign_in_required(),
		user_token_expired: () => m.engines_readiness_token_expired(),
		user_token_client_mismatch: () => m.engines_readiness_client_mismatch(),
		user_token_unsupported: () => m.engines_readiness_token_unsupported(),
		no_catalog: () => m.engines_readiness_no_catalog(),
		refused: () => m.engines_readiness_refused(),
		unreachable: () => m.engines_readiness_unreachable(),
		timeout: () => m.engines_readiness_timeout()
	};

	async function load() {
		const mine = ++generation;
		loading = true;
		error = '';
		try {
			const next = await engineReadiness(engineId);
			if (mine === generation) readiness = next;
		} catch (e) {
			if (mine === generation) error = apiErrorMessage(e);
		} finally {
			if (mine === generation) loading = false;
		}
	}

	$effect(() => {
		if (!engineId) return;
		untrack(() => {
			readiness = null;
			void load();
		});
	});
</script>

{#if error}
	<div class="mb-4">
		<ErrorState title={m.engines_readiness_load_failed()} message={error} onretry={load} />
	</div>
{:else if !readiness}
	<div class="mb-4" role="status" aria-label={m.engines_readiness_loading()}>
		<Skeleton class="h-14 w-full" />
	</div>
{:else if readiness.state !== 'not_applicable'}
	<section
		class="mb-4 rounded-lg border bg-bg-panel p-4 {readiness.state === 'blocked'
			? 'border-danger'
			: readiness.state === 'not_checked'
				? 'border-amber-500'
				: 'border-success'}"
		aria-live="polite"
	>
		<h2 class="text-[13px] font-semibold">
			{readiness.state === 'blocked'
				? m.engines_readiness_blocked()
				: readiness.state === 'not_checked'
					? m.engines_readiness_not_checked()
					: m.engines_readiness_ready()}
		</h2>
		<p class="mt-1 text-[12px]">
			{#if readiness.state === 'blocked'}
				{m.engines_readiness_blocked_reason()}
			{:else if readiness.state === 'not_checked' && readiness.code}
				{reasons[readiness.code]()}
			{:else if readiness.state === 'ready'}
				{m.engines_readiness_ready_body()}
			{/if}
		</p>
		<div class="mt-2">
			<Button {loading} disabled={loading} onclick={load}>
				{m.engines_readiness_check_again()}
			</Button>
		</div>
	</section>
{/if}
