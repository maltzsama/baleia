<script lang="ts">
	import { checkStatusLabel } from '#lib/i18n/enumLabel.js';
	import { m } from '#lib/paraglide/messages.js';
	import Badge from '#lib/ui/Badge.svelte';
	import type { TestResult } from './api';

	let { result }: { result: TestResult } = $props();

	/** What to fix for a bounded error code; nothing for a code this build does not know. */
	function fix(code: string | null | undefined): string | null {
		switch (code) {
			case 'unreachable':
				return m.conntest_fix_unreachable();
			case 'tls':
				return m.conntest_fix_tls();
			case 'auth_failed':
				return m.conntest_fix_auth_failed();
			case 'forbidden':
				return m.conntest_fix_forbidden();
			case 'not_found':
				return m.conntest_fix_not_found();
			case 'timeout':
				return m.conntest_fix_timeout();
			case 'provider_unsupported':
				return m.conntest_fix_provider_unsupported();
			case 'connection_denied_network':
				return m.conntest_fix_connection_denied_network();
			case 'engine_unavailable':
				return m.conntest_fix_engine_unavailable();
			case 'internal':
				return m.conntest_fix_internal();
			default:
				return null;
		}
	}

	const checks = $derived(result.checks ?? []);
	// The result's own code explains the first check that failed.
	const firstFailed = $derived(checks.find((check) => !check.ok && !check.skipped));
</script>

<div class="flex flex-col gap-2 text-[12px]" role="status">
	<p class="font-semibold">
		{result.success ? m.connections_all_checks_passed() : m.connections_checks_failed()}
		<span class="ml-1 font-normal text-text-muted">
			{m.common_milliseconds({ value: result.latency_ms })}
		</span>
	</p>
	{#if result.error_message}<p class="text-danger">{result.error_message}</p>{/if}
	<ul class="flex flex-col gap-2">
		{#each checks as check (check.name)}
			{@const state = check.skipped ? 'skipped' : check.ok ? 'ok' : 'failed'}
			{@const hint =
				state === 'failed'
					? (fix(check.error_code) ?? (check === firstFailed ? fix(result.error_code) : null))
					: state === 'skipped'
						? m.conntest_skipped_hint()
						: null}
			<li class="flex flex-col gap-0.5">
				<div class="flex items-start gap-2">
					<Badge tone={state === 'skipped' ? 'neutral' : state === 'ok' ? 'success' : 'danger'}>
						{checkStatusLabel(state)}
					</Badge>
					<span class="font-mono">{check.name}</span>
					{#if check.detail}<span class="text-text-muted">{check.detail}</span>{/if}
				</div>
				{#if hint}<p class="ml-1 text-text-muted">{hint}</p>{/if}
			</li>
		{/each}
	</ul>
</div>
