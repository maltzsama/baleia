<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import { m } from '#lib/paraglide/messages.js';
	import { apiErrorMessage } from '#lib/api/client.js';
	import Button from '../Button.svelte';
	import ErrorState from '../ErrorState.svelte';
	import Input from '../Input.svelte';
	import Modal from '../Modal.svelte';

	let {
		open = $bindable(false),
		title,
		resourceName,
		consequences = [],
		loadConsequences,
		blocked = false,
		confirmLabel = m.confirmdialog_confirm(),
		typeToConfirm = false,
		danger = true,
		titleNamesResource = false,
		details,
		size = 'md',
		onconfirm
	}: {
		open?: boolean;
		title: string;
		resourceName: string;
		consequences?: string[];
		/**
		 * Loads the consequences when the dialog opens, so the counts are the
		 * current ones (#1164). Confirmation waits for it.
		 */
		loadConsequences?: () => Promise<string[]>;
		/** The consequences show that the action cannot proceed: keep it locked. */
		blocked?: boolean;
		confirmLabel?: string;
		typeToConfirm?: boolean;
		danger?: boolean;
		/** The title already says which resource this is, so the dialog does not repeat it. */
		titleNamesResource?: boolean;
		/** Extra content under the consequences, such as a link to what blocks the action. */
		details?: Snippet;
		/** Wider for content such as a list of changes. */
		size?: 'md' | 'lg' | 'xl';
		onconfirm: () => Promise<void>;
	} = $props();

	let typed = $state('');
	let busy = $state(false);
	let error = $state('');
	/** The freshly loaded consequences; null until the first load resolves. */
	let fresh = $state<string[] | null>(null);
	let loadingConsequences = $state(false);
	let consequencesError = $state('');
	/** Invalidates an in-flight load when the dialog closes or reloads. */
	let loadGeneration = 0;

	// Without a loader the consequences are the ones the caller passed.
	const items = $derived(loadConsequences ? (fresh ?? []) : consequences);
	// Confirming without knowing what it affects is not allowed: the loader
	// holds the button until it has answered, or until a retry succeeds.
	const awaitingConsequences = $derived(
		!!loadConsequences && (loadingConsequences || fresh === null || !!consequencesError)
	);
	// The dialog always says what it affects (#1222). The typed-confirmation label
	// says it in visible text, and so does a title the caller marks as naming the
	// resource, so the line below is left out there instead of repeating it. A
	// title is never guessed at: "Delete table" does not name a table called "table".
	const namesResource = $derived(!!resourceName.trim() && !typeToConfirm && !titleNamesResource);
	const canConfirm = $derived(
		!blocked && (!typeToConfirm || typed === resourceName) && !awaitingConsequences
	);

	async function refreshConsequences(load: () => Promise<string[]>) {
		const generation = ++loadGeneration;
		loadingConsequences = true;
		consequencesError = '';
		fresh = null;
		try {
			const next = await load();
			if (generation === loadGeneration) fresh = next;
		} catch (e) {
			if (generation === loadGeneration)
				consequencesError = apiErrorMessage(e, m.confirmdialog_could_not_load_consequences());
		} finally {
			if (generation === loadGeneration) loadingConsequences = false;
		}
	}

	// Every open fetches the consequences again: whatever the page loaded can
	// be stale by the time someone decides to delete (#1164). The loader is
	// read untracked so a caller re-rendering does not refetch in a loop.
	$effect(() => {
		// Typed text and an error belong to one open: neither may reach the next
		// one, which can be for another resource (#1222).
		untrack(() => {
			typed = '';
			error = '';
		});
		if (!open) {
			untrack(() => {
				loadGeneration++;
				fresh = null;
				consequencesError = '';
				loadingConsequences = false;
			});
			return;
		}
		const load = untrack(() => loadConsequences);
		if (load) untrack(() => void refreshConsequences(load));
	});

	async function confirm() {
		if (!canConfirm || busy) return;
		busy = true;
		error = '';
		try {
			await onconfirm();
			open = false;
			typed = '';
		} catch (e) {
			error = apiErrorMessage(e, m.confirmdialog_the_action_failed());
		} finally {
			busy = false;
		}
	}
</script>

<Modal bind:open {title} {size}>
	<div class="flex flex-col gap-3 text-[13px]">
		{#if namesResource}
			<p class="break-words">
				<span class="text-text-muted">{m.confirmdialog_affects()}</span>
				<strong class="font-semibold">{resourceName}</strong>
			</p>
		{/if}
		{#if loadingConsequences}
			<p role="status" class="text-text-muted">{m.confirmdialog_loading_consequences()}</p>
		{:else if consequencesError}
			<ErrorState
				title={m.confirmdialog_could_not_load_consequences()}
				message={consequencesError}
				onretry={() => {
					if (loadConsequences) void refreshConsequences(loadConsequences);
				}}
			/>
		{:else if items.length}
			<ul class="list-disc pl-5 leading-[1.55] text-text-muted">
				{#each items as item (item)}
					<li>{item}</li>
				{/each}
			</ul>
		{/if}
		{#if details}
			{@render details()}
		{/if}
		{#if typeToConfirm}
			<Input label={m.confirmdialog_type_to_confirm({ resourceName })} bind:value={typed} />
		{/if}
		{#if error}
			<p class="text-danger">{error}</p>
		{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (open = false)} disabled={busy}>{m.common_cancel()}</Button>
			<Button
				variant={danger ? 'danger' : 'primary'}
				onclick={confirm}
				disabled={!canConfirm || busy}
				loading={busy}
			>
				{confirmLabel}
			</Button>
		</div>
	{/snippet}
</Modal>
