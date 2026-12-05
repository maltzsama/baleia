<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { watchWorkspace } from '#lib/stores/workspaceScope.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import { onEnter } from '#lib/util/onEnter.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { loadCatalogs } from '#lib/metadata/client.js';
	import { listPrincipals } from '#lib/content/client.js';
	import {
		listTags,
		searchDocs,
		type SemanticDocSearchResult,
		type SemanticTag
	} from '#lib/semantic/docs.js';
	import Badge from '#lib/ui/Badge.svelte';
	import NamedResource from '#lib/ui/patterns/NamedResource.svelte';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';

	import { page } from '$app/state';
	import { readUrlState, useUrlState, type UrlSpec } from '#lib/util/urlState.svelte.js';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const PAGE = 50;

	// The search that was run is in the URL (#1265): a link opens its results.
	const VIEW = {
		q: { param: 'q', max: 200 },
		tag: { param: 'tag', max: 100 },
		certified: { param: 'certified', allowed: ['1'] },
		owner: { param: 'owner', max: 64 },
		catalog: { param: 'catalog', max: 64 }
	} satisfies UrlSpec;
	const initial = readUrlState(page.url, VIEW);
	let q = $state(initial.q);
	let tag = $state(initial.tag);
	let certified = $state(initial.certified === '1');
	let ownerId = $state(initial.owner);
	let catalogId = $state(initial.catalog);
	const urlState = useUrlState(VIEW, (next) => {
		q = next.q;
		tag = next.tag;
		certified = next.certified === '1';
		ownerId = next.owner;
		catalogId = next.catalog;
		void search();
	});
	let tags = $state<SemanticTag[]>([]);
	let owners = $state<{ id: string; name: string }[]>([]);
	let results = $state<SemanticDocSearchResult[]>([]);
	// Catalog names for the results: one list per workspace, never one request per row.
	let catalogNames = $state<Record<string, string>>({});
	let loading = $state(false);
	let loadingMore = $state(false);
	let hasMore = $state(false);
	let error = $state('');
	let moreError = $state('');
	// Text of one character cannot be searched: it asks for more, or for none.
	let shortQuery = $state(false);
	// The text the shown results were found with, so a highlight never follows
	// what is still being typed.
	let appliedQ = $state('');
	let optionsFailed = $state(false);
	let optionsLoading = $state(false);
	// Where the next page starts in the ordering the server keeps.
	let nextOffset = 0;
	// What the shown results were found with: Load more and its retry page that
	// search, whatever is being typed or chosen meanwhile.
	let committed = {
		text: '',
		tag: '',
		certified: false,
		owner: '',
		catalog: ''
	};

	const searches = createLatest();
	const filters = createLatest();

	const filtered = $derived(
		q.trim() !== '' || tag !== '' || certified || ownerId !== '' || catalogId !== ''
	);
	const browsing = $derived(appliedQ === '' && !shortQuery);

	// Without options to show it, a filter from a link stays visible as its own value.
	function withSelected(options: { value: string; label: string }[], value: string) {
		return value && !options.some((option) => option.value === value)
			? [...options, { value, label: value }]
			: options;
	}
	const tagOptions = $derived(
		withSelected(
			tags.map((item) => ({ value: item.tag, label: `${item.tag} (${item.count})` })),
			tag
		)
	);
	const ownerOptions = $derived(
		withSelected(
			owners.map((owner) => ({ value: owner.id, label: owner.name })),
			ownerId
		)
	);
	const catalogOptions = $derived(
		withSelected(
			Object.entries(catalogNames)
				.map(([value, label]) => ({ value, label }))
				.sort((a, b) => a.label.localeCompare(b.label)),
			catalogId
		)
	);

	// Runs the search of the filters on screen: with text it ranks matches,
	// without it it browses the newest documentation (#1273). `more` asks for
	// the page after the one shown.
	async function search(more = false) {
		if (!workspaceId) return;
		const text = q.trim();
		if (text.length === 1) {
			searches.cancel();
			results = [];
			hasMore = false;
			loading = false;
			loadingMore = false;
			error = '';
			moreError = '';
			appliedQ = '';
			shortQuery = true;
			return;
		}
		shortQuery = false;
		const current = searches.begin();
		if (!more) {
			committed = { text, tag, certified, owner: ownerId, catalog: catalogId };
		}
		if (more) {
			loadingMore = true;
			moreError = '';
		} else {
			loading = true;
			loadingMore = false;
			error = '';
			moreError = '';
			nextOffset = 0;
			urlState.commit({
				q: text,
				tag,
				certified: certified ? '1' : '',
				owner: ownerId,
				catalog: catalogId
			});
		}
		try {
			const found = await searchDocs(workspaceId, {
				q: committed.text || undefined,
				tag: committed.tag || undefined,
				certified: committed.certified || undefined,
				owner_id: committed.owner || undefined,
				catalog_id: committed.catalog || undefined,
				limit: PAGE,
				offset: nextOffset
			});
			if (!current()) return;
			nextOffset += found.length;
			hasMore = found.length === PAGE;
			if (more) {
				const seen = new Set(results.map((result) => result.id));
				results = [...results, ...found.filter((result) => !seen.has(result.id))];
			} else {
				results = found;
				appliedQ = text;
			}
		} catch (e) {
			if (!current()) return;
			if (more) moreError = apiErrorMessage(e);
			else {
				error = apiErrorMessage(e);
				results = [];
				hasMore = false;
			}
		} finally {
			if (current()) {
				loading = false;
				loadingMore = false;
			}
		}
	}

	// Emptying the box goes back to browsing instead of leaving a stale search.
	function onTextInput() {
		if (q.trim() === '' && (appliedQ !== '' || shortQuery)) void search();
	}

	function clearFilters() {
		q = '';
		tag = '';
		certified = false;
		ownerId = '';
		catalogId = '';
		void search();
	}

	function pickTag(item: string) {
		tag = item;
		void search();
	}

	// Opens the table in the Data explorer; a column result also names the
	// column, which the explorer expands and focuses (#474).
	function open(result: SemanticDocSearchResult) {
		const pairs: [string, string][] = [
			['catalog', result.catalog_id],
			...result.namespace.map((part): [string, string] => ['ns', part]),
			['table', result.table],
			...(result.column ? [['column', result.column] as [string, string]] : [])
		];
		const query = pairs.map(([key, value]) => `${key}=${encodeURIComponent(value)}`).join('&');
		// The query string is dynamic, so resolve() cannot type the whole URL.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(`${resolve('data')}?${query}`);
	}

	function excerptParts(description: string): { text: string; match: boolean }[] {
		const plain = description
			.replace(/<[^>]*>/g, '')
			.replace(/[#*_`>[\]!-]/g, ' ')
			.replace(/\s+/g, ' ')
			.trim();
		const needle = appliedQ;
		if (!needle) return [{ text: plain.slice(0, 220), match: false }];
		const index = plain.toLowerCase().indexOf(needle.toLowerCase());
		const start = Math.max(0, index - 80);
		const slice = plain.slice(start, start + 240);
		const parts: { text: string; match: boolean }[] = [];
		const re = new RegExp(needle.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'ig');
		let pos = 0;
		let match: RegExpExecArray | null;
		while ((match = re.exec(slice)) !== null) {
			if (match.index > pos) parts.push({ text: slice.slice(pos, match.index), match: false });
			parts.push({ text: match[0], match: true });
			pos = match.index + match[0].length;
			if (match[0].length === 0) re.lastIndex++;
		}
		if (pos < slice.length) parts.push({ text: slice.slice(pos), match: false });
		return parts;
	}

	onMount(() => workspaceStore.load());

	// The tags, owners and catalogs a filter can name. Each list that arrives is
	// kept, and one that does not says so (with a retry) instead of hiding the
	// results. Returns whether an applied filter had to go because this
	// workspace does not have it.
	async function loadOptions(id: string, current: () => boolean): Promise<boolean> {
		optionsLoading = true;
		const [tagList, users, catalogs] = await Promise.allSettled([
			listTags(id, '', 100),
			listPrincipals(id, '', 'user'),
			loadCatalogs(id)
		]);
		if (!current()) return false;
		optionsLoading = false;
		optionsFailed = [tagList, users, catalogs].some((outcome) => outcome.status === 'rejected');
		let dropped = false;
		// The tag and owner lists are one page of what the workspace has, so a
		// value missing from them stays applied: absence proves nothing, and the
		// search says whether anything matches. The catalog list is complete.
		if (tagList.status === 'fulfilled') tags = tagList.value;
		if (users.status === 'fulfilled') {
			owners = users.value.map((user) => ({ id: user.id, name: user.name }));
		}
		if (catalogs.status === 'fulfilled') {
			catalogNames = Object.fromEntries(
				catalogs.value.map((catalog) => [catalog.id, catalog.name])
			);
			if (catalogId && !(catalogId in catalogNames)) {
				catalogId = '';
				dropped = true;
			}
		}
		return dropped;
	}

	async function retryOptions() {
		const current = filters.begin();
		if (await loadOptions(workspaceId, current)) void search();
	}

	// Tags, owners and results of the previous workspace are gone, and so are the
	// filters that named them (#1226). The new workspace opens on its newest docs.
	watchWorkspace(async (id, previous) => {
		searches.cancel();
		const current = filters.begin();
		results = [];
		hasMore = false;
		error = '';
		moreError = '';
		loading = false;
		appliedQ = '';
		tags = [];
		owners = [];
		catalogNames = {};
		optionsFailed = false;
		optionsLoading = false;
		if (previous !== null && previous !== id) {
			tag = '';
			ownerId = '';
			catalogId = '';
		}
		if (!id) return;
		loading = true;
		await loadOptions(id, current);
		if (!current()) return;
		void search();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4">
		<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.common_docs()}</h1>
		<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
			{m.data_docs_search_table_and_column_documentation_by_t()}
		</p>
	</div>

	<div
		class="mb-4 grid gap-2 rounded-lg border border-border bg-bg-panel p-3 sm:grid-cols-2 lg:grid-cols-6"
	>
		<Input
			label={m.common_search()}
			bind:value={q}
			placeholder={m.data_docs_revenue()}
			oninput={onTextInput}
			onkeydown={onEnter(() => search())}
		/>
		<Select
			label={m.data_docs_tag()}
			bind:value={tag}
			onchange={() => search()}
			options={[{ value: '', label: m.monitoring_any() }, ...tagOptions]}
		/>
		<Select
			label={m.common_owner()}
			bind:value={ownerId}
			onchange={() => search()}
			options={[{ value: '', label: m.monitoring_any() }, ...ownerOptions]}
		/>
		<Select
			label={m.common_catalog()}
			bind:value={catalogId}
			onchange={() => search()}
			options={[{ value: '', label: m.monitoring_any() }, ...catalogOptions]}
		/>
		<label class="flex items-end gap-2 pb-1 text-[12px]">
			<input type="checkbox" bind:checked={certified} onchange={() => search()} />
			{m.data_docs_certified_only()}
		</label>
		<div class="flex items-end gap-2">
			<Button variant="primary" {loading} disabled={loading} onclick={() => search()}>
				{m.common_search()}
			</Button>
			{#if filtered}
				<Button variant="ghost" onclick={clearFilters}>{m.common_clear_filters()}</Button>
			{/if}
		</div>
	</div>

	{#if optionsFailed}
		<div
			role="alert"
			class="mb-4 flex flex-wrap items-center gap-3 rounded-lg border border-border bg-bg-panel p-3 text-[12px]"
		>
			<span>{m.data_docs_could_not_load_the_filter_options()}</span>
			<Button size="sm" loading={optionsLoading} onclick={retryOptions}>{m.common_retry()}</Button>
		</div>
	{/if}

	{#if error}
		<ErrorState
			title={m.data_docs_could_not_search_docs()}
			message={error}
			onretry={() => search()}
		/>
	{:else if loading}
		<Skeleton class="h-32 w-full" />
	{:else if shortQuery}
		<EmptyState
			title={m.data_docs_search_the_documentation()}
			description={m.data_docs_type_at_least_two_characters_and()}
		/>
	{:else if results.length === 0}
		{#if filtered}
			<EmptyState
				title={m.data_docs_no_documentation_matches()}
				description={m.data_docs_try_different_words_or_remove_a()}
			/>
		{:else}
			<EmptyState
				title={m.data_docs_no_documentation_yet()}
				description={m.data_docs_documented_tables_and_columns_appear_here()}
			/>
		{/if}
	{:else}
		{#if browsing}
			<h2 class="mb-2 text-[12px] font-semibold text-text-muted">
				{m.data_docs_recently_updated()}
			</h2>
		{/if}
		<div class="flex flex-col gap-2">
			{#each results as result (result.id)}
				<article class="rounded-lg border border-border bg-bg-panel p-3">
					<div class="flex flex-wrap items-center gap-2">
						<button
							type="button"
							class="text-left text-[13px] font-semibold hover:underline"
							onclick={() => open(result)}
						>
							{result.namespace.join('.')}.{result.table}{#if result.column}
								· {result.column}{/if}
						</button>
						{#if result.certified}<Badge tone="success">{m.data_docs_certified()}</Badge>{/if}
						<span class="text-[10px] text-slate-600 dark:text-slate-300">
							<NamedResource id={result.catalog_id} name={catalogNames[result.catalog_id]} />
						</span>
					</div>
					<p class="mt-1 line-clamp-3 text-[11px] text-slate-600 dark:text-slate-300">
						{#each excerptParts(result.description) as part, index (index)}
							{#if part.match}<mark>{part.text}</mark>{:else}{part.text}{/if}
						{/each}
					</p>
					<div class="mt-1 flex flex-wrap gap-1">
						{#each result.tags as item (item)}
							<button
								type="button"
								class="rounded-full focus-visible:outline-2 focus-visible:outline-primary"
								aria-label={m.data_docs_show_docs_tagged({ tag: item })}
								onclick={() => pickTag(item)}
							>
								<Badge tone="info">{item}</Badge>
							</button>
						{/each}
					</div>
				</article>
			{/each}
		</div>
		{#if moreError}
			<div role="alert" class="mt-3 flex flex-wrap items-center gap-3 text-[12px]">
				<span>{m.data_docs_could_not_load_more_documentation()}: {moreError}</span>
				<Button size="sm" onclick={() => search(true)}>{m.common_retry()}</Button>
			</div>
		{:else if hasMore}
			<div class="mt-3 flex justify-center">
				<Button loading={loadingMore} disabled={loadingMore} onclick={() => search(true)}>
					{m.datatable_load_more()}
				</Button>
			</div>
		{/if}
	{/if}
</div>
