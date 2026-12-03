<script lang="ts">
	import { apiErrorMessage } from '$lib/api/errors';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import { m } from '$lib/paraglide/messages';
	import { onMount } from 'svelte';
	import { watchWorkspace } from '$lib/stores/workspaceScope.svelte';
	import { createLatest } from '$lib/util/latest';
	import { onEnter } from '$lib/util/onEnter';
	import { workspaceStore } from '$lib/stores/workspace.svelte';
	import { loadCatalogs } from '$lib/metadata/client';
	import { listPrincipals } from '$lib/content/client';
	import {
		listTags,
		searchDocs,
		type SemanticDocSearchResult,
		type SemanticTag
	} from '$lib/semantic/docs';
	import Badge from '$lib/ui/Badge.svelte';
	import NamedResource from '$lib/ui/patterns/NamedResource.svelte';
	import Button from '$lib/ui/Button.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorState from '$lib/ui/ErrorState.svelte';
	import Input from '$lib/ui/Input.svelte';
	import Select from '$lib/ui/Select.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';

	import { page } from '$app/state';
	import { readUrlState, useUrlState, type UrlSpec } from '$lib/util/urlState.svelte';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');

	// The search that was run is in the URL (#1265): a link opens its results.
	const VIEW = {
		q: { param: 'q', max: 200 },
		tag: { param: 'tag', max: 100 },
		certified: { param: 'certified', allowed: ['1'] },
		owner: { param: 'owner', max: 64 }
	} satisfies UrlSpec;
	const initial = readUrlState(page.url, VIEW);
	let q = $state(initial.q);
	let tag = $state(initial.tag);
	let certified = $state(initial.certified === '1');
	let ownerId = $state(initial.owner);
	const urlState = useUrlState(VIEW, (next) => {
		q = next.q;
		tag = next.tag;
		certified = next.certified === '1';
		ownerId = next.owner;
		if (next.q.trim().length >= 2) void search();
		else {
			searches.cancel();
			results = [];
			searched = false;
			loading = false;
			error = '';
		}
	});
	let tags = $state<SemanticTag[]>([]);
	let owners = $state<{ id: string; name: string }[]>([]);
	let results = $state<SemanticDocSearchResult[]>([]);
	// Catalog names for the results: one list per workspace, never one request per row.
	let catalogNames = $state<Record<string, string>>({});
	let loading = $state(false);
	let searched = $state(false);
	let error = $state('');

	const searches = createLatest();
	const filters = createLatest();

	async function nameCatalogs(ws: string, current: () => boolean) {
		try {
			const catalogs = await loadCatalogs(ws);
			if (current()) {
				catalogNames = Object.fromEntries(catalogs.map((catalog) => [catalog.id, catalog.name]));
			}
		} catch {
			// A catalog without a name is shown as unavailable.
		}
	}

	async function search() {
		if (!workspaceId || q.trim().length < 2) return;
		const current = searches.begin();
		loading = true;
		error = '';
		searched = true;
		urlState.commit({
			q: q.trim(),
			tag,
			certified: certified ? '1' : '',
			owner: ownerId
		});
		try {
			const found = await searchDocs(workspaceId, {
				q: q.trim(),
				tag: tag || undefined,
				certified: certified || undefined,
				owner_id: ownerId || undefined
			});
			if (current()) {
				results = found;
				void nameCatalogs(workspaceId, current);
			}
		} catch (e) {
			if (current()) error = apiErrorMessage(e);
		} finally {
			if (current()) loading = false;
		}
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
		void goto(`${resolve('/data')}?${query}`);
	}

	function excerptParts(description: string): { text: string; match: boolean }[] {
		const plain = description
			.replace(/<[^>]*>/g, '')
			.replace(/[#*_`>[\]!-]/g, ' ')
			.replace(/\s+/g, ' ')
			.trim();
		const needle = q.trim();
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

	// Tags, owners and results of the previous workspace are gone, and so are the
	// tag and owner filters that named them (#1226).
	watchWorkspace(async (id, previous) => {
		searches.cancel();
		const current = filters.begin();
		results = [];
		searched = false;
		error = '';
		loading = false;
		tags = [];
		owners = [];
		if (previous !== null && previous !== id) {
			tag = '';
			ownerId = '';
		}
		if (!id) return;
		try {
			const nextTags = await listTags(id);
			const users = await listPrincipals(id, '', 'user');
			if (!current()) return;
			tags = nextTags;
			owners = users.map((user) => ({ id: user.id, name: user.name }));
			// A tag or an owner this workspace does not have is no filter.
			if (tag && !nextTags.some((item) => item.tag === tag)) tag = '';
			if (ownerId && !owners.some((owner) => owner.id === ownerId)) ownerId = '';
		} catch {
			// A tag or an owner with no option to show it cannot stay applied.
			if (current()) {
				tag = '';
				ownerId = '';
			}
		}
		// A link with a search opens its results, once its filters are known.
		if (!opened && q.trim().length >= 2) void search();
		opened = true;
	});
	let opened = false;
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4">
		<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.common_docs()}</h1>
		<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
			{m.data_docs_search_table_and_column_documentation_by_t()}
		</p>
	</div>

	<div
		class="mb-4 grid gap-2 rounded-lg border border-border bg-bg-panel p-3 sm:grid-cols-2 lg:grid-cols-5"
	>
		<Input
			label={m.common_search()}
			bind:value={q}
			placeholder={m.data_docs_revenue()}
			onkeydown={onEnter(search)}
		/>
		<Select
			label={m.data_docs_tag()}
			bind:value={tag}
			options={[
				{ value: '', label: m.monitoring_any() },
				...tags.map((item) => ({ value: item.tag, label: `${item.tag} (${item.count})` }))
			]}
		/>
		<Select
			label={m.common_owner()}
			bind:value={ownerId}
			options={[
				{ value: '', label: m.monitoring_any() },
				...owners.map((owner) => ({ value: owner.id, label: owner.name }))
			]}
		/>
		<label class="flex items-end gap-2 pb-1 text-[12px]">
			<input type="checkbox" bind:checked={certified} />
			{m.data_docs_certified_only()}
		</label>
		<div class="flex items-end">
			<Button variant="primary" {loading} disabled={loading} onclick={search}
				>{m.common_search()}</Button
			>
		</div>
	</div>

	{#if error}
		<ErrorState title={m.data_docs_could_not_search_docs()} message={error} onretry={search} />
	{:else if loading}
		<Skeleton class="h-32 w-full" />
	{:else if searched && results.length === 0}
		<EmptyState
			title={m.data_docs_no_documentation_matches()}
			description={m.data_docs_try_different_words_or_remove_a()}
		/>
	{:else if !searched}
		<EmptyState
			title={m.data_docs_search_the_documentation()}
			description={m.data_docs_type_at_least_two_characters_and()}
		/>
	{:else}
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
							<Badge tone="info">{item}</Badge>
						{/each}
					</div>
				</article>
			{/each}
		</div>
	{/if}
</div>
