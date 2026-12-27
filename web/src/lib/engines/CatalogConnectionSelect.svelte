<script lang="ts">
	import { onMount } from 'svelte';
	import { resolve } from '$app/paths';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { listConnections, type CatalogConnection } from '#lib/connections/api.js';
	import { m } from '#lib/paraglide/messages.js';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';

	let {
		types,
		value = $bindable(''),
		disabled = false
	}: {
		/** The connection types the engine takes its catalogs from. */
		types: string[];
		value?: string;
		disabled?: boolean;
	} = $props();

	let connections = $state<CatalogConnection[]>();
	let error = $state('');

	// The server takes only a connection the caller may change.
	const usable = $derived(
		(connections ?? []).filter(
			(connection) =>
				types.includes(connection.type) && connection.allowed_actions.includes('update')
		)
	);

	async function load() {
		error = '';
		try {
			connections = await listConnections();
		} catch (e) {
			error = apiErrorMessage(e);
		}
	}

	onMount(load);
</script>

{#if error}
	<ErrorState title={m.engines_could_not_load_connections()} message={error} onretry={load} />
{:else if !connections}
	<div role="status" aria-label={m.engines_loading_connections()}>
		<Skeleton class="h-9 w-full" />
	</div>
{:else if usable.length === 0}
	<p role="status">
		{m.engines_no_catalog_connection()}
		<a class="text-primary underline" href={resolve('connections/new')}>
			{m.engines_add_a_connection()}
		</a>
	</p>
{:else}
	<Select
		label={`${m.engines_catalog_connection()} *`}
		bind:value
		placeholder={m.connections_providerform_choose()}
		options={usable.map((connection) => ({ value: connection.id, label: connection.name }))}
		{disabled}
	/>
{/if}
