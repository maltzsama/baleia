<script lang="ts">
	import { page } from '$app/state';
	import ConnectionDetail from './ConnectionDetail.svelte';

	const connectionId = $derived(page.params.connection_id);
</script>

{#if connectionId}
	{#key connectionId}
		<ConnectionDetail {connectionId} />
	{/key}
{/if}
