<script lang="ts">
	import { untrack } from 'svelte';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { can } from '#lib/authz/can.js';
	import {
		bindingRemediation,
		getCatalog,
		updateBinding,
		type CatalogSummary
	} from '#lib/catalogs/admin.js';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import { checkEngineCatalog, type CatalogBinding, type Engine } from './admin.js';

	// Whether an engine that follows a connection (ADR 0032) can reach the
	// catalog of a binding, why not, and what an administrator may do about it.
	let {
		engine,
		binding,
		engines,
		onchanged
	}: {
		engine: Engine;
		binding: CatalogBinding;
		// Every engine, read once for all the rows; empty when none is withheld.
		engines: Promise<Engine[]>;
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
	let detailsFailed = $state(false);
	let retrying = $state(false);
	let lookup = 0;

	// Names the engines without a followed connection that still serve a
	// withheld catalog.
	async function explain(catalogId: string, isWithheld: boolean) {
		const current = ++lookup;
		try {
			const [catalog, all] = await Promise.all([
				getCatalog(catalogId),
				isWithheld ? engines : Promise.resolve([])
			]);
			if (current !== lookup) return;
			detailsFailed = false;
			catalogDisabled = catalog.enabled === false;
			elsewhere = servedBy(catalog, all);
		} catch {
			if (current !== lookup) return;
			// Not known: the row must not claim that somebody took it off.
			detailsFailed = true;
			catalogDisabled = null;
			elsewhere = [];
		}
	}

	function servedBy(catalog: CatalogSummary, all: Engine[]): string[] {
		const others = new Set(
			all.filter((e) => e.enabled && !e.catalog_connection_id).map((e) => e.id)
		);
		return catalog.bindings
			.filter((b) => b.lifecycle_state === 'active' && others.has(b.engine.id))
			.map((b) => b.engine.name);
	}

	$effect(() => {
		const id = binding.catalog_id;
		const isWithheld = withheld;
		// An answer still on its way is about the binding as it was.
		lookup++;
		if (binding.enabled && !isWithheld) {
			detailsFailed = false;
			return;
		}
		untrack(() => void explain(id, isWithheld));
	});

	// Reads the page's data again, which starts the lookup of every row.
	async function retry() {
		retrying = true;
		try {
			await onchanged();
		} catch {
			detailsFailed = true;
		} finally {
			retrying = false;
		}
	}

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
	{#if detailsFailed}
		<p class="text-danger" role="alert">{m.engines_catalog_details_failed()}</p>
	{/if}
	{#if checkError}
		<p class="text-danger" role="alert">{checkError}</p>
	{/if}
	<div class="flex gap-2">
		{#if detailsFailed}
			<Button loading={retrying} disabled={retrying} onclick={retry}>
				{m.common_retry()} <span class="sr-only">{binding.engine_catalog_name}</span>
			</Button>
		{/if}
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
