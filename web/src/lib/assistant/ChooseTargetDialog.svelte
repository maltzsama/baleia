<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';
	import type { SqlTarget } from './openSql';

	// Where the assistant's SQL opens when the workspace has several targets and
	// no default (#1271): the person says, so it never lands on a guess.
	let {
		open = $bindable(false),
		targets,
		onchoose
	}: {
		open?: boolean;
		targets: SqlTarget[];
		onchoose: (target: SqlTarget) => void;
	} = $props();

	let value = $state('');

	$effect(() => {
		if (open) value = '';
	});

	const options = $derived(
		targets.map((item) => ({
			value: item.binding_id,
			label: `${item.engine_name} · ${item.engine_catalog_name}`
		}))
	);

	function choose() {
		const target = targets.find((item) => item.binding_id === value);
		if (!target) return;
		open = false;
		onchoose(target);
	}
</script>

<Modal bind:open title={m.assistant_choose_target_title()}>
	<div class="flex flex-col gap-3">
		<p class="text-xs text-text-muted">{m.assistant_choose_target_hint()}</p>
		<Select
			label={m.assistant_choose_target_label()}
			bind:value
			{options}
			placeholder={m.assistant_choose_target_placeholder()}
		/>
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (open = false)}>{m.common_cancel()}</Button>
			<Button variant="primary" disabled={!value} onclick={choose}>
				{m.assistant_message_open_in_workbench()}
			</Button>
		</div>
	{/snippet}
</Modal>
