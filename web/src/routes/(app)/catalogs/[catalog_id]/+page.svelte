<script lang="ts">
	import { page } from '$app/state';
	import CatalogDetail from './CatalogDetail.svelte';

	const catalogId = $derived(page.params.catalog_id);
</script>

{#if catalogId}
	{#key catalogId}
		<CatalogDetail {catalogId} />
	{/key}
{/if}
