<script lang="ts">
	import type { components } from '#lib/api/schema.js';
	import { checkStatusLabel } from '#lib/i18n/enumLabel.js';
	import { m } from '#lib/paraglide/messages.js';
	import Badge from '#lib/ui/Badge.svelte';

	type Result = components['schemas']['IdentityProviderTestResult'];

	let { result }: { result: Result } = $props();

	/** The name of a check people read; a check this build does not know keeps its own. */
	function checkLabel(name: string): string {
		switch (name) {
			case 'discovery':
				return m.idtest_check_discovery();
			case 'jwks':
				return m.idtest_check_jwks();
			case 'client_credentials':
				return m.idtest_check_client_credentials();
			case 'config':
				return m.idtest_check_config();
			case 'tls':
				return m.idtest_check_tls();
			case 'service_bind':
				return m.idtest_check_service_bind();
			case 'user_search':
				return m.idtest_check_user_search();
			default:
				return name;
		}
	}

	/** What to fix for a bounded message code; null for one this build does not know. */
	function hint(code: string | undefined): string | null {
		switch (code) {
			case 'discovery_failed':
				return m.idtest_hint_discovery_failed();
			case 'jwks_uri_missing':
				return m.idtest_hint_jwks_uri_missing();
			case 'jwks_unreachable':
				return m.idtest_hint_jwks_unreachable();
			case 'grant_not_supported':
				return m.idtest_hint_grant_not_supported();
			case 'client_credentials_failed':
				return m.idtest_hint_client_credentials_failed();
			case 'connection_denied_network':
				return m.idtest_hint_connection_denied_network();
			case 'empty_configuration':
				return m.idtest_hint_empty_configuration();
			case 'tls_handshake_failed':
				return m.idtest_hint_tls_handshake_failed();
			case 'service_bind_failed':
				return m.idtest_hint_service_bind_failed();
			case 'no_test_username':
				return m.idtest_hint_no_test_username();
			case 'invalid_user_filter':
				return m.idtest_hint_invalid_user_filter();
			case 'search_failed':
				return m.idtest_hint_search_failed();
			case 'user_not_found':
				return m.idtest_hint_user_not_found();
			default:
				return null;
		}
	}
</script>

<div class="flex flex-col gap-2 text-[12px]" role="status">
	<p class="font-semibold">{result.ok ? m.idtest_passed() : m.idtest_failed()}</p>
	<ul class="flex flex-col gap-2">
		{#each result.checks as check (check.name)}
			<li class="flex flex-col gap-0.5">
				<div class="flex items-center gap-2">
					<Badge
						tone={check.status === 'ok'
							? 'success'
							: check.status === 'failed'
								? 'danger'
								: 'neutral'}
					>
						{checkStatusLabel(check.status)}
					</Badge>
					<span class="font-medium">{checkLabel(check.name)}</span>
				</div>
				{#if check.message}
					<p class="ml-1 text-text-muted">{hint(check.message) ?? check.message}</p>
				{/if}
			</li>
		{/each}
	</ul>
</div>
