<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import type { Snippet } from 'svelte';
	import Button from '../Button.svelte';
	import Checkbox from '../Checkbox.svelte';
	import Modal from '../Modal.svelte';
	import CopyButton from './CopyButton.svelte';

	let {
		open = $bindable(false),
		secret,
		title = m.onetimesecret_copy_this_secret_now(),
		onacknowledge,
		details
	}: {
		open?: boolean;
		secret: string;
		title?: string;
		onacknowledge?: () => void;
		/** What to do with the secret, shown below it (for example where to send it). */
		details?: Snippet;
	} = $props();

	let acknowledged = $state(false);

	// Every way of closing ends here (Done, Esc, the close button, the parent),
	// so the secret never stays in the parent's state (#1241).
	function finish() {
		acknowledged = false;
		onacknowledge?.();
	}

	// Esc and the close button ask first while the secret was not copied.
	const discard = {
		get title() {
			return m.onetimesecret_close_title();
		},
		get message() {
			return m.onetimesecret_close_message();
		},
		get keep() {
			return m.onetimesecret_close_keep();
		},
		get confirm() {
			return m.onetimesecret_close_confirm();
		}
	};
</script>

<Modal bind:open {title} dirty={!acknowledged} {discard} onclose={finish}>
	<div class="flex flex-col gap-3 text-[13px]">
		<p class="text-text-muted">{m.common_this_value_is_shown_once_and_is_never_stor()}</p>
		<div
			class="flex items-center gap-2 rounded-md border border-border bg-bg-toolbar px-3 py-2 font-mono text-xs"
		>
			<span class="flex-1 break-all">{secret}</span>
			<CopyButton value={secret} label={m.onetimesecret_secret()} />
		</div>
		{@render details?.()}
		<Checkbox bind:checked={acknowledged} label={m.common_i_have_copied_this_value()} />
	</div>
	{#snippet footer()}
		<Button variant="primary" onclick={() => (open = false)} disabled={!acknowledged}>
			{m.common_done()}
		</Button>
	{/snippet}
</Modal>
