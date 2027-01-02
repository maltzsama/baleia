<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import XIcon from '@lucide/svelte/icons/x';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import {
		ColumnTagsError,
		isValidTag,
		updateColumnTags,
		type ColumnTagUpdate
	} from './column-tags.js';

	// The page re-creates the editor on every opening, so the form starts from
	// the column it was opened for (like the policy editor).
	let {
		open = $bindable(false),
		catalogId,
		schema,
		table,
		column,
		knownTags = [],
		onSaved,
		onReload
	}: {
		open?: boolean;
		catalogId: string;
		schema: string;
		table: string;
		/** `tagsError` is set when the stored value cannot be read: saving repairs it. */
		column: { name: string; tags: string[]; tagsError?: string | null };
		knownTags?: string[];
		onSaved?: () => void;
		/** Re-reads the table and returns the column's fresh tags and read error. */
		onReload?: () => Promise<{ tags: string[]; tagsError: string | null } | null>;
	} = $props();

	function sameSet(a: readonly string[], b: readonly string[]): boolean {
		if (a.length !== b.length) return false;
		const sa = [...a].sort();
		const sb = [...b].sort();
		return sa.every((value, index) => value === sb[index]);
	}

	function asError(e: unknown): unknown {
		if (e instanceof ColumnTagsError) return e.body;
		return e ?? { code: 'internal' };
	}

	const uid = $props.id();
	const initial = untrack(() => ({
		tags: [...column.tags].sort(),
		tagsError: column.tagsError ?? null
	}));
	let draft = $state<string[]>([...initial.tags]);
	let basedOn = $state<string[]>([...initial.tags]);
	let tagsError = $state<string | null>(initial.tagsError);
	let input = $state('');
	let inputError = $state('');
	let error = $state<unknown>(null);
	let busy = $state(false);
	let confirmRemove = $state(false);
	let confirmRepair = $state(false);
	// Set on a conflict and cleared only when a reread succeeds, so a failed
	// reread keeps the action available.
	let needsRead = $state(false);
	// The column disappeared between the save attempt and the reread.
	let gone = $state(false);
	// A late answer must not write to a dialog that was unmounted (a new session
	// opened for another column) or close it.
	let destroyed = false;
	onDestroy(() => {
		destroyed = true;
	});

	// An unreadable stored value has no baseline to compare against; saving is
	// the repair path (it names no based_on), even when the list stays empty.
	const edited = $derived(!sameSet(draft, basedOn));
	const changed = $derived(!!tagsError || edited);
	const removed = $derived(basedOn.filter((tag) => !draft.includes(tag)));
	// The confirmation names the tags the column ends up with, since the list
	// in the editor is behind the dialog.
	const repairConsequence = $derived(
		draft.length > 0
			? m.column_tags_repair_consequence_tags({ tags: draft.join(', ') })
			: m.column_tags_repair_consequence_empty()
	);
	const suggestions = $derived(knownTags.filter((tag) => !draft.includes(tag)));

	function isConcurrentChange(failure: unknown): boolean {
		return (
			!!failure &&
			typeof failure === 'object' &&
			(failure as { code?: string }).code === 'concurrent_change'
		);
	}

	function addTag(raw: string) {
		if (busy) return;
		const tag = raw.trim();
		if (!tag) {
			input = '';
			inputError = '';
			return;
		}
		if (!isValidTag(tag)) {
			inputError = m.column_tags_invalid_tag();
			return;
		}
		inputError = '';
		if (!draft.includes(tag)) draft = [...draft, tag].sort();
		input = '';
	}

	function removeTag(tag: string) {
		if (busy) return;
		draft = draft.filter((value) => value !== tag);
	}

	async function persist() {
		if (busy) return;
		busy = true;
		error = null;
		const notify = onSaved;
		try {
			const update: ColumnTagUpdate = { name: column.name, tags: [...draft].sort() };
			// A stored value that cannot be read has no matching baseline: omit
			// based_on so this write repairs it (UpdateTableColumnTags).
			if (!tagsError) update.based_on = [...basedOn];
			await updateColumnTags(catalogId, schema, table, [update]);
			if (!destroyed) open = false;
			notify?.();
		} catch (e) {
			const failure = asError(e);
			if (isConcurrentChange(failure)) needsRead = true;
			report(failure);
		} finally {
			busy = false;
		}
	}

	async function save() {
		if (busy || !changed || gone || needsRead) return;
		// A repair write names no based_on, so it replaces whatever the catalog
		// holds now; ask first.
		if (tagsError) {
			confirmRepair = true;
			return;
		}
		// FD4: removing a tag can show the column; ask with the consequences.
		if (removed.length > 0) {
			confirmRemove = true;
			return;
		}
		await persist();
	}

	async function readAgain() {
		if (busy) return;
		busy = true;
		try {
			const fresh = await onReload?.();
			if (destroyed) return;
			if (fresh) {
				tagsError = fresh.tagsError;
				basedOn = [...fresh.tags].sort();
				draft = [...fresh.tags].sort();
				gone = false;
			} else {
				gone = true;
			}
			needsRead = false;
			error = null;
		} catch (e) {
			report(asError(e));
		} finally {
			busy = false;
		}
	}

	// If the dialog is no longer open (the table changed or a new session opened
	// while the request was in flight), keep the failure visible in a toast.
	function report(failure: unknown) {
		if (!destroyed && open) error = failure;
		else toasts.error(apiErrorMessage(failure));
	}
