<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';

	// How to swap a credential without breaking whatever uses it (#1275).
	const id = $props.id();
</script>

<section
	class="rounded-lg border border-border bg-bg-toolbar px-3 py-2 text-[12px]"
	aria-labelledby="{id}-title"
>
	<h2 id="{id}-title" class="font-semibold">{m.credential_replace_title()}</h2>
	<ol class="mt-1 list-decimal pl-5 text-text-muted">
		<li>{m.credential_replace_create()}</li>
		<li>{m.credential_replace_update()}</li>
		<li>{m.credential_replace_verify_new()}</li>
		<li>{m.credential_replace_check()}</li>
		<li>{m.credential_replace_revoke()}</li>
	</ol>
</section>
