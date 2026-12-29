<script lang="ts">
	import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
	// The workspace's search glossary (#943): sets of words that mean the same.
	// Searching for one also looks for the others in the command palette, the
	// sidebar and the agents' search tool. Any member reads it; editors change
	// it, and the server says which (allowed_actions), not the role.
	import { onMount } from 'svelte';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import {
		addGlossaryEntry,
		loadGlossary,
		loadGlossaryInsights,
		removeGlossaryEntry,
		SearchRequestError,
		updateGlossaryEntry,
		type SearchGlossary,
		type SearchGlossaryEntry
	} from '#lib/search/client.js';
	import type { SearchGlossaryInsights } from '#lib/search/client.js';
	import { onEnter } from '#lib/util/onEnter.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	let glossary = $state.raw<SearchGlossary | null>(null);
	let loading = $state(true);
	let loadError = $state('');
	let insights = $state<SearchGlossaryInsights | null>(null);
	let insightsError = $state(false);

	let term = $state('');
	let synonyms = $state('');
	let saving = $state(false);
	let formError = $state('');

	let removeOpen = $state(false);
	let removing = $state<SearchGlossaryEntry | null>(null);

	// The search box narrows the entries by their term and synonyms.
	let filterText = $state('');
	// The entry being edited, as the editor last read it: its updated_at is what
	// a save names, so a change made meanwhile is a conflict, not an overwrite.
	let editing = $state<SearchGlossaryEntry | null>(null);
	let editOpen = $state(false);
	let editTerm = $state('');
	let editSynonyms = $state('');
	let editError = $state('');
	let editNotice = $state('');
	let editBusy = $state(false);

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const canEdit = $derived(glossary?.allowed_actions.includes('edit') ?? false);

	// Lower case without accents, the way the server keeps and matches words.
	function fold(text: string): string {
		return text.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase().trim();
	}

	const visibleEntries = $derived.by(() => {
		const needle = fold(filterText);
		const entries = glossary?.entries ?? [];
		if (!needle) return entries;
		return entries.filter((entry) =>
			[entry.term, ...entry.synonyms].some((word) => fold(word).includes(needle))
		);
	});

	// A load for a workspace the person already left must not overwrite the
	// current one: only the latest call writes state.
	let loadGeneration = 0;

	// A quiet load refreshes what is shown without replacing the page by a
	// skeleton, and keeps the old data when it fails. Returns whether it loaded.
	async function load(id: string, quiet = false): Promise<boolean> {
		const generation = ++loadGeneration;
		const isCurrent = () => generation === loadGeneration;
		if (!quiet) {
			loading = true;
			loadError = '';
		}
		try {
			const nextGlossary = await loadGlossary(id);
			if (!isCurrent()) return false;
			glossary = nextGlossary;
			try {
				const nextInsights = await loadGlossaryInsights(id);
				if (!isCurrent()) return false;
				insights = nextInsights;
				insightsError = false;
			} catch {
				if (!isCurrent()) return false;
				insights = null;
				insightsError = true;
			}
			return true;
		} catch (e) {
			if (!isCurrent()) return false;
			if (!quiet) loadError = apiErrorMessage(e, m.search_glossary_load_failed());
			return false;
		} finally {
			if (isCurrent() && !quiet) loading = false;
		}
	}

	// After a change: the list is read again, and a failure to do so is said.
	async function refresh(id: string) {
		if (!(await load(id, true))) toasts.error(m.search_glossary_load_failed());
	}

	/** Words typed as "a, b, c", without empty ones. */
	function words(text: string): string[] {
		return text
			.split(',')
			.map((word) => word.trim())
			.filter(Boolean);
	}

	/** The suggestions of an entry's insight that are not already in the entry. */
	function suggestionsOf(
		entry: SearchGlossaryEntry,
		members: { suggestions: string[] }[]
	): string[] {
		const known = new Set([entry.term, ...entry.synonyms].map(fold));
		return members
			.flatMap((member) => member.suggestions)
			.filter((word, index, all) => !known.has(fold(word)) && all.indexOf(word) === index)
			.slice(0, 5);
	}

	// A suggestion only fills the form: nothing is saved until the person
	// reviews the words and presses Save.
	function openEdit(entry: SearchGlossaryEntry, suggestion = '') {
		editing = entry;
		editTerm = entry.term;
		editSynonyms = (suggestion ? [...entry.synonyms, suggestion] : entry.synonyms).join(', ');
		editError = '';
		editNotice = suggestion ? m.search_glossary_suggestion_review({ word: suggestion }) : '';
		editOpen = true;
	}

	const editDirty = $derived(
		editing !== null && (editTerm !== editing.term || editSynonyms !== editing.synonyms.join(', '))
	);

	function closeEdit() {
		editOpen = false;
		editing = null;
	}

	// Someone saved the entry first: show what it says now, keep what the person
	// typed, and let them decide whether to replace it.
	async function resolveConflict(id: string, entryId: string) {
		if (!(await load(id, true))) {
			editError = m.search_glossary_refresh_failed();
			return;
		}
		const latest = glossary?.entries.find((entry) => entry.id === entryId);
		if (!latest) {
			closeEdit();
			toasts.error(m.search_glossary_gone());
			return;
		}
		editing = latest;
		editError = m.search_glossary_conflict({
			term: latest.term,
			synonyms: latest.synonyms.join(', ')
		});
	}

	async function saveEdit() {
		if (!editing || !workspaceId || editBusy) return;
		const term = editTerm.trim();
		const synonymWords = words(editSynonyms);
		const folded = synonymWords.map(fold);
		if (folded.includes(fold(term)) || new Set(folded).size !== folded.length) {
			editError = m.search_glossary_repeated_word();
			return;
		}
		const id = workspaceId;
		const target = editing;
		editBusy = true;
		editError = '';
		try {
			await updateGlossaryEntry(id, target.id, {
				term,
				synonyms: synonymWords,
				expectedUpdatedAt: target.updated_at
			});
			closeEdit();
			toasts.success(m.search_glossary_updated());
			await refresh(id);
		} catch (e) {
			if (e instanceof SearchRequestError && e.code === 'version_conflict') {
				await resolveConflict(id, target.id);
			} else if (e instanceof SearchRequestError && e.status === 409) {
				editError = m.search_glossary_duplicate();
			} else if (e instanceof SearchRequestError && e.status === 404) {
				closeEdit();
				toasts.error(m.search_glossary_gone());
				await refresh(id);
			} else {
				editError = apiErrorMessage(e, m.search_glossary_update_failed());
			}
		} finally {
			editBusy = false;
		}
	}

	async function add(event: SubmitEvent) {
		event.preventDefault();
		if (saving || !workspaceId) return;
		saving = true;
		formError = '';
		try {
			await addGlossaryEntry(workspaceId, term.trim(), words(synonyms));
			term = '';
			synonyms = '';
			toasts.success(m.search_glossary_added());
			await refresh(workspaceId);
		} catch (e) {
			formError =
				e instanceof SearchRequestError && e.status === 409
					? m.search_glossary_duplicate()
					: apiErrorMessage(e, m.search_glossary_add_failed());
		} finally {
			saving = false;
		}
	}

	async function remove() {
		if (!removing || !workspaceId) return;
		await removeGlossaryEntry(workspaceId, removing.id);
		removing = null;
		toasts.success(m.search_glossary_removed());
		await refresh(workspaceId);
	}

	onMount(() => {
		void workspaceStore.load();
	});

	// Loads again when the workspace the person works in changes.
	$effect(() => {
		if (workspaceId) void load(workspaceId);
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4">
		<a
			class="inline-flex items-center gap-1 text-[12px] font-semibold text-primary hover:underline"
			href={resolve('models')}
		>
			<ChevronLeftIcon class="h-3 w-3" aria-hidden="true" />
			{m.models_title()}
		</a>
		<h1 class="mt-1 text-xl font-semibold tracking-[-0.3px]">{m.search_glossary_title()}</h1>
		<p class="mt-1 max-w-2xl text-[13px] text-text-muted">{m.search_glossary_intro()}</p>
	</div>

	{#if !workspaceId}
		<EmptyState title={m.search_glossary_no_workspace()} />
	{:else if loading}
		<Skeleton height="6rem" />
	{:else if loadError}
		<ErrorState message={loadError} onretry={() => load(workspaceId)} />
	{:else if glossary}
		{#if insightsError}
			<ErrorState message={m.search_glossary_insights_failed()} onretry={() => load(workspaceId)} />
		{/if}
		{#if canEdit}
			<form
				class="mb-4 grid items-end gap-x-2 gap-y-1 rounded-lg border border-border bg-bg-panel p-3 sm:grid-cols-[14rem_1fr_auto]"
				onsubmit={add}
			>
				<Input label={m.search_glossary_term()} bind:value={term} required />
				<Input label={m.search_glossary_synonyms()} bind:value={synonyms} required />
				<Button type="submit" variant="primary" disabled={saving}>{m.search_glossary_add()}</Button>
				<p class="text-[11px] text-text-muted sm:col-span-3">
					{m.search_glossary_synonyms_hint()}
				</p>
				{#if formError}
					<p role="alert" class="text-[11px] text-danger sm:col-span-3">{formError}</p>
				{/if}
			</form>
		{:else}
			<p class="mb-4 text-[12px] text-text-muted">{m.search_glossary_read_only()}</p>
		{/if}

		{#if glossary.entries.length === 0}
			<EmptyState title={m.search_glossary_none()} description={m.search_glossary_none_hint()} />
		{:else}
			<div class="mb-3 flex max-w-md items-end gap-2">
				<div class="flex-1">
					<Input label={m.search_glossary_filter()} type="search" bind:value={filterText} />
				</div>
				{#if filterText}
					<Button onclick={() => (filterText = '')}>{m.search_glossary_clear_filter()}</Button>
				{/if}
			</div>
			{#if visibleEntries.length === 0}
				<EmptyState
					title={m.search_glossary_filter_none()}
					description={m.search_glossary_filter_none_hint()}
				/>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
					<table class="w-full text-left text-[11px]">
						<thead
							class="border-b border-border text-[10px] uppercase tracking-wide text-slate-600 dark:text-slate-300"
						>
							<tr>
								<th class="px-3 py-2">{m.search_glossary_term()}</th>
								<th class="px-3 py-2">{m.search_glossary_synonyms()}</th>
								<th class="px-3 py-2">{m.search_glossary_matches()}</th>
								<th class="px-3 py-2">{m.search_glossary_created()}</th>
								<th class="px-3 py-2"><span class="sr-only">{m.common_action()}</span></th>
							</tr>
						</thead>
						<tbody>
							{#each visibleEntries as entry (entry.id)}
								<tr class="border-b border-border/60 last:border-b-0">
									<td class="px-3 py-1.5 font-medium">{entry.term}</td>
									<td class="px-3 py-1.5">{entry.synonyms.join(', ')}</td>
									<td class="px-3 py-1.5">
										{#if insights}
											{@const entryInsight = insights.entries.find(
												(item) => item.entry_id === entry.id
											)}
											{#if entryInsight}
												<div class="flex flex-wrap gap-1">
													{#each entryInsight.members as member (member.value)}
														<details
															class="rounded border border-border px-1.5 py-0.5"
															class:border-amber-500={member.matches.length === 0}
														>
															<summary class="cursor-pointer">
																{member.value}: {member.matches.length}
															</summary>
															{#if member.matches.length}
																<ul class="mt-1 list-inside list-disc">
																	{#each member.matches as match (`${match.kind}:${match.id}:${match.label}`)}<li>
																			{match.kind === 'semantic_model'
																				? m.search_glossary_model()
																				: match.kind === 'semantic_field'
																					? m.search_glossary_field()
																					: m.search_glossary_metric()}: {match.label}
																		</li>{/each}
																</ul>
															{:else}<p class="mt-1 max-w-52 whitespace-normal">
																	{m.search_glossary_unused()}
																</p>{/if}
														</details>
													{/each}
												</div>
												{@const suggested = suggestionsOf(entry, entryInsight.members)}
												{#if suggested.length && canEdit}
													<div
														class="mt-1 flex flex-wrap items-center gap-1 text-[10px] text-text-muted"
													>
														<span>{m.search_glossary_suggestions()}:</span>
														{#each suggested as word (word)}
															<button
																type="button"
																class="rounded border border-dashed border-border px-1.5 py-0.5 text-text-main hover:border-primary hover:text-primary"
																aria-label={m.search_glossary_add_suggestion({
																	word,
																	term: entry.term
																})}
																onclick={() => openEdit(entry, word)}
															>
																+ {word}
															</button>
														{/each}
													</div>
												{:else if entryInsight.members.some((member) => member.suggestions.length)}
													<p class="mt-1 text-[10px] text-text-muted">
														{m.search_glossary_suggestions()}: {entryInsight.members
															.flatMap((member) => member.suggestions)
															.filter((value, index, all) => all.indexOf(value) === index)
															.slice(0, 5)
															.join(', ')}
													</p>
												{/if}
											{/if}
										{/if}
									</td>
									<td class="px-3 py-1.5"><RelativeTime at={entry.created_at} /></td>
									<td class="px-3 py-1.5 text-right">
										{#if canEdit}
											<Button size="sm" onclick={() => openEdit(entry)}>
												{m.search_glossary_edit()}
											</Button>
											<Button
												size="sm"
												variant="danger"
												onclick={() => {
													removing = entry;
													removeOpen = true;
												}}
											>
												{m.search_glossary_remove()}
											</Button>
										{/if}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{/if}
	{/if}
</div>

{#if editing}
	<Modal
		bind:open={editOpen}
		title={m.search_glossary_edit_title()}
		dirty={editDirty}
		onclose={() => (editing = null)}
	>
		<div class="flex flex-col gap-3">
			{#if editNotice}
				<p class="rounded-md border border-border bg-bg-panel px-3 py-2 text-[12px]" role="status">
					{editNotice}
				</p>
			{/if}
			{#if editError}
				<p
					class="rounded-md border border-danger/40 bg-danger/5 px-3 py-2 text-[12px] text-danger"
					role="alert"
				>
					{editError}
				</p>
			{/if}
			<Input
				label={m.search_glossary_term()}
				bind:value={editTerm}
				onkeydown={onEnter(saveEdit)}
				required
			/>
			<Input
				label={m.search_glossary_synonyms()}
				bind:value={editSynonyms}
				hint={m.search_glossary_synonyms_hint()}
				onkeydown={onEnter(saveEdit)}
				required
			/>
		</div>
		{#snippet footer({ requestClose })}
			<div class="flex justify-end gap-2">
				<Button onclick={requestClose}>{m.common_cancel()}</Button>
				<Button variant="primary" loading={editBusy} onclick={saveEdit}>
					{m.search_glossary_save()}
				</Button>
			</div>
		{/snippet}
	</Modal>
{/if}

{#if removing}
	<ConfirmDialog
		bind:open={removeOpen}
		title={m.search_glossary_remove_title()}
		resourceName={removing.term}
		consequences={[
			m.search_glossary_remove_consequence({
				term: removing.term,
				synonyms: removing.synonyms.join(', ')
			})
		]}
		confirmLabel={m.search_glossary_remove()}
		onconfirm={remove}
	/>
{/if}