</script>

<Modal
	bind:open
	title={m.column_tags_title({ column: column.name })}
	dirty={edited}
	locked={busy}
	onclose={() => {
		error = null;
		inputError = '';
	}}
>
	<div class="flex flex-col gap-4 text-[12px]">
		<p class="text-[11px] text-slate-600 dark:text-slate-300">{m.column_tags_intro()}</p>

		{#if gone}
			<p
				class="rounded border border-border bg-slate-50 px-3 py-2 text-[11px] text-text-muted dark:bg-[#1c2128]"
				role="alert"
			>
				{m.column_tags_column_gone()}
			</p>
		{/if}

		{#if tagsError}
			<div
				class="rounded border border-amber-300 bg-amber-50 px-3 py-2 text-[11px] text-amber-800 dark:border-amber-800 dark:bg-[#241a06] dark:text-amber-200"
				role="note"
			>
				<p class="font-semibold">{m.column_tags_unreadable()}</p>
				<p class="mt-0.5 break-all font-mono">{tagsError}</p>
				<p class="mt-1">{m.column_tags_unreadable_note()}</p>
			</div>
		{/if}

		<section aria-labelledby="{uid}-current" class="flex flex-col gap-2">
			<h3 id="{uid}-current" class="text-[12px] font-semibold">
				{m.column_tags_current()}
			</h3>
			{#if draft.length === 0}
				<p class="text-[11px] text-text-muted">{m.column_tags_empty()}</p>
			{:else}
				<ul class="flex flex-wrap gap-1.5" aria-label={m.column_tags_current()}>
					{#each draft as tag (tag)}
						<li
							class="inline-flex items-center gap-1 rounded-full border border-border bg-bg-toolbar px-2 py-0.5 text-[11px]"
						>
							<span class="font-mono">{tag}</span>
							<button
								type="button"
								class="rounded p-0.5 text-text-muted hover:text-text-main disabled:opacity-50"
								aria-label={m.column_tags_remove({ tag })}
								disabled={busy}
								onclick={() => removeTag(tag)}
							>
								<XIcon class="h-3 w-3" aria-hidden="true" />
							</button>
						</li>
					{/each}
				</ul>
			{/if}
			<p class="text-[11px] text-text-muted">{m.column_tags_removal_note()}</p>
		</section>

		<form
			class="flex items-end gap-2"
			novalidate
			onsubmit={(event) => {
				event.preventDefault();
				addTag(input);
			}}
		>
			<div class="flex-1">
				<Input
					label={m.column_tags_add_label()}
					bind:value={input}
					placeholder={m.column_tags_input_placeholder()}
					disabled={busy}
					error={inputError}
					hint={m.column_tags_hint()}
					oninput={() => (inputError = '')}
				/>
			</div>
			<Button type="submit" disabled={busy || !input.trim()}>{m.common_add()}</Button>
		</form>

		{#if suggestions.length > 0}
			<section aria-labelledby="{uid}-known" class="flex flex-col gap-2">
				<h3 id="{uid}-known" class="text-[12px] font-semibold">
					{m.column_tags_known()}
				</h3>
				<ul class="flex flex-wrap gap-1.5">
					{#each suggestions as tag (tag)}
						<li>
							<button
								type="button"
								class="rounded-full border border-border px-2 py-0.5 font-mono text-[11px] hover:border-primary disabled:opacity-50"
								aria-label={m.column_tags_add_suggestion({ tag })}
								disabled={busy}
								onclick={() => addTag(tag)}
							>
								<span aria-hidden="true">+ </span>{tag}
							</button>
						</li>
					{/each}
				</ul>
			</section>
		{/if}

		{#if error}
			<div class="flex flex-col items-start gap-2">
				<ErrorPanel {error} scope="column_tags" />
				{#if needsRead}
					<Button size="sm" disabled={busy} loading={busy} onclick={readAgain}>
						{m.column_tags_read_again()}
					</Button>
				{/if}
			</div>
		{/if}
	</div>
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			<Button onclick={() => (open = false)} disabled={busy}>{m.common_cancel()}</Button>
			<Button
				variant="primary"
				loading={busy}
				disabled={busy || !changed || gone || needsRead}
				onclick={save}
			>
				{m.common_save()}
			</Button>
		</div>
	{/snippet}
</Modal>

{#if confirmRemove}
	<ConfirmDialog
		bind:open={confirmRemove}
		title={m.column_tags_remove_title({ column: column.name })}
		resourceName={column.name}
		titleNamesResource
		confirmLabel={m.column_tags_remove_confirm()}
		consequences={[
			m.column_tags_remove_consequence({ tags: removed.join(', '), column: column.name }),
			m.column_tags_removal_note()
		]}
		onconfirm={persist}
	/>
{/if}

{#if confirmRepair}
	<ConfirmDialog
		bind:open={confirmRepair}
		title={m.column_tags_repair_title({ column: column.name })}
		resourceName={column.name}
		titleNamesResource
		confirmLabel={m.column_tags_repair_confirm()}
		consequences={[repairConsequence, m.column_tags_removal_note()]}
		onconfirm={persist}
	/>
{/if}
