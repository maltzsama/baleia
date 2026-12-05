<script lang="ts">
	import { asset } from '$app/paths';

	let { class: className = 'h-7 w-7' }: { class?: string } = $props();
</script>

<!-- Decorative: the surrounding link or heading carries the Baleia name. -->
<img src={asset('baleia.svg')} alt="" class={className} />
