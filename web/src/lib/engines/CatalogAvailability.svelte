<script lang="ts">
	import { untrack } from 'svelte';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { can } from '#lib/authz/can.js';
	import { bindingRemediation, getCatalog, updateBinding } from '#lib/catalogs/admin.js';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import { checkEngineCatalog, listEngines, type CatalogBinding, type Engine } from './admin.js';

	// Whether an engine that follows a connection (ADR 0032) can reach the
	// catalog of a binding, why not, and what an administrator may do about it.
	let {
		engine,
		binding,
		onchanged
	}: {
		engine: Engine;
		binding: CatalogBinding;
		onchanged: () => Promise<void>;
	} = $props();

	// Why the engine was not asked, when the reason is the caller's own account.
	const accountCodes = [
		'user_sign_in_required',
		'user_token_expired',
		'user_token_client_mismatch',
		'user_token_unsupported'
	];

	const withheld = $derived(!!binding.withheld_reason);
	const missing = $derived(binding.last_error_code === 'catalog_not_on_engine');
	// Writing a binding takes write access to its engine as well.
	const mayUpdate = $derived(can(engine, 'update') && can(binding, 'update'));
	const maySync = $derived(can(engine, 'update') && can(binding, 'sync'));

	let catalogDisabled = $state<boolean | null>(null);
	let elsewhere = $state<string[]>([]);
	let confirmOpen = $state(false);
	let checking = $state(false);
	let checkError = $state('');

	// Names the engines without a followed connection that still serve a
	// withheld catalog.
	async function explain(catalogId: string, isWithheld: boolean) {
		const [catalog, engines] = await Promise.all([
			getCatalog(catalogId),
			isWithheld ? listEngines() : Promise.resolve([])
		]);
		catalogDisabled = catalog.enabled === false;
		const others = new Set(
			engines.filter((e) => e.enabled && !e.catalog_connection_id).map((e) => e.id)
		);
		elsewhere = catalog.bindings
			.filter((b) => b.lifecycle_state === 'active' && others.has(b.engine.id))
			.map((b) => b.engine.name);
	}

	$effect(() => {
		const id = binding.catalog_id;
		const isWithheld = withheld;
		if (binding.enabled && !isWithheld) return;
		untrack(() => {
			// Without the catalog the reason stands, with no more detail.
			explain(id, isWithheld).catch(() => (catalogDisabled = false));
		});
	});

	async function check() {
		checking = true;
		checkError = '';
		try {
			const checked = await checkEngineCatalog(binding.id ?? '');
			await onchanged();
			const code = checked.last_error_code;
			if (code && code !== 'catalog_not_on_engine') {
				checkError = accountCodes.includes(code)
					? apiErrorMessage({ code })
					: m.engines_catalog_check_unknown();
			}
		} catch (e) {
			checkError = apiErrorMessage(e);
		} finally {
			checking = false;
		}
	}

	async function toggle() {
		await updateBinding(binding.id ?? '', { enabled: !binding.enabled });
		await onchanged();
	}
</script>

<div class="flex flex-col items-start gap-1">
	{#if !binding.enabled}
		<p>
			{catalogDisabled
				? m.engines_catalog_disabled()
				: catalogDisabled === false
					? m.engines_catalog_taken_off()
					: m.engines_catalog_off()}
		</p>
	{:else if withheld}
		<p class="text-danger">{m.engines_catalog_withheld()}</p>
		{#if elsewhere.length > 0}
			<p>{m.engines_catalog_available_on({ engines: elsewhere.join(', ') })}</p>
		{/if}
	{:else if missing}
		<p class="text-danger">{bindingRemediation(binding.last_error_code)}</p>
	{:else}
		<p>
			{binding.sync_status === 'synced'
				? m.engines_catalog_available()
				: m.engines_catalog_not_checked()}
		</p>
	{/if}
	{#if checkError}
		<p class="text-danger" role="alert">{checkError}</p>
	{/if}
	<div class="flex gap-2">
		{#if maySync && binding.enabled && !withheld}
			<Button loading={checking} disabled={checking} onclick={check}>
				{m.engines_catalog_check()} <span class="sr-only">{binding.engine_catalog_name}</span>
			</Button>
		{/if}
		{#if mayUpdate && (binding.enabled || catalogDisabled === false)}
			<Button onclick={() => (confirmOpen = true)}>
				{binding.enabled ? m.engines_catalog_take_off() : m.engines_catalog_put_back()}
				<span class="sr-only">{binding.engine_catalog_name}</span>
			</Button>
		{/if}
	</div>
</div>

<ConfirmDialog
	bind:open={confirmOpen}
	title={binding.enabled ? m.engines_catalog_take_off_title() : m.engines_catalog_put_back_title()}
	resourceName={binding.engine_catalog_name}
	confirmLabel={binding.enabled ? m.engines_catalog_take_off() : m.engines_catalog_put_back()}
	danger={binding.enabled}
	consequences={binding.enabled
		? [
				m.engines_catalog_take_off_queries(),
				m.engines_catalog_take_off_stays_off(),
				m.engines_catalog_take_off_keeps()
			]
		: [m.engines_catalog_put_back_queries()]}
	onconfirm={toggle}
/>
